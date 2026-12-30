import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import test from "node:test";

type TraceEvent = {
  step: number;
  kind: string;
  line: number;
  check?: string;
  infer?: Record<string, string>;
  pattern?: string;
  result?: string;
};

const fixtures = resolve("test/fixtures");
const ext = process.platform === "win32" ? ".exe" : "";
const stock = resolve("dist/stock-tsc" + ext);
const typewake = resolve("dist/typewake" + ext);

function compile(executable: string, args: string[], trace = false) {
  const env = { ...process.env };
  delete env.TYPEWAKE_FILE;
  if (trace) env.TYPEWAKE_FILE = "demo.ts";

  const result = spawnSync(
    executable,
    [
      ...(executable === typewake ? ["tsc"] : []),
      "--ignoreConfig",
      "--strict",
      "--pretty",
      "false",
      ...args,
    ],
    {
      cwd: fixtures,
      env,
      encoding: "utf8",
    },
  );
  if (result.error) throw result.error;
  assert.equal(result.signal, null);
  return result;
}

void test("records distributive branches and type bindings", () => {
  const { status, stderr, stdout } = compile(typewake, ["--noEmit", "demo.ts"], true);
  assert.equal(status, 0, stdout);

  const events: TraceEvent[] = stderr
    .trim()
    .split("\n")
    .map((line) => JSON.parse(line) as TraceEvent);
  const results = new Map(
    events.filter((event) => event.kind === "result").map((event) => [event.step, event.result]),
  );

  for (const [check, kind, result] of [
    ['"42"', "true", "42"],
    ['"bad"', "false", "never"],
    ['"1.5"', "true", "1.5"],
  ]) {
    const decision = events.find(
      (event) => event.line === 1 && event.check === check && event.kind === kind,
    );
    assert.ok(decision, check);
    assert.equal(results.get(decision.step), result);
    if (kind === "true") assert.equal(decision.infer?.N, result);
  }
});

void test("records both tail-loop transitions", () => {
  const { status, stderr, stdout } = compile(typewake, ["--noEmit", "demo.ts"], true);
  assert.equal(status, 0, stdout);

  const events: TraceEvent[] = stderr
    .trim()
    .split("\n")
    .map((line) => JSON.parse(line) as TraceEvent);
  const tails = new Set(events.filter((event) => event.kind === "tail").map((event) => event.step));
  for (const [check, rest] of [
    ['"  meow"', '" meow"'],
    ['" meow"', '"meow"'],
  ]) {
    const decision = events.find(
      (event) => event.kind === "true" && event.check === check && event.infer?.Rest === rest,
    );
    assert.ok(decision, check);
    assert.ok(tails.has(decision.step));
  }

  const last = events.find((event) => event.kind === "false" && event.check === '"meow"');
  assert.ok(last);
  assert.equal(
    events.find((event) => event.kind === "result" && event.step === last.step)?.result,
    '"meow"',
  );
});

void test("emits the same declarations and diagnostics as the stock compiler", (t) => {
  const out = mkdtempSync(join(tmpdir(), "typewake-test-"));
  t.after(() => {
    rmSync(out, { recursive: true, force: true });
  });
  const baseline = join(out, "baseline");
  const instrumented = join(out, "instrumented");

  const stockEmit = compile(stock, [
    "--declaration",
    "--emitDeclarationOnly",
    "--outDir",
    baseline,
    "demo.ts",
  ]);
  const traceEmit = compile(
    typewake,
    ["--declaration", "--emitDeclarationOnly", "--outDir", instrumented, "demo.ts"],
    true,
  );
  assert.equal(stockEmit.status, 0, stockEmit.stdout + stockEmit.stderr);
  assert.equal(traceEmit.status, 0, traceEmit.stdout);
  assert.deepEqual(
    readFileSync(join(instrumented, "demo.d.ts")),
    readFileSync(join(baseline, "demo.d.ts")),
  );

  const stockDiagnostics = compile(stock, ["--noEmit", "wrong.ts"]);
  const traceDiagnostics = compile(typewake, ["--noEmit", "wrong.ts"], true);
  assert.notEqual(stockDiagnostics.status, 0);
  assert.equal(traceDiagnostics.status, stockDiagnostics.status);
  assert.equal(traceDiagnostics.stdout, stockDiagnostics.stdout);
  assert.equal(traceDiagnostics.stdout.match(/TS2322/g)?.length, 2);
});

void test("is silent when tracing is disabled", () => {
  const { status, stderr, stdout } = compile(typewake, ["--noEmit", "demo.ts"]);
  assert.equal(status, 0, stdout);
  assert.equal(stderr, "");
});

type UseSiteTrace = {
  schemaVersion: number;
  typewakeVersion: string;
  typescriptVersion: string;
  file: string;
  line: number;
  column: number;
  source: string;
  result: string;
  events: (TraceEvent & {
    alias?: string;
    file?: string;
    parent?: number;
    previous?: number;
    resultId?: number;
  })[];
  omitted: number;
};

function traceAt(fragment: string, ...flags: string[]) {
  const file = "use-site.ts";
  const lines = readFileSync(join(fixtures, file), "utf8").split("\n");
  const line = lines.findIndex((text) => text.includes(fragment));
  assert.ok(line >= 0, fragment);

  return spawnSync(
    typewake,
    ["trace", `${file}:${String(line + 1)}:${String(lines[line].indexOf(fragment) + 1)}`, ...flags],
    { cwd: fixtures, encoding: "utf8" },
  );
}

void test("selects separate references on one line using UTF-16 columns", () => {
  for (const [input, result, branch] of [
    ['ParseInt<"42">', "42", "true"],
    ['ParseInt<"bad">', "never", "false"],
  ]) {
    const { status, stderr, stdout } = traceAt(input, "--json");
    assert.equal(status, 0, stderr);
    const trace = JSON.parse(stdout) as UseSiteTrace;
    assert.equal(trace.source, input);
    assert.equal(trace.result, result);
    assert.equal(trace.omitted, 0);
    const concrete = trace.events.filter((event) => event.check?.startsWith('"'));
    assert.equal(concrete.length, 1);
    assert.equal(concrete[0].kind, branch);
    assert.equal(concrete[0].alias, "ParseInt");
    assert.match(concrete[0].file ?? "", /[\\/]aliases\.ts$/);
  }
});

void test("selects the closest enclosing type reference", () => {
  const { status, stderr, stdout } = traceAt('ParseInt<"7">', "--json");
  assert.equal(status, 0, stderr);
  const trace = JSON.parse(stdout) as UseSiteTrace;
  assert.equal(trace.source, 'ParseInt<"7">');
  assert.equal(trace.result, "7");
});

void test("shows tuple values in a focused explanation", () => {
  const { status, stderr, stdout } = traceAt("DropGuard<[3]>", "--match", "DropGuard:8");
  assert.equal(status, 0, stderr);
  assert.match(stdout, /^DropGuard<\[3\]> → \[\]/);
  assert.match(stdout, /\[3\] extends \[\.\.\.infer Kept, number\] → true → \[\]/);
  assert.match(stdout, /Kept = \[\]/);
});

void test("distinguishes a mapped tuple from an object with tuple-like properties", () => {
  for (const [input, shape, result] of [
    ["KeepSlots<[first: number, second: string]>", "tuple", "[first: boolean, second: boolean]"],
    [
      "RemapSlots<[first: number, second: string]>",
      "object",
      "RemapSlots<[first: number, second: string]>",
    ],
  ]) {
    const run = traceAt(input, "--json");
    assert.equal(run.status, 0, run.stderr);
    const trace = JSON.parse(run.stdout) as UseSiteTrace & {
      resultShape?: string;
      expandedResult?: string;
    };
    assert.equal(trace.result, result);
    assert.equal(trace.resultShape, shape);
    assert.deepEqual(trace.events, []);
    if (shape === "tuple") {
      assert.equal(trace.expandedResult, undefined);
    } else {
      assert.match(trace.expandedResult ?? "", /length: 2/);
    }
  }
});

void test("rejects a position that is not a type reference", () => {
  const { status, stderr } = traceAt("export type Values");
  assert.equal(status, 2);
  assert.match(stderr, /no type reference at that position/);
});

function inProbeProject(
  source: string,
  run: (
    probe: (line: number, type: string, ...options: string[]) => ReturnType<typeof compile>,
  ) => void,
) {
  const cwd = mkdtempSync(join(tmpdir(), "typewake-probe-"));
  const file = join(cwd, "index.ts");
  try {
    writeFileSync(file, source);
    writeFileSync(
      join(cwd, "tsconfig.json"),
      JSON.stringify({
        compilerOptions: { strict: true, noUnusedLocals: true, noEmit: true },
        files: ["index.ts"],
      }),
    );
    run((line, type, ...options) =>
      spawnSync(
        typewake,
        [
          "trace",
          `index.ts:${String(line)}`,
          "--probe",
          type,
          ...(options.length ? options : ["--json"]),
        ],
        {
          cwd,
          encoding: "utf8",
        },
      ),
    );
    assert.equal(readFileSync(file, "utf8"), source);
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
}

void test("keeps Windows drive letters separate from probe line numbers", () => {
  const file = "C:/typewake-probe-fixture/absent.ts";
  const run = (location: string) =>
    spawnSync(typewake, ["trace", location, "--probe", "number", "--project", fixtures], {
      encoding: "utf8",
    });

  const line = run(file + ":6");
  assert.equal(line.status, 2);
  assert.ok(
    line.stderr.includes("file is not part of the TypeScript project: " + file),
    line.stderr,
  );

  const column = run(file + ":6:1");
  assert.equal(column.status, 2);
  assert.match(column.stderr, /--probe takes FILE:LINE without a column/);
});

void test("probes lexical bindings and narrowed types without writing to the project", () => {
  const lines = [
    "#!/usr/bin/env node",
    'export type __typewake_probe__1 = "ambient collision";',
    "export function f(value: string | number) {",
    '  type \\u005f_typewake_probe__2 = "local collision";',
    "  if (typeof value === 'string') {",
    "    return value;",
    "  }",
    "  return value;",
    "}",
  ];
  inProbeProject(lines.join("\r\n"), (probe) => {
    for (const [line, type, want] of [
      [5, "typeof value", "string | number"],
      [6, "typeof value", "string"],
      [7, "typeof value", "string | number"],
      [8, "typeof value", "number"],
      [8, "__typewake_probe__1 | __typewake_probe__2", '"ambient collision" | "local collision"'],
    ] as const) {
      const { status, stderr, stdout } = probe(line, type);
      assert.equal(status, 0, stderr);
      const trace = JSON.parse(stdout) as {
        mode: string;
        line: number;
        column: number;
        result: string;
      };
      assert.equal(trace.mode, "probe");
      assert.equal(trace.line, line);
      assert.equal(trace.column, 1);
      assert.equal(trace.result, want, `probe ${type} at line ${String(line)}`);
    }
  });
});

void test("reports diagnostics in the probe, but not unrelated project errors", () => {
  inProbeProject('const wrong: number = "bad";\nexport const ok = 1;\n', (probe) => {
    const good = probe(2, '"é猫🐈"');
    assert.equal(good.status, 0, good.stderr);
    assert.doesNotMatch(good.stdout, /TS2322|TS6196/);
    const bad = probe(2, "{ a: string;\n  b: MissingType }");
    assert.equal(bad.status, 2);
    assert.match(bad.stderr, /probe:2:6: TS2304.*MissingType/);
    assert.doesNotMatch(bad.stderr, /TS2322|TS6196/);
    const forbidden = probe(2, "string); type Injected = (number");
    assert.equal(forbidden.status, 2);
    assert.match(forbidden.stderr, /exactly one type/);
    assert.equal(probe(2, "{ // @ts-ignore\nx: MissingType }").status, 2);
  });
});

void test("rejects probe insertion inside an unbraced body, source token, or prologue", () => {
  inProbeProject(
    [
      "#!/usr/bin/env node",
      "'use strict';",
      "export function f(value: string | number) {",
      '  if (typeof value === "string")',
      "    return value;",
      "  const multiline = `first",
      "  middle",
      "  last`;",
      "  return multiline;",
      "}",
      "",
    ].join("\n"),
    (probe) => {
      for (const line of [1, 2, 5, 7]) {
        const { status, stderr } = probe(line, "typeof value");
        assert.equal(status, 2, stderr);
        assert.doesNotMatch(stderr, /TS2304/);
      }
    },
  );
});

void test("keeps comment directives and JSDoc attached to the original statement", () => {
  inProbeProject(
    [
      "export {};",
      "// @ts-expect-error",
      "const suppressed: number = 'bad';",
      "/** Documentation for fn. */",
      "function fn() {}",
      "",
    ].join("\n"),
    (probe) => {
      assert.equal(probe(2, "boolean").status, 0);
      assert.match(probe(3, "boolean").stderr, /before the comment directive/);
      assert.equal(probe(4, "boolean").status, 0);
      assert.match(probe(5, "boolean").stderr, /before the documentation comment/);
    },
  );
});

void test("distinguishes probe offsets from real trace event locations", () => {
  inProbeProject(
    [
      "export {};",
      "const start = 0;",
      "type Outer<T> = T extends string ? T : never;",
      "type Inner<T> = T extends number ? true : false;",
      "",
    ].join("\n"),
    (probe) => {
      const { status, stderr, stdout } = probe(
        2,
        '"ok" extends Outer<"ok">\n  ? Inner<1>\n  : never',
      );
      assert.equal(status, 0, stderr);
      const trace = JSON.parse(stdout) as {
        line: number;
        result: string;
        events: { alias?: string; file?: string; line?: number }[];
      };
      assert.equal(trace.line, 2);
      assert.equal(trace.result, "true");
      assert.ok(trace.events.some((event) => event.file === "<probe>" && event.line === 1));
      assert.ok(trace.events.some((event) => event.alias === "Outer" && event.line === 3));
      assert.ok(trace.events.some((event) => event.alias === "Inner" && event.line === 4));
      assert.doesNotMatch(stdout, /__typewake_probe__/);
    },
  );
});

void test("explains the failed step from the same probe at the original source line", () => {
  inProbeProject(
    [
      "export {};",
      "const start = 0;",
      "type Fits<T> = T extends { port: number } ? true : false;",
      "",
    ].join("\r\n"),
    (probe) => {
      const type = 'Fits<{\n  port: "443"\n}>';
      const trace = probe(2, type);
      assert.equal(trace.status, 0, trace.stderr);
      const { events } = JSON.parse(trace.stdout) as {
        events: { step: number; kind: string; alias?: string; line?: number }[];
      };
      const failed = events.find((e) => e.alias === "Fits" && e.kind === "false");
      assert.ok(failed);
      assert.equal(failed.line, 3);

      const why = ["--why", String(failed.step)];
      const explained = probe(2, type, ...why, "--json");
      assert.equal(explained.status, 0, explained.stderr);
      const answer = JSON.parse(explained.stdout) as {
        step: number;
        branch: string;
        diagnostics: { file: string; line: number; column: number }[];
      };
      assert.equal(answer.step, failed.step);
      assert.equal(answer.branch, "false");
      const [diagnostic] = answer.diagnostics;
      assert.match(diagnostic.file, /index\.ts$/);
      assert.equal(diagnostic.line, 3);
      assert.ok(diagnostic.column > 0);
      assert.match(explained.stdout, /port/);
      const text = probe(2, type, ...why);
      assert.equal(text.status, 0, text.stderr);
      assert.match(text.stdout, new RegExp(`#${String(failed.step)} Fits`));
      assert.match(text.stdout, /index\.ts:3:/);
      assert.equal(probe(2, type, "--why", "99999").status, 2);

      const inline = '"x" extends\n number ? 0 : 1';
      const choice = JSON.parse(probe(2, inline).stdout) as {
        events: { step: number; kind: string }[];
      };
      const step = choice.events.find((event) => event.kind === "false");
      assert.ok(step);
      const { diagnostics } = JSON.parse(
        probe(2, inline, "--why", String(step.step), "--json").stdout,
      ) as { diagnostics: { file: string; line: number; column: number }[] };
      assert.equal(diagnostics[0].file, "<probe>");
      assert.equal(diagnostics[0].line, 2);
      assert.equal(diagnostics[0].column, 2);
    },
  );
});

void test("links nested decisions to the evaluation that requested them", () => {
  const { status, stderr, stdout } = traceAt('Outer<"a">', "--json");
  assert.equal(status, 0, stderr);
  const trace = JSON.parse(stdout) as UseSiteTrace;
  assert.equal(trace.result, '"a"');
  const outer = trace.events.find(
    (event) => event.alias === "Outer" && event.kind === "true" && event.check === '"a"',
  );
  const inner = trace.events.find(
    (event) => event.alias === "Inner" && event.kind === "true" && event.check === '"xa"',
  );
  assert.ok(outer);
  assert.ok(inner);
  assert.equal(inner.parent, outer.step);
});

void test("rejects a column inside a surrogate pair", () => {
  const file = "use-site.ts";
  const line = readFileSync(join(fixtures, file), "utf8").split("\n")[2];
  const column = String(line.indexOf("🐈") + 2);
  const { status, stderr } = spawnSync(typewake, ["trace", `${file}:3:${column}`], {
    cwd: fixtures,
    encoding: "utf8",
  });
  assert.equal(status, 2);
  assert.match(stderr, /splits a UTF-16 surrogate pair/);
});

function replay(commands: string, location = "use-site.ts:6:24") {
  return spawnSync(typewake, ["trace", location, "--interactive"], {
    cwd: fixtures,
    encoding: "utf8",
    input: commands,
    timeout: 5000,
  });
}

void test("replays checks and their parents at a plain prompt", () => {
  const { status, stderr, stdout } = replay("step\nwhere\nquit\n");
  assert.equal(status, 0, stderr);
  assert.match(stdout, /\[1\/2\] Outer/);
  assert.match(stdout, /\(typewake\) \[2\/2\] Inner/);
  assert.match(stdout, /Inner \(use-site\.ts:11\)\r?\n {2}Outer \(use-site\.ts:10\)/);
  assert.equal(stdout.includes("\u001b"), false);
});

void test("replays a branch backward and stops at the start", () => {
  const { status, stderr, stdout } = replay("step\nback\nback\nquit\n");
  assert.equal(status, 0, stderr);
  assert.deepEqual(
    [...stdout.matchAll(/\[([12])\/\d+\]/g)].map((match) => match[1]),
    ["1", "2", "1"],
  );
  assert.match(stdout, /Start of trace\./);
});

void test("steps over nested checks without moving past the end", () => {
  const { status, stderr, stdout } = replay("next\nstep\nquit\n");
  assert.equal(status, 0, stderr);
  assert.match(stdout, /End of trace\./);
  assert.match(stdout, /\[2\/2\] Inner/);
});

void test("jumps by alias and line and handles end of input", () => {
  const { status, stderr, stdout } = replay("until Inner:999\nuntil Inner:11\n");
  assert.equal(status, 0, stderr);
  assert.match(stdout, /No later branch matches Inner:999\./);
  assert.match(stdout, /\[2\/2\] Inner/);
});

void test("finds branches by a displayed tuple value", () => {
  const { status, stderr, stdout } = traceAt("DropGuard<[3]>", "--find", "[3]");
  assert.equal(status, 0, stderr);
  assert.match(stdout, /DropGuard \(use-site\.ts:8\)/);
  assert.match(stdout, /Kept = \[\]/);

  const replayed = replay('find "xa"\nquit\n');
  assert.equal(replayed.status, 0, replayed.stderr);
  assert.match(replayed.stdout, /\[2\/2\] Inner/);
});

void test("lists earlier returns before the current result, with a jump target", () => {
  const origin = replay("origin result\nquit\n");
  assert.equal(origin.status, 0, origin.stderr);
  assert.match(origin.stdout, /shared type identity can have multiple sources/);
  const step = /step (\d+): Inner \(use-site\.ts:11\), inside this evaluation/.exec(origin.stdout);
  assert.ok(step);

  const jumped = replay(`goto ${step[1]}\norigin result\nquit\n`);
  assert.equal(jumped.status, 0, jumped.stderr);
  assert.match(jumped.stdout, /\[2\/2\] Inner/);
  assert.match(jumped.stdout, /No earlier conditional returned "a"/);
});

void test("exports checker identity separately from the display string", () => {
  const { status, stderr, stdout } = traceAt('Outer<"a">', "--json");
  assert.equal(status, 0, stderr);
  const trace = JSON.parse(stdout) as UseSiteTrace;
  const inner = trace.events.find(
    (event) => event.alias === "Inner" && event.kind === "result" && event.result === '"a"',
  );
  const resolvedOuter = trace.events.find(
    (event) => event.alias === "Outer" && event.kind === "result" && event.result === '"a"',
  );
  assert.ok(resolvedOuter?.resultId);
  assert.ok(inner?.resultId);
  assert.equal(resolvedOuter.resultId, inner.resultId);
});

void test("does not classify a sibling returning the same type as nested", () => {
  const { status, stderr, stdout } = replay(
    'find "ra"\norigin result\nquit\n',
    "use-site.ts:13:20",
  );
  assert.equal(status, 0, stderr);
  assert.match(stdout, /Right \(use-site\.ts:17\)/);
  assert.match(stdout, /Left \(use-site\.ts:16\), elsewhere in the trace/);
  assert.doesNotMatch(stdout, /inside this evaluation/);
});

void test("shows typewake help and the pinned compiler version", () => {
  const help = spawnSync(typewake, [], { cwd: fixtures, encoding: "utf8" });
  assert.equal(help.status, 0);
  assert.match(help.stdout, /typewake trace FILE:LINE:COLUMN/);
  assert.match(help.stdout, /flow FILE:LINE:COLUMN\s+Why does this variable have this type/);
  assert.match(help.stdout, /relation FILE:LINE\s+Why didn.t this type match/);
  assert.match(help.stdout, /call FILE:LINE\[:COLUMN\][^\n]*TS7023 location/);
  assert.match(help.stdout, /typewake tsc \[options\]\s+Run the bundled TypeScript compiler/);
  const traceHelp = spawnSync(typewake, ["trace", "--help"], { cwd: fixtures, encoding: "utf8" });
  assert.equal(traceHelp.status, 0);
  assert.match(traceHelp.stderr + traceHelp.stdout, /-json/);
  assert.match(
    traceHelp.stdout,
    /--check\s+Show project diagnostics beside the isolated type result/,
  );
  assert.match(traceHelp.stdout, /--why STEP.*printed step number/);
  const version = spawnSync(typewake, ["--version"], { cwd: fixtures, encoding: "utf8" });
  assert.equal(version.status, 0);
  assert.equal(version.stdout.trim(), "typewake 0.1.0 (TypeScript 7.1.2)");
  const invalid = spawnSync(typewake, ["demo.ts"], { cwd: fixtures, encoding: "utf8" });
  assert.equal(invalid.status, 2);
  assert.match(invalid.stderr, /unknown command demo\.ts/);
});

void test("reports the selected location in versioned JSON", () => {
  const result = spawnSync(typewake, ["trace", "--json", "use-site.ts:5:23"], {
    cwd: fixtures,
    encoding: "utf8",
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, "");
  const trace = JSON.parse(result.stdout) as UseSiteTrace;
  assert.equal(trace.schemaVersion, 1);
  assert.equal(trace.typewakeVersion, "0.1.0");
  assert.equal(trace.typescriptVersion, "7.1.2");
  assert.match(trace.file, /[\\/]use-site\.ts$/);
  assert.equal(trace.line, 5);
  assert.equal(trace.column, 22);
  assert.equal(trace.result, "[]");
});

void test("distinguishes unresolved references from a legitimate any type", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-resolve-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  writeFileSync(
    join(dir, "test.ts"),
    "type Loose = any;\ntype Good = Loose;\ntype Bad = Missing;\n",
  );
  const unresolved = spawnSync(typewake, ["trace", "test.ts:3:12", "--json"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(unresolved.status, 1);
  assert.equal(unresolved.stdout, "");
  assert.match(unresolved.stderr, /could not resolve/);
  const resolved = spawnSync(typewake, ["trace", "test.ts:2:13", "--json"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(resolved.status, 0, resolved.stderr);
  assert.equal((JSON.parse(resolved.stdout) as UseSiteTrace).result, "any");
});

void test("shows both arms of an any check as one replay step", () => {
  const text = traceAt("PickArm<any>");
  assert.equal(text.status, 0, text.stderr);
  assert.equal(text.stdout.match(/PickArm \(use-site/g)?.length, 1);
  assert.match(text.stdout, /true \+ false → (?:"yes" \| "no"|"no" \| "yes")/);

  const { status, stderr, stdout } = replay("step\nquit\n", "use-site.ts:21:20");
  assert.equal(status, 0, stderr);
  assert.match(stdout, /\[1\/1\] PickArm/);
  assert.match(stdout, /End of trace/);
});

void test("explains the checker diagnostic from a failed conditional comparison", () => {
  for (const [fragment, message] of [
    ['AcceptsRequest<{ request: { port: "443"', /The types of 'request[.]port' are incompatible/],
    ["AcceptsRequest<{ request: { port: number } }>", /Property 'token' is missing/],
  ] as const) {
    const traceRun = traceAt(fragment, "--json");
    assert.equal(traceRun.status, 0, traceRun.stderr);
    const trace = JSON.parse(traceRun.stdout) as UseSiteTrace;
    assert.equal(trace.result, "false");
    const failed = trace.events.find(
      (event) => event.alias === "AcceptsRequest" && event.kind === "false",
    );
    assert.ok(failed);
    const display = traceAt(fragment);
    assert.equal(display.status, 0, display.stderr);
    assert.match(display.stdout, new RegExp(`#${String(failed.step)} AcceptsRequest`));
    assert.doesNotMatch(display.stdout, /Object#[0-9]/);
    const explanation = traceAt(fragment, "--why", String(failed.step), "--json");
    assert.equal(explanation.status, 0, explanation.stderr);
    assert.match(explanation.stdout, /"branch":"false"/);
    assert.match(explanation.stdout, message);
    assert.match(explanation.stdout, /"details":\[/);
  }
});

void test("a successful comparison has no failure diagnostic and an unknown step is rejected", () => {
  const fragment = "AcceptsRequest<{ request: { port: number; token: string } }>";
  const traceRun = traceAt(fragment, "--json");
  assert.equal(traceRun.status, 0, traceRun.stderr);
  const trace = JSON.parse(traceRun.stdout) as UseSiteTrace;
  const accepted = trace.events.find(
    (event) => event.alias === "AcceptsRequest" && event.kind === "true",
  );
  assert.ok(accepted);

  const explanation = traceAt(fragment, "--why", String(accepted.step), "--json");
  assert.equal(explanation.status, 0, explanation.stderr);
  assert.match(explanation.stdout, /"branch":"true"/);
  assert.doesNotMatch(explanation.stdout, /"diagnostics":/);
  assert.match(explanation.stdout, /no failed comparison/);

  const unknown = traceAt(fragment, "--why", "99999");
  assert.equal(unknown.status, 2);
  assert.match(unknown.stderr, /no recorded decision at step 99999/);
});

void test("why explains the current replay step without advancing it", () => {
  const { status, stderr, stdout } = replay("why\nwhy\nquit\n", "use-site.ts:24:25");
  assert.equal(status, 0, stderr);
  assert.equal([...stdout.matchAll(/The types of 'request[.]port' are incompatible/g)].length, 2);
  assert.equal([...stdout.matchAll(/\[\d+\/\d+\]/g)].length, 1);
});

void test("records the argument and inferred binding from the rejected attempt", () => {
  function inspect(line: number, column: number) {
    const { status, stdout, stderr, error } = spawnSync(
      typewake,
      [
        "call",
        `call.ts:${String(line)}:${String(column)}`,
        "--project",
        "call-project.json",
        "--json",
      ],
      { cwd: fixtures, encoding: "utf8" },
    );
    if (error) throw error;
    assert.equal(status, 0, stderr);
    return JSON.parse(stdout) as {
      source: string;
      rejected: {
        line: number;
        column: number;
        index: number;
        argument: string;
        actual: string;
        expected: string;
        bindings?: { name: string; type: string; origin?: string }[];
      }[];
      diagnostics: { code: number }[];
    };
  }

  const inferred = inspect(15, 23);
  assert.equal(inferred.source, 'request("x", data)');
  assert.deepEqual(
    inferred.diagnostics.map(({ code }) => code),
    [2345],
  );
  const [rejection] = inferred.rejected;
  assert.equal(inferred.rejected.length, 1);
  assert.ok(rejection);
  assert.equal(rejection.argument, "data");
  assert.equal(rejection.line, 15);
  assert.equal(rejection.column, 23);
  assert.equal(rejection.index, 2);
  assert.equal(rejection.actual, "{ value: number; }");
  assert.equal(rejection.expected, "undefined");
  assert.partialDeepStrictEqual(
    rejection.bindings?.find(({ name }) => name === "T"),
    {
      name: "T",
      type: "string",
      origin: "contextual-return",
    },
  );

  const display = spawnSync(typewake, ["call", "call.ts:15:23", "--project", "call-project.json"], {
    cwd: fixtures,
    encoding: "utf8",
  });
  if (display.error) throw display.error;
  assert.equal(display.status, 0, display.stderr);
  assert.match(
    display.stdout,
    /^request\("x", data\)\n {2}rejected argument 2 at 15:23: data\n {4}actual: +\{ value: number; \}\n {4}expected: undefined\n/,
  );
  assert.match(display.stdout, /T = string \(from the expected return type\)/);
  assert.match(display.stdout, /return type after error: Promise<string>/);

  const explicit = inspect(19, 11);
  assert.deepEqual(explicit.rejected, []);
  assert.deepEqual(explicit.diagnostics, []);

  const mismatch = inspect(23, 13);
  assert.equal(mismatch.rejected[0]?.actual, '"wrong"');
  assert.equal(mismatch.rejected[0]?.expected, "number");
  assert.equal(mismatch.rejected[0]?.bindings, undefined);
});

void test("preserves stock diagnostics with call tracing instrumentation installed", () => {
  const args = ["--noEmit", "call.ts"];
  const stockResult = compile(stock, args);
  const wakeResult = compile(typewake, args);

  assert.equal(stockResult.status, 2);
  assert.equal(wakeResult.status, stockResult.status);
  assert.equal(wakeResult.stdout, stockResult.stdout);
  assert.match(wakeResult.stdout, /call\.ts\(15,23\): error TS2345/);
  assert.match(wakeResult.stdout, /call\.ts\(23,13\): error TS2345/);
  assert.equal(wakeResult.stderr, "");
});

void test("explains contextual return inference even when no argument was rejected", () => {
  function inspect(line: number, column: number) {
    const { status, stdout, stderr, error } = spawnSync(
      typewake,
      [
        "call",
        `call-context.ts:${String(line)}:${String(column)}`,
        "--project",
        "call-context-project.json",
        "--json",
      ],
      { cwd: fixtures, encoding: "utf8" },
    );
    if (error) throw error;
    assert.equal(status, 0, stderr);
    return JSON.parse(stdout) as {
      contextualType: string;
      inferenceSource?: string;
      returnType: string;
      enclosingReturn: string;
      bindings?: { name: string; type: string; origin?: string }[];
      rejected: unknown[];
      diagnostics: { code: number }[];
      enclosingDiagnostics?: { code: number }[];
    };
  }

  const bad = inspect(2, 50);
  assert.match(bad.contextualType, /NoInfer<R>/);
  assert.match(bad.inferenceSource ?? "", /NoInfer<R>/);
  assert.match(bad.returnType, /NoInfer<R>/);
  assert.equal(bad.enclosingReturn, bad.returnType);
  assert.equal(bad.bindings?.length, 1);
  assert.partialDeepStrictEqual(bad.bindings[0], {
    name: "T",
    type: "number | NoInfer<R>",
    origin: "contextual-return",
  });
  assert.deepEqual(bad.rejected, []);
  assert.deepEqual(
    bad.diagnostics.map(({ code }) => code),
    [2322],
  );
  assert.equal(bad.enclosingDiagnostics, undefined);

  const plain = inspect(3, 47);
  assert.equal(plain.contextualType, "number | PromiseLike<number>");
  assert.equal(plain.returnType, "Promise<number>");
  assert.equal(plain.enclosingDiagnostics, undefined);

  const explicit = inspect(4, 55);
  assert.equal(explicit.contextualType, bad.contextualType);
  assert.equal(explicit.inferenceSource, undefined);
  assert.equal(explicit.returnType, "Promise<number>");
  assert.deepEqual(explicit.bindings, [{ name: "T", type: "number", origin: "explicit" }]);
  assert.equal(explicit.enclosingDiagnostics, undefined);
});

void test("distinguishes retained inference candidates from the resolved binding", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-candidates-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  writeFileSync(
    join(dir, "case.ts"),
    [
      "declare function join<const T>(x: T, y: T): T;",
      "join(0, 1);",
      "join<number>(0, 1);",
      "declare function accept<T>(callback: (x: T) => void): T;",
      "accept((x: string) => {});",
      "declare function collect<const T>(...values: T[]): T;",
      "collect(0, 1, 2, 3, 4, 5, 6, 7, 8, 9);",
    ].join("\n"),
  );
  function binding(line: number) {
    const run = spawnSync(typewake, ["call", `case.ts:${String(line)}:1`, "--json"], {
      cwd: dir,
      encoding: "utf8",
    });
    assert.equal(run.status, 0, run.stderr);
    const { bindings } = JSON.parse(run.stdout) as {
      bindings: {
        name: string;
        type: string;
        covariantCandidates?: string[];
        contravariantCandidates?: string[];
        omittedCandidates?: number;
      }[];
    };
    assert.equal(bindings.length, 1);
    return bindings[0];
  }

  const joined = binding(2);
  assert.deepEqual(new Set(joined.type.split(" | ")), new Set(["0", "1"]));
  assert.deepEqual(new Set(joined.covariantCandidates), new Set(["0", "1"]));
  assert.equal(joined.contravariantCandidates, undefined);
  assert.deepEqual(binding(3), { name: "T", type: "number", origin: "explicit" });
  assert.deepEqual(binding(5).contravariantCandidates, ["string"]);
  const many = binding(7);
  assert.equal(many.covariantCandidates?.length, 8);
  assert.equal(many.omittedCandidates, 2);
});

void test("keeps stock diagnostics for contextual call returns", () => {
  const args = ["--noEmit", "--target", "es2022", "call-context.ts"];
  const stockResult = compile(stock, args);
  const wakeResult = compile(typewake, args);

  assert.equal(stockResult.status, 2);
  assert.equal(wakeResult.status, stockResult.status);
  assert.equal(wakeResult.stdout, stockResult.stdout);
  assert.match(wakeResult.stdout, /call-context\.ts\(2,\d+\): error TS2322/);
});

void test("reports a failed overload candidate separately from diagnostics", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-overload-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const source = `interface Pair<A, B> {
  readonly a: A
  readonly b: B
}
export function check<T, U, E>(
  left: Pair<T, E>,
  right: Pair<U, E>,
  pick: { (p: Pair<T | null, E>): 1; (p: unknown): 2 },
) {
  pick(right)
  const result: 1 = pick(left)
  return result
}`;
  for (const [label, fixture, line, result, enclosingCodes] of [
    ["ordered", source, 11, "2", [2322]],
    ["isolated", source.replace("  pick(right)\n", ""), 10, "1", []],
    ["unannotated", source.replace("result: 1", "result"), 11, "2", []],
  ] as const) {
    const input = join(dir, label + ".ts");
    writeFileSync(input, fixture + "\n");
    const args = ["call", input + ":" + String(line) + ":21"];
    const run = spawnSync(typewake, [...args, "--json"], { cwd: dir, encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    const trace = JSON.parse(run.stdout) as {
      returnType: string;
      diagnostics: { code: number }[];
      enclosingDiagnostics?: { code: number }[];
      rejected: unknown[];
      candidateMismatches?: {
        argument: string;
        actual: string;
        expected: string;
        relation: string;
      }[];
    };
    assert.equal(trace.returnType, result);
    assert.deepEqual(trace.diagnostics, []);
    assert.deepEqual(trace.rejected, []);
    assert.deepEqual(trace.enclosingDiagnostics?.map(({ code }) => code) ?? [], enclosingCodes);
    if (label === "isolated") {
      assert.equal(trace.candidateMismatches, undefined);
    } else {
      assert.equal(trace.candidateMismatches?.length, 1);
      const mismatch = trace.candidateMismatches[0];
      assert.ok(mismatch);
      assert.equal(mismatch.argument, "left");
      assert.equal(mismatch.actual, "Pair<T, E>");
      assert.equal(mismatch.expected, "Pair<T | null, E>");
      assert.equal(mismatch.relation, "subtype");
      const display = spawnSync(typewake, args, { cwd: dir, encoding: "utf8" });
      assert.equal(display.status, 0, display.stderr);
      assert.match(display.stdout, /Earlier subtype check rejected argument 1/);
    }
    const compileArgs = ["--noEmit", input];
    const stockRun = compile(stock, compileArgs);
    const wakeRun = compile(typewake, compileArgs);
    assert.equal(stockRun.status, enclosingCodes.length ? 2 : 0, stockRun.stdout);
    assert.equal(wakeRun.status, stockRun.status);
    assert.equal(wakeRun.stdout, stockRun.stdout);
    assert.equal(wakeRun.stderr, stockRun.stderr);
  }
});

void test("relation records the earlier assignability result it actually consumed", () => {
  const primed = relation("relation-primed.ts", 6);
  assert.ok(
    primed.some(
      (hit) =>
        hit.relation === "assignable" &&
        hit.accepted &&
        hit.at.source === "Box<U>" &&
        hit.at.target === "Box<V>" &&
        hit.from.line === 5 &&
        hit.from.source === "Box<U>" &&
        hit.from.target === "Box<T>",
    ),
  );
  assert.deepEqual(relation("relation-isolated.ts", 5), []);
});

void test("relation records reused failure during overload selection", () => {
  const ordered = relation("relation-ordered.ts", 11);
  assert.ok(
    ordered.some(
      (hit) =>
        hit.relation === "subtype" &&
        !hit.accepted &&
        hit.at.source === "Pair<T, E>" &&
        hit.from.source === "Pair<U, E>" &&
        hit.from.line === 10,
    ),
  );
  assert.deepEqual(relation("relation-order-isolated.ts", 10), []);
});

void test("relation --cost finds expensive constraints without a diagnostic location", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-constraint-cost-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "constraints.ts");
  const calls = '/* 🐱 */ count({ a: 1, b: 2 }); label({ a: "one", b: "two" });';
  writeFileSync(
    input,
    [
      "type Counts<T> = { [K in keyof T]: T[K] extends number ? number : never };",
      "type Labels<T> = { [K in keyof T]: T[K] extends string ? string : never };",
      "declare function count<T extends Counts<T>>(value: T): T;",
      "declare function label<T extends Labels<T>>(value: T): T;",
      calls,
      "",
    ].join("\n"),
  );
  const plain = spawnSync(typewake, ["relation", input + ":5", "--json"], { encoding: "utf8" });
  assert.equal(plain.status, 0, plain.stderr);
  assert.deepEqual(JSON.parse(plain.stdout), {
    schemaVersion: 1,
    file: input.replaceAll("\\", "/"),
    line: 5,
    hits: [],
    omitted: 0,
  });

  const data = spawnSync(typewake, ["relation", input, "--cost", "--json"], { encoding: "utf8" });
  assert.equal(data.status, 0, data.stderr);
  const result = JSON.parse(data.stdout) as {
    schemaVersion: number;
    fileCheckInstantiations: number;
    constraintChecks: {
      parameter: string;
      parameterDeclaration?: { line: number };
      at: { line: number; column: number; endLine: number; endColumn: number };
      inferred: string;
      constraint: string;
      ownedInstantiations: number;
      inclusiveInstantiations: number;
    }[];
  };
  assert.equal(result.schemaVersion, 1);
  const { constraintChecks } = result;
  assert.ok(constraintChecks.length > 0 && constraintChecks.length <= 8);
  let previous = result.fileCheckInstantiations;
  for (const check of constraintChecks) {
    assert.ok(check.ownedInstantiations > 0);
    assert.ok(check.ownedInstantiations <= check.inclusiveInstantiations);
    assert.ok(check.ownedInstantiations <= previous);
    previous = check.ownedInstantiations;
  }
  assert.ok(
    constraintChecks.reduce((sum, check) => sum + check.ownedInstantiations, 0) <=
      result.fileCheckInstantiations,
  );

  for (const [name, declarationLine] of [
    ["count", 3],
    ["label", 4],
  ] as const) {
    const check = constraintChecks.find(
      (item) => item.parameter === "T" && item.parameterDeclaration?.line === declarationLine,
    );
    assert.ok(check, name);
    assert.equal(check.at.line, 5);
    assert.equal(check.at.endLine, 5);
    assert.equal(check.at.column, calls.indexOf(name) + 1);
    assert.ok(check.at.endColumn > check.at.column);
    assert.ok(check.inferred.length > 0 && check.constraint.length > 0);
  }

  const stockResult = compile(stock, ["--noEmit", input]);
  const patchedResult = compile(typewake, ["--noEmit", input]);
  assert.deepEqual(
    [patchedResult.status, patchedResult.stdout, patchedResult.stderr],
    [stockResult.status, stockResult.stdout, stockResult.stderr],
  );
  assert.equal(patchedResult.status, 0, patchedResult.stdout);
});

function relation(name: string, line: number) {
  const env = { ...process.env };
  delete env.TYPEWAKE_FILE;
  const result = spawnSync(
    typewake,
    ["relation", `${name}:${String(line)}`, "--project", "relation-project.json", "--json"],
    {
      cwd: fixtures,
      env,
      encoding: "utf8",
    },
  );
  if (result.error) throw result.error;
  assert.equal(result.status, 0, result.stderr);
  const { hits, omitted } = JSON.parse(result.stdout) as {
    hits: {
      relation: string;
      accepted: boolean;
      at: { source: string; target: string };
      from: { line: number; source: string; target: string };
    }[];
    omitted: number;
  };
  assert.equal(omitted, 0);
  const patched = compile(typewake, ["--noEmit", name]);
  const clean = compile(stock, ["--noEmit", name]);
  assert.deepEqual(
    [patched.status, patched.stdout, patched.stderr],
    [clean.status, clean.stdout, clean.stderr],
  );
  return hits;
}

void test("flow reports the conditional result before the assignment and guard", () => {
  function flow(location: string) {
    const run = spawnSync(
      typewake,
      ["flow", location, "--project", "flow-project.json", "--json"],
      {
        cwd: fixtures,
        encoding: "utf8",
      },
    );
    assert.equal(run.status, 0, run.stderr);
    return JSON.parse(run.stdout) as {
      schemaVersion: number;
      reference: string;
      steps: {
        kind: string;
        line: number;
        result: string;
        whenFalse?: string;
        declared?: string;
      }[];
      diagnostics: { code: number }[];
      omitted: number;
    };
  }

  const picked = flow("flow.ts:7:3");
  assert.equal(picked.schemaVersion, 1);
  assert.equal(picked.reference, "picked");
  assert.deepEqual(
    picked.steps.map((step) => [step.kind, step.line, step.result]),
    [
      ["conditional", 5, "Bare"],
      ["assignment", 5, "Bare"],
      ["condition-true", 6, 'Bare & Record<"flags", unknown>'],
    ],
  );
  assert.equal(picked.steps[0].whenFalse, "Flagged");
  assert.equal(picked.steps[1].declared, "Bare | Flagged");
  assert.equal(picked.diagnostics[0].code, 18046);
  assert.equal(picked.omitted, 0);

  const plain = spawnSync(typewake, ["flow", "flow.ts:7:3", "--project", "flow-project.json"], {
    cwd: fixtures,
    encoding: "utf8",
  });
  assert.equal(plain.status, 0, plain.stderr);
  assert.match(plain.stdout, /if true: Bare; if false: Flagged; result: Bare/);

  const property = spawnSync(typewake, ["flow", "flow.ts:7:10", "--project", "flow-project.json"], {
    cwd: fixtures,
    encoding: "utf8",
  });
  assert.equal(property.status, 2);
  assert.match(property.stderr, /point at the receiver "picked" at 7:3/);

  const direct = flow("flow.ts:12:3");
  assert.equal(direct.steps.length, 1);
  assert.equal(direct.steps[0].result, "Flagged");
  assert.deepEqual(direct.diagnostics, []);

  const distinct = flow("flow.ts:20:3");
  assert.equal(distinct.steps[0].result, "Distinct | Flagged");
  assert.equal(distinct.steps[2].result, "Flagged");
  assert.deepEqual(distinct.diagnostics, []);

  assert.equal(flow("flow-shadow.ts:4:5").steps[0].result, "string");
  assert.equal(flow("flow-shadow.ts:6:5").steps[0].result, "number");
  assert.deepEqual(
    flow("flow-shadow.ts:11:5").steps.map((step) => step.result),
    ["boolean"],
  );
});

void test("flow distinguishes inferred empty object origins by declaration identity", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-flow-inferred-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const file = join(dir, "inferred.ts");
  const lines = [
    "declare const input: unknown;",
    "declare const condition: boolean;",
    "if (input) {",
    "  const left = condition ? {} : input;",
    "  const right = condition ? input : {};",
    "  const fromLeft: Record<string, number> = left;",
    "  const fromRight: Record<string, number> = right;",
    "  const literal = {};",
    "  const fromLiteral: Record<string, number> = literal;",
    "  {",
    "    const left: {} = {};",
    "    void left;",
    "  }",
    "}",
  ];
  writeFileSync(file, lines.join("\n") + "\n");
  const native = compile(stock, ["--noEmit", file]);
  const patched = compile(typewake, ["--noEmit", file]);
  assert.equal(native.status, 2);
  assert.deepEqual(
    [patched.status, patched.stdout, patched.stderr],
    [native.status, native.stdout, native.stderr],
  );
  assert.deepEqual(
    [...native.stdout.matchAll(/inferred\.ts\((\d+),\d+\): error TS2322/g)].map(
      (match) => match[1],
    ),
    ["6", "7"],
  );

  function flow(line: number, name: string) {
    const column = lines[line - 1].indexOf(name) + 1;
    const run = spawnSync(
      typewake,
      ["flow", file + ":" + String(line) + ":" + String(column), "--json"],
      {
        cwd: dir,
        encoding: "utf8",
      },
    );
    assert.equal(run.status, 0, run.stderr);
    return (
      JSON.parse(run.stdout) as {
        steps: {
          kind: string;
          line: number;
          result: string;
          whenTrue?: string;
          whenFalse?: string;
          whenTrueOrigin?: string;
          whenFalseOrigin?: string;
          retainedArm?: string;
          initializerOrigin?: string;
        }[];
      }
    ).steps;
  }

  const implicit = "implicit empty object from narrowing unknown";
  for (const [line, name, fromUse, kept] of [
    [4, "left", 6, "false"],
    [5, "right", 7, "true"],
  ] as const) {
    const steps = flow(line, name);
    assert.deepEqual(flow(fromUse, name), steps);
    assert.deepEqual(
      steps.map(({ kind, result }) => [kind, result]),
      [["conditional", "{}"]],
    );
    const [conditional] = steps;
    assert.equal(conditional.whenTrue, "{}");
    assert.equal(conditional.whenFalse, "{}");
    assert.equal(conditional.whenTrueOrigin, kept === "true" ? implicit : "object literal");
    assert.equal(conditional.whenFalseOrigin, kept === "false" ? implicit : "object literal");
    assert.equal(conditional.retainedArm, kept);
  }
  const literal = flow(8, "literal");
  assert.deepEqual(flow(9, "literal"), literal);
  assert.deepEqual(
    literal.map(({ kind, result, initializerOrigin }) => [kind, result, initializerOrigin]),
    [["inferred-initializer", "{}", "object literal"]],
  );
  assert.deepEqual(flow(11, "left"), []);
  assert.deepEqual(flow(12, "left"), []);
});

void test("flow instrumentation preserves stock diagnostics", () => {
  const patched = compile(typewake, ["--noEmit", "flow.ts"]);
  const plain = compile(stock, ["--noEmit", "flow.ts"]);
  assert.notEqual(plain.status, 0);
  assert.equal(patched.status, plain.status);
  assert.equal(patched.stdout, plain.stdout);
  assert.equal(patched.stderr, plain.stderr);
});

void test("checks project recursion limits without warming them with the isolated trace", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-limits-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });

  const head =
    'type Head<S extends string> = S extends `${infer C}${infer R}` ? `${C}${Head<R>}` : "";';
  const tail = 'type Tail<S extends string> = S extends `${infer C}${infer R}` ? Tail<R> : "";';
  const eq = "type Eq<A,B> = [A] extends [B] ? ([B] extends [A] ? true : false) : false;";
  const assertType = "type Assert<T extends true> = T;";
  const inputs = [
    ["Head", 48, undefined, undefined, undefined],
    ["Head", 49, 5114, "instantiationDepth", 100],
    ["Tail", 999, undefined, undefined, undefined],
    ["Tail", 1000, 2589, "tailIterations", 1000],
  ] as const;

  function check(file: string, line: number, col: number) {
    const run = spawnSync(
      typewake,
      ["trace", `${file}:${String(line)}:${String(col)}`, "--check", "--json"],
      {
        cwd: dir,
        encoding: "utf8",
        maxBuffer: 8 * 1024 * 1024,
      },
    );
    assert.equal(run.status, 0, run.error?.message ?? run.stderr);
    assert.ok(Buffer.byteLength(run.stdout) < 8192, "checked JSON should stay small");
    assert.doesNotMatch(run.stdout, /"events":/);
    const trace = JSON.parse(run.stdout) as {
      checkedLimits: {
        code: number;
        line: number;
        column: number;
        guard: string;
        value: number;
        branches?: { file: string; line: number; column: number; source: string }[];
        omittedBranches?: number;
        instantiationPath?: {
          outer: { frames: { type: string }[]; repeat: number }[];
          inner?: { frames: { type: string }[]; repeat: number }[];
          omitted?: number;
          blocked: { type: string };
        };
      }[];
      isolatedResult?: string;
    };
    for (const { branches, guard, instantiationPath } of trace.checkedLimits) {
      assert.ok((branches?.length ?? 0) <= 6);
      if (guard === "instantiationDepth") {
        assert.ok(instantiationPath);
        let depth = instantiationPath.omitted ?? 0;
        for (const group of [...instantiationPath.outer, ...(instantiationPath.inner ?? [])]) {
          depth += group.frames.length * group.repeat;
        }
        assert.equal(depth, 100);
        assert.ok(instantiationPath.blocked.type);
      } else {
        assert.equal(instantiationPath, undefined);
      }
    }
    return {
      ...trace,
      branches: trace.checkedLimits[0]?.branches,
      checkedLimits: trace.checkedLimits.map(({ code, line, column, guard, value }) => ({
        code,
        line,
        column,
        guard,
        value,
      })),
    };
  }

  function configure(files: string[]) {
    writeFileSync(
      join(dir, "tsconfig.json"),
      JSON.stringify({
        compilerOptions: { noEmit: true, strict: true, skipLibCheck: true, checkers: 1 },
        files,
      }),
    );
  }

  function stockCheck() {
    const run = spawnSync(stock, ["-p", ".", "--pretty", "false"], { cwd: dir, encoding: "utf8" });
    if (run.error) throw run.error;
    return run;
  }

  configure(["case.ts"]);
  for (const [alias, count, code, guard, value] of inputs) {
    const str = "a".repeat(count);
    const expected = alias === "Head" ? str : "";
    const source = `type Result = Assert<Eq<${alias}<"${str}">, "${expected}">>;`;
    const col = source.indexOf(alias) + 1;
    const lines = [alias === "Head" ? head : tail, eq, assertType, source];
    writeFileSync(join(dir, "case.ts"), lines.join("\n"));
    const native = stockCheck();
    assert.equal(native.status, guard ? 2 : 0, native.stdout);
    const trace = check("case.ts", 4, col);
    if (guard) {
      assert.ok(native.stdout.includes(`error TS${String(code)}: `), native.stdout);
      assert.deepEqual(trace.checkedLimits, [{ code, line: 4, column: col, guard, value }]);
    } else {
      assert.deepEqual(trace.checkedLimits, []);
    }
    assert.equal(
      trace.isolatedResult,
      alias === "Tail" && guard ? undefined : JSON.stringify(expected),
    );

    if (alias === "Tail" && !guard) {
      const full = spawnSync(typewake, ["trace", "case.ts:4:25", "--json"], {
        cwd: dir,
        encoding: "utf8",
        maxBuffer: 8 * 1024 * 1024,
      });
      assert.equal(full.status, 0, full.error?.message ?? full.stderr);
      assert.ok(Buffer.byteLength(full.stdout) > 100_000);
      assert.ok((JSON.parse(full.stdout) as UseSiteTrace).events.length >= 1000);
    }
    if (alias === "Tail" && guard) {
      lines.splice(3, 0, "// @ts-expect-error");
      writeFileSync(join(dir, "case.ts"), lines.join("\n"));
      assert.equal(stockCheck().status, 0);
      const suppressed = check("case.ts", 5, col);
      assert.deepEqual(suppressed.checkedLimits, []);
      assert.equal(suppressed.isolatedResult, undefined);
    }

    if (alias === "Head" && guard) {
      const branch = trace.branches?.[0];
      assert.ok(branch);
      assert.ok(branch.file.endsWith("case.ts"));
      assert.equal(branch.line, 1);
      assert.equal(branch.source, head.split(" ? ")[1].split(" : ")[0]);
      lines[3] = 'type Fine = Head<"">; ' + source;
      writeFileSync(join(dir, "case.ts"), lines.join("\n"));
      assert.deepEqual(check("case.ts", 4, 13).checkedLimits, []);
      lines.splice(3, 0, "// @ts-expect-error");
      writeFileSync(join(dir, "case.ts"), lines.join("\n"));
      assert.equal(stockCheck().status, 0);
      assert.deepEqual(check("case.ts", 5, lines[4].lastIndexOf("Head") + 1).checkedLimits, []);
    }
  }

  const split =
    'type Split<S extends string, A extends string = ""> = S extends `a${infer R}` ? Split<R,`${A}0`> | Split<R,`${A}1`> : 0;';
  for (const size of [18, 19]) {
    writeFileSync(join(dir, "case.ts"), split + `\ntype Count = Split<"${"a".repeat(size)}">;`);
    const native = stockCheck();
    assert.equal(native.status, size === 18 ? 0 : 2, native.stdout);
    if (size === 19) {
      assert.match(native.stdout, /TS2589/);
      const run = spawnSync(typewake, ["trace", "case.ts:2:14", "--check"], {
        cwd: dir,
        encoding: "utf8",
      });
      assert.equal(run.status, 0, run.stderr);
      assert.match(
        run.stdout,
        /case\.ts:2:14: TS2589: reached the local budget of 5000000 type instantiations\n {2}Active type instantiations \(outermost first\):\n/,
      );
      assert.match(run.stdout, /Blocked: /);
      assert.match(run.stdout, /case\.ts:1:81 {2}Split<R,/);
      assert.match(run.stdout, /\nIsolated result: \(unresolved\)\n$/);
    }
  }

  writeFileSync(join(dir, "case.ts"), "type Broken = Missing;");
  const missing = spawnSync(typewake, ["trace", "case.ts:1:15", "--check"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(missing.status, 0);
  assert.match(
    missing.stdout,
    /^TS2304 at 1:15: Cannot find name .Missing.\.\nIsolated result: \(unresolved\)\n$/,
  );
  assert.equal(stockCheck().status, 2);

  // Stock checks Box's lazy member during assignment and reports on q, not on Target.
  const bindings = 'const fine: Target = { payload: "" }, q: Target = t;';
  const initializer = `const x: Target = { payload: expand("${"b".repeat(120)}") };`;
  writeFileSync(
    join(dir, "case.ts"),
    [
      head,
      "type Box<S extends string> = { payload: Head<S> };",
      "type Target = { payload: string };",
      `declare const t: Box<"${"a".repeat(120)}">;`,
      bindings,
      "declare function expand<S extends string>(s: S): Head<S>;",
      initializer,
    ].join("\n"),
  );
  const native = stockCheck();
  assert.equal(native.status, 2);
  const q = bindings.indexOf("q:") + 1;
  const call = initializer.indexOf("expand") + 1;
  for (const [line, column] of [
    [5, q],
    [7, call],
  ] as const) {
    assert.ok(native.stdout.includes(`case.ts(${String(line)},${String(column)}): error TS5114`));
    assert.deepEqual(check("case.ts", line, column).checkedLimits, [
      { code: 5114, line, column, guard: "instantiationDepth", value: 100 },
    ]);
  }
  assert.deepEqual(check("case.ts", 5, bindings.lastIndexOf("Target") + 1).checkedLimits, [
    { code: 5114, line: 5, column: q, guard: "instantiationDepth", value: 100 },
  ]);
  assert.deepEqual(check("case.ts", 5, bindings.indexOf("Target") + 1).checkedLimits, []);
  assert.deepEqual(check("case.ts", 7, initializer.indexOf("Target") + 1).checkedLimits, []);
  const plain = spawnSync(typewake, ["trace", `case.ts:5:${String(q)}`], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(plain.status, 2);
  assert.match(plain.stderr, /no type reference/);

  // The project can prime Head<48 chars> from an earlier file before checking the 49-char use.
  writeFileSync(join(dir, "defs.ts"), "export " + head);
  for (const [file, n] of [
    ["warm", 48],
    ["use", 49],
  ] as const) {
    const str = "a".repeat(n);
    writeFileSync(
      join(dir, file + ".ts"),
      [
        'import type { Head } from "./defs.ts";',
        eq,
        assertType,
        `type R = Assert<Eq<Head<"${str}">, "${str}">>;`,
      ].join("\n"),
    );
  }
  for (const [first, second, errors] of [
    ["use.ts", "warm.ts", 1],
    ["warm.ts", "use.ts", 0],
  ] as const) {
    configure(["defs.ts", first, second]);
    assert.equal(stockCheck().status, errors ? 2 : 0);
    assert.equal(check("use.ts", 4, 20).checkedLimits.length, errors);
  }
});

void test("records how the checker merges covariant candidates", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-merge-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  writeFileSync(
    join(dir, "merge.ts"),
    [
      "interface Ref<T> { get value(): T }",
      "type WithTuple<T> = Ref<T> & [WithTuple<T>, Record<string, true | undefined>];",
      "type Row = { name: string };",
      "declare const data: WithTuple<Row[]>;",
      "declare function handler<T>(rows: Ref<T[]> | T[]): T;",
      "handler(data);",
      "handler<Row>(data);",
      "interface Root { name: string }",
      "interface Leaf extends Root { leaf: true }",
      "declare const root: Root;",
      "declare const leaf: Leaf;",
      "declare function merge<T>(a: T, b: T): T;",
      "merge(leaf, root);",
      "declare function literal<const T>(a: T, b: T): T;",
      "literal(0, 1);",
    ].join("\n"),
  );
  function inspect(line: number) {
    const run = spawnSync(typewake, ["call", `merge.ts:${String(line)}:1`, "--json"], {
      cwd: dir,
      encoding: "utf8",
    });
    assert.equal(run.status, 0, run.stderr);
    const { bindings } = JSON.parse(run.stdout) as {
      bindings: { type: string; covariantMerge?: { rule: string; result: string } }[];
    };
    assert.equal(bindings.length, 1);
    return bindings[0];
  }

  const scanned = inspect(6);
  assert.deepEqual(scanned.covariantMerge, { rule: "subtype-scan", result: scanned.type });
  assert.match(scanned.type, /WithTuple<Row\[\]>/);
  assert.equal(inspect(7).covariantMerge, undefined);
  assert.deepEqual(inspect(13).covariantMerge, { rule: "strict-supertype", result: "Root" });
  assert.deepEqual(inspect(15).covariantMerge, { rule: "same-base-literals", result: "0 | 1" });
});

void test("call accepts a line and lists usable columns when there is more than one call", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-call-line-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "calls.ts");
  const config = join(dir, "tsconfig.json");
  const lines = [
    "declare function id<T>(x: T): T;",
    "declare function factory(): () => number;",
    "\t\tconst one = id(1);",
    'const marker = "🐾"; id(id(2));',
    "const chained = factory()();",
    "const none = 0;",
  ] as const;
  writeFileSync(config, JSON.stringify({ compilerOptions: { noEmit: true }, files: ["calls.ts"] }));
  writeFileSync(input, lines.join("\n") + "\n");

  const call = (at: string) =>
    spawnSync(typewake, ["call", `${input}:${at}`, "--project", config, "--json"], {
      cwd: dir,
      encoding: "utf8",
    });

  const one = call("3");
  assert.equal(one.status, 0, one.stderr);
  const exact = call(`3:${String(lines[2].indexOf("id(") + 1)}`);
  assert.equal(exact.status, 0, exact.stderr);
  assert.deepEqual(JSON.parse(one.stdout), JSON.parse(exact.stdout));

  for (const [line, expected] of [
    [4, ["id(2)", "id(id(2))"]],
    [5, ["factory()", "factory()()"]],
  ] as const) {
    const ambiguous = call(String(line));
    assert.equal(ambiguous.status, 2, ambiguous.stderr);
    assert.match(ambiguous.stderr, /multiple calls start on that line/);
    const choices = [...ambiguous.stderr.matchAll(/:(\d+):(\d+) {2}/g)];
    assert.equal(choices.length, expected.length, ambiguous.stderr);
    const selected = choices.map(([, l, c]) => {
      const run = call(`${l}:${c}`);
      assert.equal(run.status, 0, run.stderr);
      return (JSON.parse(run.stdout) as { source: string }).source;
    });
    assert.deepEqual(selected.sort(), [...expected].sort());
  }

  const none = call("6");
  assert.equal(none.status, 2, none.stderr);
  assert.match(none.stderr, /no call starts on that line/);
});

void test("call includes diagnostics on its enclosing function name only", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-jsdoc-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "compare.js");
  const config = join(dir, "tsconfig.json");
  writeFileSync(
    config,
    JSON.stringify({
      compilerOptions: { allowJs: true, checkJs: true, noEmit: true, strict: true },
      files: ["compare.js"],
    }),
  );
  writeFileSync(
    input,
    `/** @type {(value?: unknown, other?: unknown) => string | false} */
const compare = function why(value, other) {
  if (value === other) return "";
  /** @type {string | false} */
  let answer = "";
  answer = why(value, other);
  return answer;
};

/** @type {(value?: unknown, other?: unknown) => string | false} */
const control = function whyNot(value, other) {
  if (value === other) return "";
  let answer = "";
  answer = whyNot(value, other);
  return answer;
};
`,
  );

  const stockRun = spawnSync(stock, ["-p", config], { cwd: dir, encoding: "utf8" });
  const wakeRun = spawnSync(typewake, ["tsc", "-p", config], { cwd: dir, encoding: "utf8" });
  assert.equal(stockRun.status, 2);
  assert.match(stockRun.stdout, /compare\.js\(2,26\): error TS7023/);
  assert.equal(wakeRun.status, stockRun.status);
  assert.equal(wakeRun.stdout, stockRun.stdout);

  for (const [line, codes] of [
    [6, [7023]],
    [14, []],
  ] as const) {
    const args = ["call", `${input}:${String(line)}:12`, "--project", config];
    const run = spawnSync(typewake, [...args, "--json"], { cwd: dir, encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    const trace = JSON.parse(run.stdout) as {
      diagnostics: { code: number }[];
      enclosingDiagnostics?: { code: number }[];
    };
    assert.deepEqual(trace.diagnostics, []);
    assert.deepEqual(trace.enclosingDiagnostics?.map(({ code }) => code) ?? [], codes);
    const plain = spawnSync(typewake, args, { cwd: dir, encoding: "utf8" });
    assert.equal(plain.status, 0, plain.stderr);
    assert.equal(plain.stdout.includes("implicitly has return type 'any'"), codes.length > 0);
  }
});

void test("call reports why a union-arm candidate ranks ahead of another", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-inference-arms-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });

  const source = `interface Ref<Get, Set = Get> { get value(): Get; set value(value: Set); }
type WithTuple<T, K extends PropertyKey = string> =
  Ref<T> & [WithTuple<T, K>, Record<K, true | undefined>];
type Row = { name: string };
declare const data: WithTuple<Row[]>;
type Target<T> = Ref<T[]> | T[];
declare function handler<T>(rows: Target<T>): (arg: { data?: T }) => void;
export const inferred = handler(data);
export const explicit = handler<Row>(data);
inferred({ data: { name: "example" } });
explicit({ data: { name: "example" } });
`;
  const first = "Record<string, true | undefined> | WithTuple<Row[], string>";
  for (const [name, fixture] of [
    ["original", source],
    ["reversed", source.replace("Ref<T[]> | T[]", "T[] | Ref<T[]>")],
  ]) {
    const input = join(dir, name + ".ts");
    writeFileSync(input, fixture);
    const args = ["call", input + ":8:25"];
    const run = spawnSync(typewake, [...args, "--json"], { cwd: dir, encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    const trace = JSON.parse(run.stdout) as {
      bindings: {
        covariantOrigins?: { type: string; unionArm: string }[];
        covariantMerge?: { rule: string; result: string };
        type: string;
      }[];
    };
    assert.deepEqual(trace.bindings[0]?.covariantOrigins, [
      { type: first, unionArm: "T[]" },
      { type: "Row", unionArm: "Ref<T[], T[]>" },
    ]);
    assert.deepEqual(trace.bindings[0]?.covariantMerge, { rule: "subtype-scan", result: first });
    assert.equal(trace.bindings[0]?.type, first);
    const stockRun = compile(stock, ["--noEmit", input]);
    const wakeRun = compile(typewake, ["--noEmit", input]);
    assert.equal(stockRun.status, 2);
    assert.equal(wakeRun.status, stockRun.status);
    assert.equal(wakeRun.stdout, stockRun.stdout);
    assert.equal(wakeRun.stderr, stockRun.stderr);
  }
});

void test("relation separates the union arm checked from the arm reported", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-union-relation-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "case.ts");
  writeFileSync(
    input,
    `type A = { kind: "a"; value: number };
type B = { kind: "b"; value: string };
type Target = A | B;
declare const wrong: { kind: "b"; value: number };
declare const right: { kind: "a"; value: 1 };
const failed: Target = wrong;
const passed: Target = right;
`,
  );

  function unionAt(line: number, withColumn = false) {
    const run = spawnSync(
      typewake,
      ["relation", `${input}:${String(line)}${withColumn ? ":7" : ""}`, "--json"],
      {
        cwd: dir,
        encoding: "utf8",
      },
    );
    assert.equal(run.status, 0, run.stderr);
    const { unions } = JSON.parse(run.stdout) as {
      unions?: {
        outcome: string;
        arms: {
          type: string;
          label?: string;
          outcome: string;
          rejection?: { path: string[]; source?: string; target?: string };
        }[];
        diagnosticType?: string;
        diagnosticRule?: string;
      }[];
    };
    assert.ok(unions);
    assert.equal(unions.length, 1);
    return unions[0];
  }

  const failed = unionAt(6);
  assert.deepEqual(unionAt(6, true), failed);
  assert.deepEqual(
    failed.arms.map((arm) => arm.label),
    ['kind: "a"', 'kind: "b"'],
  );
  assert.equal(failed.outcome, "rejected");
  assert.deepEqual(
    failed.arms.map(({ type, outcome }) => [type, outcome]),
    [
      ["A", "rejected"],
      ["B", "rejected"],
    ],
  );
  assert.deepEqual(failed.arms[1]?.rejection?.path, ["value"]);
  assert.equal(failed.diagnosticType, "B");
  assert.equal(failed.diagnosticRule, "discriminant");

  const display = spawnSync(typewake, ["relation", `${input}:6`], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(display.status, 0, display.stderr);
  assert.match(display.stdout, /kind: "b": rejected at value/);
  assert.match(display.stdout, /Member shown in the compiler diagnostic: kind: "b"/);

  const passed = unionAt(7);
  assert.equal(passed.outcome, "accepted");
  assert.equal(passed.arms.at(-1)?.type, "A");
  assert.equal(passed.arms.at(-1)?.outcome, "accepted");
  assert.equal(passed.diagnosticType, undefined);

  const stockRun = compile(stock, ["--noEmit", input]);
  const wakeRun = compile(typewake, ["--noEmit", input]);
  assert.equal(stockRun.status, 2);
  assert.equal(wakeRun.status, stockRun.status);
  assert.equal(wakeRun.stdout, stockRun.stdout);
});

void test("relation preserves the nested rejection through a callback this type", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-union-rejection-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "case.ts");
  const config = join(dir, "tsconfig.json");
  writeFileSync(config, JSON.stringify({ compilerOptions: { strict: true }, files: ["case.ts"] }));
  writeFileSync(
    input,
    `type A = { block: { cb: (this: { x: string }) => void } };
type B = { other: number };
declare const wrong: { block: { cb: (this: { x: number }) => void } };
declare const right: { block: { cb: (this: { x: string }) => void } };
const bad: A | B = wrong;
const good: A | B = right;
`,
  );

  for (const [line, outcome, path] of [
    [5, "rejected", ["block", "cb", "this", "x"]],
    [6, "accepted", undefined],
  ] as const) {
    const args = ["relation", `${input}:${String(line)}:7`, "--project", config, "--json"];
    const run = spawnSync(typewake, args, { cwd: dir, encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    const report = JSON.parse(run.stdout) as {
      unions: {
        outcome: string;
        arms: { type: string; rejection?: { path: string[]; source?: string; target?: string } }[];
      }[];
    };
    assert.equal(report.unions[0]?.outcome, outcome);
    assert.deepEqual(report.unions[0]?.arms.find((arm) => arm.type === "A")?.rejection?.path, path);
  }

  const stockRun = compile(stock, ["--noEmit", input]);
  const wakeRun = compile(typewake, ["--noEmit", input]);
  assert.equal(stockRun.status, 2);
  assert.equal(wakeRun.status, stockRun.status);
  assert.equal(wakeRun.stdout, stockRun.stdout);
});

void test("flow follows a loop cache hit back to the earlier check", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-flow-loop-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const config = join(dir, "tsconfig.json");

  function flow(file: string, location: string) {
    writeFileSync(
      config,
      JSON.stringify({
        compilerOptions: { strict: true, noEmit: true },
        files: [join(fixtures, file)],
      }),
    );
    const run = spawnSync(
      typewake,
      ["flow", file + ":" + location, "--project", config, "--json"],
      {
        cwd: fixtures,
        encoding: "utf8",
      },
    );
    assert.equal(run.status, 0, run.stderr + run.stdout);
    const parsed = JSON.parse(run.stdout) as {
      type?: string;
      typesObserved?: string[];
      steps: {
        kind: string;
        line: number;
        column: number;
        result: string;
        referenceLine?: number;
        referenceColumn?: number;
      }[];
    };
    const expected = file.includes("self") ? "string" : "string | true";
    if (location === "7:9") {
      assert.equal(parsed.type, undefined);
      assert.deepEqual(parsed.typesObserved, ["string", "string | true"]);
    } else {
      assert.equal(parsed.type, expected);
    }
    return parsed.steps
      .filter((step) => step.kind.startsWith("loop-"))
      .map(({ kind, line, column, result, referenceLine, referenceColumn }) => [
        kind,
        line,
        column,
        result,
        referenceLine,
        referenceColumn,
      ]);
  }

  const original = "flow-loop-self.ts";
  const control = "flow-loop-control.ts";
  const normal = "flow-loop-normal.ts";
  assert.deepEqual(flow(original, "11:25"), [
    ["loop-provisional", 5, 3, "string", 7, 9],
    ["loop-cache-write", 9, 5, "string", 7, 9],
    ["loop-cache-read", 9, 5, "string", 11, 25],
  ]);
  flow(original, "7:9");
  assert.deepEqual(flow(control, "11:25"), [
    ["loop-computed", 5, 3, "string | true", 11, 25],
    ["loop-computed", 9, 5, "string | true", 11, 25],
  ]);
  assert.deepEqual(flow(normal, "6:33"), [["loop-computed", 3, 1, "string | true", 6, 33]]);
  assert.deepEqual(flow(normal, "7:33"), [
    ["loop-cache-write", 3, 1, "string | true", 6, 33],
    ["loop-cache-read", 3, 1, "string | true", 7, 33],
  ]);

  for (const [file, exit] of [
    [original, 0],
    [control, 2],
    [normal, 0],
  ] as const) {
    const patched = compile(typewake, ["--noEmit", file]);
    const plain = compile(stock, ["--noEmit", file]);
    assert.equal(patched.status, plain.status, file);
    assert.equal(patched.status, exit, file);
    assert.equal(patched.stdout, plain.stdout, file);
    assert.equal(patched.stderr, plain.stderr, file);
  }
});

void test("flow shows a repeated recursive assignment once", () => {
  const args = ["flow", "flow-recursive.js:7:10", "--project", "flow-recursive-project.json"];
  const plain = spawnSync(typewake, args, { cwd: fixtures, encoding: "utf8" });
  assert.equal(plain.status, 0, plain.stderr);
  assert.equal(plain.stdout.match(/6:3 assignment/g)?.length, 1);
  assert.match(plain.stdout, /assigned any → string \| false/);

  const json = spawnSync(typewake, [...args, "--json"], { cwd: fixtures, encoding: "utf8" });
  assert.equal(json.status, 0, json.stderr);
  const report = JSON.parse(json.stdout) as { steps: { assigned: string; result: string }[] };
  assert.equal(report.steps.length, 1);
  assert.equal(report.steps[0].assigned, "any");
  assert.equal(report.steps[0].result, "string | false");
});

void test("call shows the return inference cycle through a union assignment", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-return-cycle-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const original = readFileSync(join(fixtures, "flow-recursive.js"), "utf8");
  const config = readFileSync(join(fixtures, "flow-recursive-project.json"), "utf8");
  writeFileSync(join(dir, "tsconfig.json"), config);
  const file = join(dir, "flow-recursive.js");

  for (const [source, returns, cycle] of [
    [original, "any", true],
    [original.replace("  /** @type {string | false} */", ""), "string", false],
    [
      original.replace("  /** @type {string | false} */", "  /** @type {string} */"),
      "string",
      false,
    ],
    [
      original.replace(
        "const compare = function",
        "const compare = /** @returns {string | false} */ function",
      ),
      "string | false",
      false,
    ],
    [original.replace("return answer;", 'return "";'), "string", false],
    [original.replace("answer = why(", "answer = compare("), "string | false", false],
  ] as const) {
    writeFileSync(file, source);
    const location = "flow-recursive.js:6:12";
    const json = spawnSync(typewake, ["call", location, "--json"], { cwd: dir, encoding: "utf8" });
    assert.equal(json.status, 0, json.stderr);
    const report = JSON.parse(json.stdout) as { returnType: string; returnCycle?: unknown };
    assert.equal(report.returnType, returns);
    assert.deepEqual(
      report.returnCycle,
      cycle
        ? {
            variable: "answer",
            declaredType: "string | false",
            readLine: 7,
            readColumn: 10,
            assignmentLine: 6,
            assignmentColumn: 3,
          }
        : undefined,
    );
    const plain = spawnSync(typewake, ["call", location], { cwd: dir, encoding: "utf8" });
    assert.equal(plain.status, 0, plain.stderr);
    assert.equal(plain.stdout.includes("return inference cycle:"), cycle);

    const native = compile(stock, ["--noEmit", "--allowJs", "--checkJs", file]);
    const patched = compile(typewake, ["--noEmit", "--allowJs", "--checkJs", file]);
    assert.equal(native.status, cycle ? 2 : 0);
    assert.deepEqual(
      [patched.status, patched.stdout, patched.stderr],
      [native.status, native.stdout, native.stderr],
    );
  }
});

void test("call accepts the TS7023 diagnostic location and follows the recorded call", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-call-diagnostic-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const original = readFileSync(join(fixtures, "flow-recursive.js"), "utf8");
  const config = readFileSync(join(fixtures, "flow-recursive-project.json"), "utf8");
  writeFileSync(join(dir, "tsconfig.json"), config);
  const file = join(dir, "flow-recursive.js");
  const source = original.replace("  answer = why", "  void why(value, other);\n  answer = why");
  writeFileSync(file, source);
  const diagnosticLocation = "flow-recursive.js:2:26";

  const compiler = spawnSync(typewake, ["tsc", "--pretty", "false"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(compiler.status, 2);
  assert.match(compiler.stdout, /flow-recursive\.js\(2,26\): error TS7023/);

  const plain = spawnSync(typewake, ["call", diagnosticLocation], { cwd: dir, encoding: "utf8" });
  assert.equal(plain.status, 0, plain.stderr);
  assert.match(plain.stdout, /^Recursive call at 7:12: why\(value, other\)/);
  assert.match(plain.stdout, /reading answer at 8:10 follows the assignment at 7:3/);

  const json = spawnSync(typewake, ["call", diagnosticLocation, "--json"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(json.status, 0, json.stderr);
  const report = JSON.parse(json.stdout) as {
    line: number;
    column: number;
    enclosingDiagnostics: { code: number }[];
  };
  assert.deepEqual([report.line, report.column], [7, 12]);
  assert.equal(report.enclosingDiagnostics[0].code, 7023);

  writeFileSync(file, source.replace("  /** @type {string | false} */", "  /** @type {string} */"));
  const control = spawnSync(typewake, ["call", diagnosticLocation], { cwd: dir, encoding: "utf8" });
  assert.equal(control.status, 2);
  assert.match(control.stderr, /no recursive return cycle.*point inside the call/);
});

void test("keeps late inferred bindings visible after repeated conditional branches", () => {
  const args = [
    "trace",
    "long-conditional-trace.ts:4:24",
    "--project",
    "long-conditional-project.json",
  ];
  for (const options of [[], ["--find", "never"]]) {
    const { status, stdout, stderr } = spawnSync(typewake, [...args, ...options], {
      cwd: fixtures,
      encoding: "utf8",
    });
    assert.equal(status, 0, stderr);
    assert.match(stdout, /#\d+ InferElement[^\n]+\n +Element = never/);
    assert.equal([...stdout.matchAll(/#\d+ /g)].length, 24);
    assert.match(stdout, /other branches/);
  }
});

void test("explains retained conditional inference candidates at signature positions", () => {
  for (const [line, column, binding, position] of [
    [6, 26, "never", "function return"],
    [7, 26, "never", "function parameter"],
    [8, 24, "never", "function return → function parameter"],
    [9, 26, "string", "type predicate"],
    [12, 24, '"return"', "function return"],
  ] as const) {
    const args = [
      "trace",
      `conditional-signature.ts:${String(line)}:${String(column)}`,
      "--project",
      "conditional-signature-project.json",
    ];
    const trace = spawnSync(typewake, [...args, "--json"], { cwd: fixtures, encoding: "utf8" });
    assert.equal(trace.status, 0, trace.stderr);
    const { events, result } = JSON.parse(trace.stdout) as { events: TraceEvent[]; result: string };
    assert.equal(result, binding);
    const step = events.find(({ infer, kind }) => kind === "true" && infer?.T === binding);
    assert.ok(step);
    const why = spawnSync(typewake, [...args, "--why", String(step.step), "--json"], {
      cwd: fixtures,
      encoding: "utf8",
    });
    assert.equal(why.status, 0, why.stderr);
    assert.deepEqual((JSON.parse(why.stdout) as { inferCandidates?: unknown }).inferCandidates, [
      { parameter: "T", binding, type: binding, position },
    ]);
  }
});

void test("call points to the initializer of an inferred callback on error", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-callback-source-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const file = join(dir, "example.ts");
  writeFileSync(
    file,
    `declare function make<T>(value: T): (arg: T) => void;
const use = (make(42));
const annotated: (arg: number) => void = make(42);
let mutable = make(42);
use("wrong");
annotated("wrong");
mutable("wrong");
use(42);
{
  const use = make("another");
  use(42);
}
`,
  );
  const cases = [
    [5, { line: 2, column: 14, source: "make(42)" }],
    [6, undefined],
    [7, undefined],
    [8, undefined],
    [11, { line: 10, column: 15, source: 'make("another")' }],
  ] as const;
  for (const [line, target] of cases) {
    const args = ["call", `${file}:${String(line)}:3`];
    const json = spawnSync(typewake, [...args, "--json"], { cwd: dir, encoding: "utf8" });
    assert.equal(json.status, 0, json.stderr);
    assert.deepEqual(
      (JSON.parse(json.stdout) as { calleeInitializer?: unknown }).calleeInitializer,
      target,
    );
  }
  const plain = spawnSync(typewake, ["call", "example.ts:5:5"], { cwd: dir, encoding: "utf8" });
  assert.equal(plain.status, 0, plain.stderr);
  assert.match(plain.stdout, /callee gets its type from example\.ts:2:14: make\(42\)/);
});

void test("shows distinct overload failures once in text and keeps every attempt in JSON", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-overload-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "example.ts");
  writeFileSync(
    input,
    `declare function pick(x: { left: 1; right?: never }): "left"
declare function pick(x: { right: 1; left?: never }): "right"
pick({ left: 1, right: 1 })
`,
  );
  writeFileSync(
    join(dir, "tsconfig.json"),
    JSON.stringify({ compilerOptions: { strict: true }, files: ["example.ts"] }),
  );
  const args = ["call", "example.ts:3:6"];
  const display = spawnSync(typewake, args, { cwd: dir, encoding: "utf8" });
  assert.equal(display.status, 0, display.stderr);
  assert.match(display.stdout, /TS2769/);
  assert.match(display.stdout, /return type after error: never/);
  assert.match(display.stdout, /expected: \{ right: 1; left\?: undefined; \}/);
  assert.match(
    display.stdout,
    /Another overload check rejected argument 1 .* → \{ left: 1; right\?: undefined; \}/,
  );
  assert.equal(display.stdout.match(/overload check rejected/g)?.length, 1);

  const run = spawnSync(typewake, [...args, "--json"], { cwd: dir, encoding: "utf8" });
  assert.equal(run.status, 0, run.stderr);
  const trace = JSON.parse(run.stdout) as {
    candidateMismatches: { relation: string }[];
  };
  assert.deepEqual(
    trace.candidateMismatches.map(({ relation }) => relation),
    ["subtype", "subtype", "assignable", "assignable"],
  );
});

void test("reports which overload passed when return types are identical", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-overload-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "select.ts");
  writeFileSync(
    input,
    `declare function choose(x: { other: number }): number
declare function choose(x: { key: string }): number
declare const weak: { key: any }
choose({ other: 42 })
choose({ key: "x" })
choose(weak)
choose({})
`,
  );
  writeFileSync(
    join(dir, "tsconfig.json"),
    JSON.stringify({ compilerOptions: { strict: true }, files: ["select.ts"] }),
  );
  for (const [site, declaration, relation, signature] of [
    [4, 1, "subtype", "(x: { other: number; }): number"],
    [5, 2, "subtype", "(x: { key: string; }): number"],
    [6, 2, "assignable", "(x: { key: string; }): number"],
  ] as const) {
    const args = ["call", `select.ts:${String(site)}:8`];
    const run = spawnSync(typewake, [...args, "--json"], { cwd: dir, encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    const trace = JSON.parse(run.stdout) as {
      returnType: string;
      selectedOverload: {
        line: number;
        column: number;
        signature: string;
        relation: string;
      };
    };
    assert.equal(trace.returnType, "number");
    assert.equal(trace.selectedOverload.line, declaration);
    assert.equal(trace.selectedOverload.column, 1);
    assert.equal(trace.selectedOverload.signature, signature);
    assert.equal(trace.selectedOverload.relation, relation);

    const display = spawnSync(typewake, args, { cwd: dir, encoding: "utf8" });
    assert.equal(display.status, 0, display.stderr);
    const check = relation === "assignable" ? "assignability" : relation;
    assert.ok(
      display.stdout.includes(
        `\n  selected overload (${check} check) at select.ts:${String(declaration)}:1\n    signature: ${signature}\n`,
      ),
      display.stdout,
    );
  }
  const rejected = spawnSync(typewake, ["call", "select.ts:7:8", "--json"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(rejected.status, 0, rejected.stderr);
  const trace = JSON.parse(rejected.stdout) as {
    selectedOverload?: unknown;
    diagnostics: { code: number }[];
  };
  assert.deepEqual(
    trace.diagnostics.map(({ code }) => code),
    [2769],
  );
  assert.equal(trace.selectedOverload, undefined);

  const compileArgs = ["--noEmit", input];
  const stockRun = compile(stock, compileArgs);
  const wakeRun = compile(typewake, compileArgs);
  assert.equal(stockRun.status, 2, stockRun.stdout);
  assert.equal(wakeRun.status, stockRun.status);
  assert.equal(wakeRun.stdout, stockRun.stdout);
  assert.equal(wakeRun.stderr, stockRun.stderr);
});

void test("locates a diagnostic shared by nested calls", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-nested-call-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  writeFileSync(
    join(dir, "nested.ts"),
    "new Promise(resolve => { resolve(); });\nnew Promise<void>(resolve => { resolve(); });\n",
  );
  writeFileSync(
    join(dir, "tsconfig.json"),
    JSON.stringify({
      compilerOptions: { strict: true, target: "es2022", noEmit: true },
      files: ["nested.ts"],
    }),
  );

  for (const [location, label, returnType, nested] of [
    ["1:5", "call returns", "Promise<unknown>", true],
    ["1:26", "return type", "void", false],
  ] as const) {
    const args = ["call", `nested.ts:${location}`];
    const plain = spawnSync(typewake, args, { cwd: dir, encoding: "utf8" });
    assert.equal(plain.status, 0, plain.stderr);
    assert.ok(plain.stdout.includes(`  ${label}: ${returnType}\n`));
    assert.ok(plain.stdout.includes(`TS2794${nested ? " in nested call" : ""} at 1:26:`));
    assert.doesNotMatch(plain.stdout, /return type after error/);
    const json = spawnSync(typewake, [...args, "--json"], { cwd: dir, encoding: "utf8" });
    assert.equal(json.status, 0, json.stderr);
    const { diagnostics } = JSON.parse(json.stdout) as {
      diagnostics: { code: number; line: number; column: number; inNestedCall?: boolean }[];
    };
    assert.equal(diagnostics.length, 1);
    assert.partialDeepStrictEqual(diagnostics[0], { code: 2794, line: 1, column: 26 });
    assert.equal(diagnostics[0]?.inNestedCall, nested ? true : undefined);
  }

  for (const [location, returnType] of [
    ["2:5", "Promise<void>"],
    ["2:32", "void"],
  ] as const) {
    const run = spawnSync(typewake, ["call", `nested.ts:${location}`], {
      cwd: dir,
      encoding: "utf8",
    });
    assert.equal(run.status, 0, run.stderr);
    assert.ok(run.stdout.includes(`  call returns: ${returnType}\n`));
    assert.doesNotMatch(run.stdout, /TS2794/);
  }
});

void test("checked trace separates an isolated type from a rejected constraint", () => {
  const file = join(fixtures, "checked-constraint", "index.ts");
  const lines = readFileSync(file, "utf8").split("\n");
  function select(line: number, column: number) {
    const run = spawnSync(
      typewake,
      ["trace", `${file}:${String(line)}:${String(column)}`, "--check", "--json"],
      {
        encoding: "utf8",
      },
    );
    assert.equal(run.status, 0, run.stderr);
    return JSON.parse(run.stdout) as {
      checkedDiagnostics?: { code: number; column: number; details?: unknown }[];
      isolatedResult?: string;
      enclosingIsolated?: { reference: string; result: string };
    };
  }

  const valid = select(3, lines[2].indexOf("Read<") + 1);
  assert.equal(valid.isolatedResult, "1");
  assert.equal(valid.checkedDiagnostics, undefined);

  const invalid = select(3, lines[2].lastIndexOf("Read<") + 1);
  assert.equal(invalid.isolatedResult, '"x  y"');
  assert.equal(invalid.checkedDiagnostics?.length, 1);
  assert.equal(invalid.checkedDiagnostics[0].code, 2344);
  assert.equal(invalid.checkedDiagnostics[0].column, lines[2].lastIndexOf("Read<") + 6);
  assert.match(JSON.stringify(invalid.checkedDiagnostics[0].details), /not assignable/);

  const plain = spawnSync(
    typewake,
    ["trace", `${file}:3:${String(lines[2].lastIndexOf("Read<") + 6)}`, "--check"],
    { encoding: "utf8" },
  );
  assert.equal(plain.status, 0, plain.stderr);
  assert.match(plain.stdout, /Type argument \{ value: "x {2}y" \} fails its constraint/);

  const suppressed = select(5, lines[4].indexOf("Read<") + 1);
  assert.equal(suppressed.isolatedResult, '"y"');
  assert.equal(suppressed.checkedDiagnostics, undefined);

  const nested = select(8, lines[7].indexOf("Read<") + 1);
  assert.equal(nested.isolatedResult, '"z"');
  assert.deepEqual(nested.enclosingIsolated, { reference: "Outer", result: '"z"[]' });
});

void test("shows where an instantiated intersection becomes never", () => {
  const dir = join(fixtures, "intersection");
  function trace(line: number, column: number, ...options: string[]) {
    const run = spawnSync(
      typewake,
      ["trace", `index.ts:${String(line)}:${String(column)}`, ...options],
      {
        cwd: dir,
        encoding: "utf8",
      },
    );
    assert.equal(run.status, 0, run.stderr);
    return run.stdout;
  }

  const wrong = JSON.parse(trace(2, 21, "--json")) as { result: string; events: TraceEvent[] };
  assert.equal(wrong.result, "never");
  const reduction = wrong.events.find((event) => event.kind === "intersection-never");
  assert.ok(reduction);
  assert.partialDeepStrictEqual(reduction, {
    line: 1,
    check: "number & string",
    result: "never",
    pattern: "T & string",
  });
  assert.match(
    trace(2, 21, "--find", "never"),
    /index\.ts:1: T & string with number & string reduced to never/,
  );
  assert.match(
    trace(2, 21, "--why", String(reduction.step)),
    /instantiated T & string as number & string at index\.ts:1/,
  );

  for (const [line, column, expected] of [
    [3, 21, '"a"'],
    [4, 28, "never"],
  ] as const) {
    const output = JSON.parse(trace(line, column, "--json")) as {
      result: string;
      events: TraceEvent[];
    };
    assert.equal(output.result, expected);
    assert.ok(!output.events.some((event) => event.kind === "intersection-never"));
  }

  for (const [compiler, args] of [
    [stock, []],
    [typewake, ["tsc"]],
  ] as const) {
    const run = spawnSync(compiler, [...args, "--project", "tsconfig.json"], {
      cwd: dir,
      encoding: "utf8",
    });
    assert.equal(run.status, 0, run.stdout || run.stderr);
    assert.equal(run.stdout, "");
    assert.equal(run.stderr, "");
  }
});

void test("expands a union result even when the checker names it after its alias", () => {
  const file = join(fixtures, "trace-union", "index.ts");
  const args = ["trace", `${file}:2:21`];
  const plain = spawnSync(typewake, args, { encoding: "utf8" });
  assert.equal(plain.status, 0, plain.stderr);
  assert.match(plain.stdout, /\bFinal\n {2}"bad" \| "fallback" \| "ok"\n/);

  const json = spawnSync(typewake, [...args, "--json"], { encoding: "utf8" });
  assert.equal(json.status, 0, json.stderr);
  assert.partialDeepStrictEqual(JSON.parse(json.stdout) as object, {
    result: "Final",
    expandedResult: '"bad" | "fallback" | "ok"',
  });

  const checked = spawnSync(typewake, [...args, "--check", "--json"], { encoding: "utf8" });
  assert.equal(checked.status, 0, checked.stderr);
  assert.partialDeepStrictEqual(JSON.parse(checked.stdout) as object, {
    isolatedResult: '"bad" | "fallback" | "ok"',
  });
});

void test("project check distinguishes a valid HeadPart result from the same displayed type after TS2589", () => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-head-part-"));
  try {
    const definition = [
      "type Part = [_?: unknown];",
      "type HeadPart<T extends unknown[]> =",
      "  (T extends [_?: unknown] ? T",
      "  : T extends [...infer H, _?: unknown] ? HeadPart<H>",
      "  : never) extends infer R extends Part ? R : never;",
    ].join("\n");
    for (const size of [96, 97]) {
      const tuple = Array.from({ length: size }, (_, index) => `p${String(index)}: number`).join(
        ", ",
      );
      writeFileSync(join(dir, "example.ts"), `${definition}\ntype R = HeadPart<[${tuple}]>;\n`);
      const args = ["--noEmit", "--strict", "--pretty", "false", "example.ts"];
      const plain = spawnSync(stock, args, { cwd: dir, encoding: "utf8" });
      const instrumented = spawnSync(typewake, ["tsc", ...args], { cwd: dir, encoding: "utf8" });
      assert.equal(plain.status, size === 96 ? 0 : 2, plain.stdout);
      assert.equal(instrumented.status, plain.status);
      assert.equal(instrumented.stdout, plain.stdout);
      assert.equal(instrumented.stderr, plain.stderr);
      const run = spawnSync(typewake, ["trace", "example.ts:6:10", "--check", "--json"], {
        cwd: dir,
        encoding: "utf8",
      });
      assert.equal(run.status, 0, run.stderr);
      const trace = JSON.parse(run.stdout) as {
        checkedLimits: {
          code: number;
          guard?: string;
          value?: number;
          instantiationPath?: {
            outer: {
              frames: { type: string; file?: string; line?: number; column?: number }[];
              repeat: number;
            }[];
          };
        }[];
        isolatedResult?: string;
      };
      assert.equal(trace.isolatedResult, "[p0: number]");
      assert.deepEqual(
        trace.checkedLimits.map(({ code, guard, value }) => ({ code, guard, value })),
        size === 96 ? [] : [{ code: 2589, guard: "instantiationDepth", value: 100 }],
      );
      if (size === 97) {
        const repeated = trace.checkedLimits[0].instantiationPath?.outer.find(
          (group) => group.repeat === 95,
        );
        assert.deepEqual(
          repeated?.frames.map(({ type, file, line, column }) => ({
            type,
            file: file && basename(file),
            line,
            column,
          })),
          [{ type: "conditional type", file: "example.ts", line: 3, column: 4 }],
        );
      }
    }
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

void test("relation --cost attributes nested members to their target declarations", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-member-cost-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const declarations = join(dir, "types.ts");
  const input = join(dir, "main.ts");
  writeFileSync(
    declarations,
    ["Source", "Target", "Duplicate"]
      .map((name) =>
        [
          `export interface ${name}<T> {`,
          "  service: { execute<U extends T>(data: U): [U, T]; };",
          "}",
        ].join("\n"),
      )
      .join("\n"),
  );
  writeFileSync(
    input,
    [
      'import type { Source, Target, Duplicate } from "./types";',
      "declare const s: Source<string>;",
      "declare function accept<P extends Target<string>>(node: P): P;",
      "declare function another<P extends Duplicate<string>>(node: P): P;",
      "accept(s); another(s);",
    ].join("\n"),
  );
  writeFileSync(
    join(dir, "tsconfig.json"),
    JSON.stringify({
      compilerOptions: { strict: true, noEmit: true },
      files: ["main.ts"],
    }),
  );

  const run = spawnSync(typewake, ["relation", "main.ts", "--cost", "--json"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(run.status, 0, run.stderr);
  const { constraintChecks } = JSON.parse(run.stdout) as {
    constraintChecks: {
      constraint: string;
      ownedInstantiations: number;
      inclusiveInstantiations: number;
      members?: {
        name: string;
        ownedInstantiations: number;
        declaration?: { file: string; line: number };
        examplePath: string[];
      }[];
    }[];
  };
  for (const [target, line] of [
    ["Target<string>", 5],
    ["Duplicate<string>", 8],
  ] as const) {
    const check = constraintChecks.find((row) => row.constraint === target);
    assert.ok(check?.members, target);
    const [method, owner] = check.members;
    assert.deepEqual([method.name, owner.name], ["execute", "service"]);
    assert.deepEqual(method.examplePath, ["service", "execute"]);
    assert.deepEqual(owner.examplePath, ["service"]);
    assert.ok(method.declaration);
    assert.equal(realpathSync(method.declaration.file), realpathSync(declarations));
    assert.equal(method.declaration.line, line);
    // The enclosing property did not also own its child's work. One extra
    // constraint on execute's type parameter U belongs to neither member.
    assert.ok(owner.ownedInstantiations > 0);
    assert.ok(method.ownedInstantiations > owner.ownedInstantiations);
    assert.equal(method.ownedInstantiations + owner.ownedInstantiations, check.ownedInstantiations);
    assert.ok(check.inclusiveInstantiations > check.ownedInstantiations);
  }
});

void test("relation --cost attributes ordinary assignment checks to compared members", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-compatibility-cost-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "assignment.ts");
  const lines = [
    "interface Source<T> { service: { execute<U extends T>(data: U): [U, T] }; }",
    "interface Target<T> { service: { execute<U extends T>(data: U): [U, T] }; }",
    "declare const s: Source<string>;",
    "export const same: Source<string> = s;",
    "export const out: Target<string> = s;",
  ];
  writeFileSync(input, lines.join("\n"));

  const run = spawnSync(typewake, ["relation", input, "--cost", "--json"], { encoding: "utf8" });
  assert.equal(run.status, 0, run.stderr);
  const report = JSON.parse(run.stdout) as {
    fileCheckInstantiations: number;
    compatibilityChecks: {
      at: { line: number; column: number };
      source: string;
      target: string;
      outcome: string;
      ownedInstantiations: number;
      members?: {
        name: string;
        declaration?: { line: number };
        examplePath: string[];
      }[];
    }[];
  };
  const check = report.compatibilityChecks.find((entry) => entry.at.line === 5);
  assert.ok(check);
  assert.equal(check.at.column, lines[4].lastIndexOf("s;") + 1);
  assert.equal(check.source, "Source<string>");
  assert.equal(check.target, "Target<string>");
  assert.equal(check.outcome, "accepted");
  assert.ok(check.ownedInstantiations > 0);
  assert.ok(check.ownedInstantiations <= report.fileCheckInstantiations);
  const member = check.members?.find((entry) => entry.name === "execute");
  assert.ok(member);
  assert.equal(member.declaration?.line, 2);
  assert.deepEqual(member.examplePath, ["service", "execute"]);
  assert.ok(!report.compatibilityChecks.some((entry) => entry.at.line === 4));

  const focused = spawnSync(typewake, ["relation", `${input}:5`, "--cost", "--json"], {
    encoding: "utf8",
  });
  assert.equal(focused.status, 0, focused.stderr);
  const selected = JSON.parse(focused.stdout) as typeof report & { line: number };
  assert.equal(selected.line, 5);
  assert.equal(selected.fileCheckInstantiations, report.fileCheckInstantiations);
  assert.deepEqual(selected.compatibilityChecks, [check]);

  const empty = spawnSync(typewake, ["relation", `${input}:4`, "--cost"], { encoding: "utf8" });
  assert.equal(empty.status, 0, empty.stderr);
  assert.match(empty.stdout, /No recorded type comparisons starting on line 4/);

  const outside = spawnSync(typewake, ["relation", `${input}:42`, "--cost"], { encoding: "utf8" });
  assert.equal(outside.status, 2);
  assert.match(outside.stderr, /line is outside the file/);

  const before = compile(stock, ["--noEmit", "--extendedDiagnostics", input]);
  const after = compile(typewake, ["--noEmit", "--extendedDiagnostics", input]);
  assert.equal(before.status, 0, before.stderr);
  assert.equal(after.status, 0, after.stderr);
  const count = /^Instantiations:\s+(\d+)$/m.exec(before.stdout)?.[1];
  assert.ok(count);
  assert.equal(/^Instantiations:\s+(\d+)$/m.exec(after.stdout)?.[1], count);
});

void test("README examples work from the repository root", () => {
  const route = spawnSync(typewake, ["trace", "examples/route.ts:5:15"], { encoding: "utf8" });
  assert.equal(route.status, 0, route.stderr);
  assert.match(route.stdout, /^RouteParams<[^\n]+ → "orgId"$/m);
  assert.match(route.stdout, /"user\/:userId" extends .+ → false → never/);

  const probe = spawnSync(
    typewake,
    ["trace", "examples/route.ts:5", "--probe", 'RouteParams<"/org/:orgId/user/:userId/">'],
    { encoding: "utf8" },
  );
  assert.equal(probe.status, 0, probe.stderr);
  assert.match(probe.stdout, / → "orgId" \| "userId"/);

  const cost = spawnSync(typewake, ["relation", "examples/compare.ts:10", "--cost"], {
    encoding: "utf8",
  });
  assert.equal(cost.status, 0, cost.stderr);
  assert.match(cost.stdout, /Source<string> → Target<string> \(accepted\)/);
  assert.match(cost.stdout, /Example comparison path: service → execute/);
});

void test("relation --cost attributes a deferred type assertion to its full expression", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-assertion-cost-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const input = join(dir, "assertion.ts");
  writeFileSync(
    input,
    [
      "interface Source<T> { service: { execute<U extends T>(data: U): [U, T] }; }",
      "interface Target<T> { service: { execute<U extends T>(data: U): [U, T] }; }",
      "declare const s: Source<string>;",
      "export const same = s as Source<string>;",
      "export const out =",
      "  s as Target<",
      "    string",
      "  >;",
      "export const wrong = { x: 1 } as { y: number };",
      "declare const numericSource: Source<number>;",
      "declare const numericTarget: Target<number>;",
      "export const ordinary = numericSource === numericTarget;",
    ].join("\n"),
  );

  type Report = {
    fileCheckInstantiations: number;
    compatibilityChecks?: {
      kind?: string;
      stage?: string;
      at: { line: number; column: number; endLine: number; endColumn: number };
      source: string;
      target: string;
      outcome: string;
      ownedInstantiations: number;
    }[];
  };
  const cost = (at: string) => {
    const run = spawnSync(typewake, ["relation", at, "--cost", "--json"], { encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    return JSON.parse(run.stdout) as Report;
  };

  const report = cost(input);
  const check = report.compatibilityChecks?.find((item) => item.kind === "assertion");
  assert.ok(check, JSON.stringify(report));
  const { line, column, endLine, endColumn } = check.at;
  assert.deepEqual([line, column, endLine, endColumn], [6, 3, 8, 4]);
  assert.equal(check.source, "Target<string>");
  assert.equal(check.target, "Source<string>");
  assert.equal(check.stage, "initial-overlap");
  assert.equal(check.outcome, "true");
  assert.ok(check.ownedInstantiations > 0);
  assert.ok(check.ownedInstantiations <= report.fileCheckInstantiations);

  assert.deepEqual(cost(input + ":6").compatibilityChecks, [check]);
  // The identity assertion has no cost. The continuation line and the
  // ordinary equality comparison must not produce an assertion row.
  for (const noCostLine of ["4", "7", "12"]) {
    assert.equal(cost(`${input}:${noCostLine}`).compatibilityChecks, undefined);
  }

  const plain = spawnSync(typewake, ["relation", input + ":6", "--cost"], { encoding: "utf8" });
  assert.equal(plain.status, 0, plain.stderr);
  assert.match(plain.stdout, /6:3-8:4 assertion: \d+ instantiations/);
  assert.match(plain.stdout, /initial overlap check: true/);

  const options = ["--noEmit", "--extendedDiagnostics", "--singleThreaded", input];
  const before = compile(stock, options);
  const after = compile(typewake, options);
  assert.match(before.stdout, /error TS2352:/);
  assert.equal(after.status, before.status);
  assert.equal(after.stdout.split(/^Files:/m)[0], before.stdout.split(/^Files:/m)[0]);
  assert.equal(
    /^Instantiations:\s+(\d+)$/m.exec(after.stdout)?.[1],
    /^Instantiations:\s+(\d+)$/m.exec(before.stdout)?.[1],
  );
});

void test("relation --cost rolls up one stock-order project check", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "typewake-project-cost-"));
  t.after(() => {
    rmSync(dir, { recursive: true, force: true });
  });
  const project = join(dir, "tsconfig.json");
  writeFileSync(
    project,
    JSON.stringify({
      compilerOptions: { strict: true, skipLibCheck: true, types: [] },
      files: ["a.ts", "b.ts", "error.ts"],
    }),
  );
  writeFileSync(
    join(dir, "shape.ts"),
    [
      "export interface Source<T> { service: { execute<U extends T>(data: U): [U, T] }; }",
      "export interface Target<T> { service: { execute<U extends T>(data: U): [U, T] }; }",
      "type Expand<T> = T extends unknown ? { value: T } : never;",
      `export type Untracked = Expand<"x" | "y" | "z">;`,
    ].join("\n"),
  );
  writeFileSync(
    join(dir, "a.ts"),
    [
      'import type { Source, Target } from "./shape";',
      "declare const s: Source<string>;",
      "export const a = s as Target<string>;",
    ].join("\n"),
  );
  writeFileSync(
    join(dir, "b.ts"),
    [
      'import type { Source, Target } from "./shape";',
      "declare const s: Source<number>;",
      "export const b: Target<number> = s;",
    ].join("\n"),
  );
  writeFileSync(
    join(dir, "error.ts"),
    [
      "// @ts-expect-error intentional",
      'export const suppressed: number = "allowed";',
      'export const error: number = "not allowed";',
    ].join("\n"),
  );

  const run = spawnSync(typewake, ["relation", "--cost", "--project", project, "--json"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(run.status, 0, run.stderr);
  const report = JSON.parse(run.stdout) as {
    projectCheckInstantiations: number;
    trackedComparisonInstantiations: number;
    unattributedInstantiations: number;
    files: { file: string; ownedInstantiations: number }[];
    omittedTrackedComparisonInstantiations?: number;
    next: {
      at: { file: string; line: number; column: number };
      ownedInstantiations: number;
    };
    diagnostics: string[];
  };
  assert.deepEqual(report.files.map((item) => basename(item.file)).sort(), ["a.ts", "b.ts"]);
  assert.ok(report.files.every((item) => item.ownedInstantiations > 0));
  assert.equal(
    report.files.reduce((sum, item) => sum + item.ownedInstantiations, 0) +
      (report.omittedTrackedComparisonInstantiations ?? 0),
    report.trackedComparisonInstantiations,
  );
  assert.equal(
    report.trackedComparisonInstantiations + report.unattributedInstantiations,
    report.projectCheckInstantiations,
  );
  assert.ok(report.unattributedInstantiations > 0);
  assert.throws(() => readFileSync(join(dir, "a.js")), { code: "ENOENT" });
  assert.ok(report.next.ownedInstantiations > 0);
  assert.equal(report.next.at.file, report.files[0]?.file);
  assert.equal(report.next.at.line, 3);
  assert.ok(report.next.at.column > 1);

  const baseline = spawnSync(
    stock,
    [
      "--project",
      project,
      "--noEmit",
      "--singleThreaded",
      "--pretty",
      "false",
      "--extendedDiagnostics",
    ],
    { cwd: dir, encoding: "utf8" },
  );
  assert.equal(baseline.status, 2, baseline.stderr);
  const stockCount = /^Instantiations:\s+(\d+)$/m.exec(baseline.stdout)?.[1];
  assert.ok(stockCount);
  assert.equal(report.projectCheckInstantiations, Number(stockCount));
  assert.equal(report.diagnostics.length, 1);
  assert.match(report.diagnostics[0] ?? "", /error\.ts\(3,\d+\): error TS2322/);
  assert.deepEqual(report.diagnostics.join("\n"), baseline.stdout.split(/^Files:/m)[0]?.trimEnd());

  const composite = join(dir, "composite.json");
  writeFileSync(
    composite,
    JSON.stringify({
      extends: "./tsconfig.json",
      compilerOptions: {
        composite: true,
        incremental: true,
        tsBuildInfoFile: "./profile.tsbuildinfo",
      },
      files: ["shape.ts", "a.ts", "b.ts"],
    }),
  );
  const profile = () =>
    spawnSync(typewake, ["relation", "--cost", "--project", composite, "--json"], {
      cwd: dir,
      encoding: "utf8",
    });
  const fresh = profile();
  assert.equal(fresh.status, 0, fresh.stderr);
  assert.doesNotMatch(fresh.stdout, /"diagnostics":/);
  for (const output of ["a.js", "a.d.ts", "profile.tsbuildinfo"]) {
    assert.throws(() => readFileSync(join(dir, output)), { code: "ENOENT" });
  }
  const buildInfo = join(dir, "profile.tsbuildinfo");
  writeFileSync(buildInfo, "not a build-info file");
  const again = profile();
  assert.equal(again.status, 0, again.stderr);
  assert.equal(again.stdout, fresh.stdout);
  assert.equal(readFileSync(buildInfo, "utf8"), "not a build-info file");

  const missing = spawnSync(typewake, ["relation", "--cost", "--json"], {
    cwd: dir,
    encoding: "utf8",
  });
  assert.equal(missing.status, 2);
});

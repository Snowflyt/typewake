import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";

type TraceEvent = {
  step: number;
  kind: string;
  line: number;
  check?: string;
  infer?: Record<string, string>;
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
  assert.match(help.stdout, /typewake COMMAND FILE:LINE:COLUMN/);
  assert.match(help.stdout, /flow\s+type narrowing at a variable reference/);
  const traceHelp = spawnSync(typewake, ["trace", "--help"], { cwd: fixtures, encoding: "utf8" });
  assert.equal(traceHelp.status, 0);
  assert.match(traceHelp.stderr + traceHelp.stdout, /-json/);
  const version = spawnSync(typewake, ["--version"], { cwd: fixtures, encoding: "utf8" });
  assert.equal(version.status, 0);
  assert.equal(version.stdout.trim(), "typewake 0.1.0 (TypeScript 7.0.2)");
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
  assert.equal(trace.typescriptVersion, "7.0.2");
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
  assert.deepEqual(
    rejection.bindings?.find(({ name }) => name === "T"),
    {
      name: "T",
      type: "string",
      origin: "contextual-return",
    },
  );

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

  assert.equal(stockResult.status, 1);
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
  assert.deepEqual(bad.bindings, [
    {
      name: "T",
      type: "number | NoInfer<R>",
      origin: "contextual-return",
    },
  ]);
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

void test("keeps stock diagnostics for contextual call returns", () => {
  const args = ["--noEmit", "--target", "es2022", "call-context.ts"];
  const stockResult = compile(stock, args);
  const wakeResult = compile(typewake, args);

  assert.equal(stockResult.status, 1);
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
      assert.match(display.stdout, /subtype candidate mismatch at argument 1/);
    }
    const compileArgs = ["--noEmit", input];
    const stockRun = compile(stock, compileArgs);
    const wakeRun = compile(typewake, compileArgs);
    assert.equal(stockRun.status, enclosingCodes.length ? 1 : 0, stockRun.stdout);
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

function relation(name: string, line: number) {
  const env = { ...process.env };
  delete env.TYPEWAKE_FILE;
  const result = spawnSync(
    typewake,
    ["relation", `${name}:${String(line)}:1`, "--project", "relation-project.json", "--json"],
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

void test("flow instrumentation preserves stock diagnostics", () => {
  const patched = compile(typewake, ["--noEmit", "flow.ts"]);
  const plain = compile(stock, ["--noEmit", "flow.ts"]);
  assert.notEqual(plain.status, 0);
  assert.equal(patched.status, plain.status);
  assert.equal(patched.stdout, plain.stdout);
  assert.equal(patched.stderr, plain.stderr);
});

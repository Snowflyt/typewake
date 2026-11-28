import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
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
const typewake = resolve("dist/typewake-tsc" + ext);

function compile(executable: string, args: string[], trace = false) {
  const env = { ...process.env };
  delete env.TYPEWAKE_FILE;
  if (trace) env.TYPEWAKE_FILE = "demo.ts";

  const result = spawnSync(
    executable,
    ["--ignoreConfig", "--strict", "--pretty", "false", ...args],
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

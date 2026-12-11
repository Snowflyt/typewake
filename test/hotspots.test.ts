import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";

const ext = process.platform === "win32" ? ".exe" : "";
const stock = resolve("dist/stock-tsc" + ext);
const typewake = resolve("dist/typewake" + ext);

function run(executable: string, args: string[], cwd: string) {
  const result = spawnSync(executable, args, { cwd, encoding: "utf8" });
  if (result.error) throw result.error;
  assert.equal(result.signal, null);
  return result;
}

void test("hotspots uses checked text and leaves build state alone", () => {
  const root = mkdtempSync(join(tmpdir(), "typewake-hotspots-"));
  try {
    writeFileSync(
      join(root, "tsconfig.json"),
      JSON.stringify({
        files: ["fixture.ts"],
        compilerOptions: {
          strict: true,
          skipLibCheck: true,
          incremental: true,
          tsBuildInfoFile: "state.buildinfo",
          noCheck: true,
        },
      }),
    );
    writeFileSync(
      join(root, "fixture.ts"),
      'const x = "猫😺";\u2028declare function f<T>(input: T): { output: T };\r\n' +
        'const y = "猫😺"; f({ value: 1 });\nconst broken: 1 = 2;\n',
    );
    const cache = join(root, "state.buildinfo");
    const missing = run(typewake, ["hotspots"], root);
    assert.equal(missing.status, 1);
    assert.match(missing.stdout, /fixture\.ts:3:18\s+call f\(/);
    assert.match(missing.stderr, /fixture\.ts\(4,7\): error TS2322:/);
    assert.ok(!existsSync(cache));

    writeFileSync(cache, "not a valid build cache");
    const present = run(typewake, ["hotspots"], root);
    assert.equal(present.status, 1);
    assert.equal(present.stdout, missing.stdout);
    assert.equal(present.stderr, missing.stderr);
    assert.equal(readFileSync(cache, "utf8"), "not a valid build cache");
    writeFileSync(
      join(root, "libs.json"),
      JSON.stringify({
        files: ["fixture.ts"],
        compilerOptions: { strict: true, lib: ["ES2022", "DOM"] },
      }),
    );
    const libs = run(typewake, ["hotspots", "--project", "libs.json"], root);
    assert.equal(libs.status, 1);
    assert.match(libs.stdout, /bundled:\/\/\/libs\/lib\.dom\.d\.ts:\d+:\d+\s+source /);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

void test("hotspots preserves the cold compiler's order-dependent diagnostic", () => {
  // The pinned compiler can compute different recursive variance in different orders.
  // https://github.com/microsoft/TypeScript/issues/65886
  const root = mkdtempSync(join(tmpdir(), "typewake-variance-"));
  const declarations = [
    "interface Err<T, E> { f(): Ok<T, E>; g(fn: (e: E) => void): void }",
    "interface Ok<T, E> { f(): Err<T, E> }",
    'type A = { tag: "a" }; type B = { tag: "b" }; type C = { tag: "c" };',
    "declare const o: Ok<number, A | B>;",
    "declare const e: Err<number, A>;",
  ].join("\n");
  const invalid = "export const result: Ok<number, A | C> = o;";
  const valid = "export const wider: Err<number, A | C> = e;";
  try {
    writeFileSync(
      join(root, "tsconfig.json"),
      JSON.stringify({
        files: ["fixture.ts"],
        compilerOptions: { strict: true, target: "es2022" },
      }),
    );
    for (const { assignments, status } of [
      { assignments: [invalid, valid], status: 1 },
      { assignments: [valid, invalid], status: 0 },
    ]) {
      writeFileSync(join(root, "fixture.ts"), [declarations, ...assignments, ""].join("\n"));
      const baseline = run(
        stock,
        [
          "--noEmit",
          "--singleThreaded",
          "--incremental",
          "false",
          "--pretty",
          "false",
          "--extendedDiagnostics",
        ],
        root,
      );
      const result = run(typewake, ["hotspots"], root);
      assert.equal(baseline.status, status);
      assert.equal(result.status, status);
      assert.equal(result.stderr, baseline.stdout.split(/^Files:/m, 1)[0]);
      const count = /^Instantiations:\s*(\d+)/m.exec(baseline.stdout)?.[1];
      assert.ok(count);
      assert.match(result.stdout, new RegExp(`^Type instantiations: ${count} total,`));
    }
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

void test("hotspots links to the ranked call in a chain", () => {
  const root = mkdtempSync(join(tmpdir(), "typewake-hotspot-call-"));
  try {
    writeFileSync(
      join(root, "tsconfig.json"),
      '{"files":["fixture.ts"],"compilerOptions":{"strict":true,"skipLibCheck":true}}',
    );
    const chain = "make().step({ one: 1 }).step({ two: 2 })";
    writeFileSync(
      join(root, "fixture.ts"),
      "interface Step<T> { step<U>(arg: U): Step<T & U>; value: T }\n" +
        "declare function make(): Step<{}>;\n" +
        'const x = "猫😺"; ' +
        chain +
        ";\n",
    );
    const result = run(typewake, ["hotspots"], root);
    assert.equal(result.status, 0, result.stderr);
    const rows = [
      ...result.stdout.matchAll(
        /^fixture\.ts:3:18\s+call (.+?) {2}self .+\n {2}call at (fixture\.ts:\d+:\d+)$/gm,
      ),
    ];
    assert.ok(
      rows.some(([, source]) => source === chain),
      result.stdout,
    );
    assert.ok(
      rows.some(([, source]) => source === "make().step({ one: 1 })"),
      result.stdout,
    );
    for (const [, source, at] of rows) {
      const call = run(typewake, ["call", at, "--json"], root);
      assert.equal(call.status, 0, call.stderr);
      const inspected: unknown = JSON.parse(call.stdout);
      assert.ok(inspected && typeof inspected === "object" && "source" in inspected);
      assert.equal(inspected.source, source);
    }
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

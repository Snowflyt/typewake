# Typewake

Typewake explains how TypeScript resolves a type reference. It runs the Go checker from TypeScript 7.0.2 and records the conditional branches it takes, the inference slots it fills, and the values it returns.

## Try it

Install Git, Node.js 22.18 or newer, and Go 1.26.4. Allow a few GiB for the upstream checkout and Go build cache.

```sh
npm ci
npm run setup:upstream
npm run build
npm test
./dist/typewake-tsc trace test/fixtures/use-site.ts:5:22
```

Use `typewake-tsc.exe` on Windows. Point at the type name or somewhere inside the reference. The command selects the innermost reference at that position. Lines and columns are 1-based; columns count UTF-16 code units, like an editor. Typewake checks with the nearest `tsconfig.json` above the file, or runs in strict mode on the file if there is no config. Use `--project path/to/tsconfig.json` to pick a different project.

- `--match AliasA,AliasB:42` narrows the explanation to the named aliases and optional declaration lines.
- `--find '[3]'` shows branches with this exact displayed type in a check, result, or successful inference slot.
- `--json` includes the recorded events and the number of events omitted by the capture limit. Each event has a step ID; `parent` links nested evaluations, and `previous` links consecutive iterations of the same conditional loop. The `checkId`, `extendsId`, `inferIds`, and `resultId` fields identify checker types within this one run.
- The text explanation skips deferred checks and shows inference slots for true branches. A false branch can still have slots in JSON: for example, `ParseInt<"bad">` can have `N: number` and still return `never`.

The trace reports conditional evaluations performed while resolving the selected reference. It may include deferred evaluations. A checker cache hit or a type that does not use conditionals can produce a value without any recorded decisions.

## Step through a trace

```sh
./dist/typewake-tsc trace test/fixtures/use-site.ts:6:24 --interactive
```

At the `(typewake)` prompt, use `step` for the next recorded branch, `next` to skip nested checks, `where` to see the enclosing checks, and `until Alias:42` to jump to a later branch by source location. Use `quit` or close stdin to leave. The prompt replays one captured evaluation, so stepping does not rerun the checker. For scripts and agents, run the same `trace` command with `--json` instead.

Use `find [3]` to jump to a later branch without knowing its alias. At a branch, `origin` looks for earlier conditional returns with the same checker type as its left operand. Use `origin extends`, `origin result`, or `origin NAME` for the right operand, result, or a named inference slot. `goto STEP` jumps to a step listed by `origin`. TypeScript reuses type identities, so an earlier match is a lead, not proof that one branch supplied the value to the other.

## Compiler build

The build applies `patches/7.0.2/compiler.patch` to temporary copies of the upstream checker and command entry point. It uses `go build -overlay` to build an instrumented compiler without modifying the upstream checkout, and builds a stock compiler for comparison tests.

For a new TypeScript version, add its patch and run the trace and stock-compiler comparisons before distributing that version.

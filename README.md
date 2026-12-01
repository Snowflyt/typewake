# Typewake

Typewake traces TypeScript's conditional type evaluation at a source location. It uses the checker from TypeScript 7.0.2, including its actual branch decisions and `infer` slots. The `call` command explains rejected call arguments.

## Try it

Extract the archive for your platform. It contains a standalone `typewake` executable (`typewake.exe` on Windows) and the example below. No Node.js or Go installation is needed to run it.

```sh
./typewake --version
./typewake trace examples/parse.ts:3:15
```

```text
ParseInt<"42"> → 42
  ParseInt (parse.ts:1): "42" extends `${infer N extends number}` → true → 42
    N = 42
```

Point at a type reference or one of its arguments. Typewake selects the innermost reference at that position. Lines and columns are 1-based; columns count UTF-16 code units. It uses the nearest `tsconfig.json` above the file, or strict mode if there is no config. Set `--project path/to/tsconfig.json` to choose a different project.

- `--match AliasA,AliasB:42` shows the named aliases and optional declaration lines.
- `--find '[3]'` shows branches with that exact displayed type in an operand, result, or successful inference slot.
- `--interactive` opens an ordinary command prompt. Try `step`, `back`, `next`, `where`, or `until Alias:42`. Use `help` to list the commands and `quit` to leave. Stepping replays the recorded evaluation without rerunning the checker.
- In the prompt, `find TYPE` jumps to a later branch by displayed value. `origin [check|extends|result|NAME]` lists earlier returns with the same checker type. `goto STEP` jumps to one of those steps. Because TypeScript reuses types, a match is a lead rather than proof of where the value came from.

At the prompt, `why` shows the compiler diagnostic for a failed `extends` comparison. For scripts, read a step number from `--json`, then run `typewake trace FILE:LINE:COLUMN --why STEP --json` to get that step’s branch and diagnostic tree. A check that succeeded or selected both arms without comparing types has no failure diagnostic.

## Rejected call arguments

```sh
./typewake call src/api.ts:42:18 --project tsconfig.json
./typewake call src/api.ts:42:18 --project tsconfig.json --json
```

Point at the rejected argument or the callee. Typewake checks the source file in compiler order and selects the innermost call at that position. It shows the actual argument type, the parameter type used in the failed check, and known type parameter bindings for the rejected signature. `contextual-return` means the checker retained inference candidates from the call's expected return type. The signature eventually cached for the call can use different bindings.

Call JSON includes `schemaVersion`, the source location and text, `rejected` argument records, and checker `diagnostics` inside the call span. These are checker diagnostics before compiler directive filtering. A successful inspection exits 0 even if the call has errors. This command records ordinary positional argument mismatches; it does not explain rest-argument, arity, or JSX failures.

## Conditional trace JSON and exit status

```sh
./typewake trace examples/parse.ts:3:15 --json
```

Stdout contains one JSON object on success. Schema version 1 includes `typewakeVersion`, `typescriptVersion`, the selected node's `file`, `line` and `column`, `source`, `result`, `events`, and `omitted`. `omitted` counts events beyond the capture limit. Event IDs `step`, `parent`, and `previous` link decisions, nested checks, and consecutive iterations of one conditional loop. `checkId`, `extendsId`, `inferIds`, and `resultId` identify checker types within a single run.

The result `never` is a successful trace. Typewake exits 0 when it resolves the reference, 1 when the checker cannot resolve it, and 2 for an invalid command, location, or project. Error messages go to stderr. The command traces the selected reference; it does not run a full project diagnostic pass.

Only conditional checks that actually run during this evaluation appear in the trace. Cached or lazy types may have a result with no events. JSON includes deferred checks and raw inference slots, including possible fallbacks on false branches; the terminal summary skips deferred checks and only displays successful slots.

## Build from source

Install Git, Node.js 22.18 or newer, and Go 1.27.0 or newer. Then run:

```sh
npm ci
npm run setup:upstream
npm run build
npm test
./dist/typewake trace test/fixtures/use-site.ts:6:24
```

The build uses an overlay on the pinned TypeScript source and also builds a stock checker for comparison tests. It does not change the upstream checkout.

## Package a release

Install `tar`, then run `npm run build -- --release <target>` for each platform.

| Platform  | Targets                      |
| --------- | ---------------------------- |
| macOS 13+ | `darwin-arm64`, `darwin-x64` |
| Linux     | `linux-arm64`, `linux-x64`   |
| Windows   | `win32-arm64`, `win32-x64`   |

Each target produces a `.tar.gz` and a SHA-256 checksum in `dist/`. Linux builds are statically linked, so they do not need a glibc-specific or musl-specific package. Archives include license texts and upstream notices.

After building all six, run `npm run pack:npm`. It verifies the archive checksums and writes a CLI tarball plus six platform tarballs to `dist/npm/`. npm installs the binary for its current platform as an optional dependency. To release on npm, publish the six `@typewake/<target>` packages before `typewake`.

## License

Typewake's original source code is subject to the [Mozilla Public License 2.0](LICENSE).
The source for each release is available under its version tag in the
[Typewake repository](https://github.com/Snowflyt/typewake).

The bundled TypeScript compiler and Go code retain their upstream licenses;
see [LICENSES](LICENSES/).

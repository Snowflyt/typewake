# Typewake

Typewake traces TypeScript's conditional type evaluation at a source location. It uses the checker from TypeScript 7.0.2, including its actual branch decisions and `infer` slots.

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

## JSON and exit status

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
./dist/typewake trace examples/parse.ts:3:15
```

The build uses an overlay on the pinned TypeScript source and also builds a stock checker for comparison tests. It does not change the upstream checkout.

For release archives, install `tar` and run `npm run build -- --release <target>`. Supported targets are `linux-x64`, `darwin-arm64`, and `win32-x64`. Each build writes a `.tar.gz` and a SHA-256 checksum to `dist/`; packaging does not publish anything. The archive includes license texts and upstream notices.

## License

Typewake's original source code is subject to the [Mozilla Public License 2.0](LICENSE).
The source for each release is available under its version tag in the
[Typewake repository](https://github.com/Snowflyt/typewake).

The bundled TypeScript compiler and Go code retain their upstream licenses;
see [LICENSES](LICENSES/).

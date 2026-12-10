# typewake

typewake traces TypeScript's conditional type evaluation at a source location. It uses the checker from TypeScript 7.0.2, including its actual branch decisions and `infer` slots. The `call` command explains call-site inference and rejected arguments.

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

Point at a type reference or one of its arguments. typewake selects the innermost reference at that position. Lines and columns are 1-based; columns count UTF-16 code units. It uses the nearest `tsconfig.json` above the file, or strict mode if there is no config. Set `--project path/to/tsconfig.json` to choose a different project. For long traces, the summary gives space to inferred bindings and different source locations. `--json` includes the recorded steps in evaluation order.

- `--match AliasA,AliasB:42` shows the named aliases and optional declaration lines.
- `--find '[3]'` shows branches with that exact displayed type in an operand, result, or successful inference slot.
- `--interactive` opens an ordinary command prompt. Try `step`, `back`, `next`, `where`, or `until Alias:42`. Use `help` to list the commands and `quit` to leave. Stepping replays the recorded evaluation without rerunning the checker.
- In the prompt, `find TYPE` jumps to a later branch by displayed value. `origin [check|extends|result|NAME]` lists earlier returns with the same checker type. `goto STEP` jumps to one of those steps. Because TypeScript reuses types, a match is a lead rather than proof of where the value came from.

Use `typewake trace FILE:LINE:COLUMN --why STEP` with a printed step number (or `why` at the prompt). It shows the compiler diagnostic for a failed `extends` comparison and any recorded candidates from function signature positions. Add `--json` for the same evidence as structured data.

To try a type that isn't written in the project, give the line before which to evaluate it:

```sh
./typewake trace examples/parse.ts:3 --probe 'ParseInt<"bad">'
./typewake trace examples/parse.ts:3 --probe 'ParseInt<"bad">' --why 2
```

Use the step number from the first command. The same probe runs in the lexical scope at that line, using an in-memory copy of the file. A line starting a statement or closing a block works; the middle of an expression does not. Original declarations keep their source lines. `<probe>:1` means the first line of the type you supplied.

## Call-site inference

```sh
./typewake call src/api.ts:42:18 --project tsconfig.json
./typewake call src/api.ts:42:18 --project tsconfig.json --json
```

Point at the callee or an argument. When a call fails and the callee is a local inferred `const` initialized by another call, the output points to that initializer. For TS7023, use the function-name location printed by the compiler; typewake follows the recorded recursive call and prints its location. typewake checks the file in compiler order and selects the innermost call at that position. You can inspect a call even when its arguments all pass, for example when an async callback returns the wrong type.

- `contextualType` is the type expected at the call expression. `inferenceSource` is the input recorded when the checker used return-type context to infer a generic argument. They can differ.
- `returnType` is the return type of the signature the checker resolved. `bindings` contains the known type arguments observed for that signature, and `enclosingReturn` shows what the containing function returns.
- `selectedOverload` shows the signature that passed, where it is declared, and whether the checker chose it by subtype or assignability. It appears when typewake observes a successful overload check.
- For a recursive call evaluated while narrowing a returned local variable, `returnCycle` shows the read, the assignment that triggered the call, and the local’s declared type.
- A binding's `covariantCandidates` and `contravariantCandidates` are the inference inputs the checker retained at that attempt’s priority. For `join(0, 1)`, the candidates can be `0` and `1` while the binding is `0 | 1`. When the checker retained candidates from different union arms, `covariantOrigins` can show the arms and match depths. Each candidate list shows up to eight entries; `omittedCandidates` counts the rest.
- `covariantMerge` records the rule and result of merging several retained covariant candidates, before any final constraint handling. In a subtype scan a later candidate replaces the current type only when it is a supertype of it. For example, this can explain why the earlier of two incomparable candidates survives.
- `rejected` keeps the actual and expected types and bindings from a failed positional-argument check. The rejected signature can differ from the resolved one.

- `candidateMismatches` records failed positional-argument comparisons during signature selection. Each entry names the subtype or assignability pass. A later candidate can still succeed.

Call JSON uses schema version 1. Checker errors inside the call are in `diagnostics`; errors at an enclosing expression or function can appear in `enclosingDiagnostics`. Both are before compiler directive filtering. Inspection exits 0 even if the compiler reports an error. Rejection details do not cover rest-argument, arity, or JSX checks.

## Union comparisons and reused results

```sh
./typewake relation src/api.ts:42
./typewake relation src/api.ts:42 --json
```

Inspect assignability to unions and reused comparisons on the line. For a union, see which arms the checker tried, a nested rejection path and its compared types, and the arm used in the diagnostic. A recursive assumption is accepted by the checker. A cache hit shows its result and the earlier comparison in the same file that populated the entry. A compiler location with a column also works; the query covers the whole line. When union comparisons are present, use `--json` to see the individual cache hits. A short member label, such as `kind: "a"`, is available when a literal property distinguishes the observed members.

Only reuse between distinct type pairs is shown. An empty list means no such reuse was recorded on the selected line, within the single-file capture; it is not an independent assignability check. JSON uses schema version 1.

When a file checks slowly even without a diagnostic, use `./typewake relation src/api.ts --cost` to find type comparisons that instantiated the most types. It reports compatibility checks for assignments, arguments, and returns, and checks of inferred type arguments against their constraints. Each group shows up to eight checks with their source location and the pair of types compared. Add a line number (`src/api.ts:42`) to rank only comparisons that start on that line. The full file is still checked, and the JSON file total still covers the full file. This counts instantiations inside comparisons, not time or the work of building either input before comparing them. Checks that instantiated no types are not shown.

`--json` reports the rows in `compatibilityChecks` and `constraintChecks`. A row's `ownedInstantiations` excludes work recorded in nested constraint comparisons. `inclusiveInstantiations` includes that work, so do not add inclusive counts across rows. Each check also lists up to three target members ranked by instantiations directly inside their property comparisons. Nested member and constraint work is subtracted before aggregating visits to the same declaration. The example path is one observed chain of member comparisons, not a source-level call stack. Cached comparisons can do little or no new work; changing one declaration can affect costs charged elsewhere. All locations are 1-based, with UTF-16 columns and exclusive ends.

## Control-flow narrowing

```sh
./typewake flow src/api.ts:42:18 --json
```

Point at the variable being read. The result gives its type at that reference, or lists the different types if the checker visited the same read more than once. In JSON these are `type` and `typesObserved`. Each step records the observed source location and type; a guard also gives the checked expression and branch in `kind`. For direct union assignments, typewake reports the declared, assigned and resulting types. If a direct conditional initializer was observed producing the assigned type, it also reports both arms and their joined result.

For an inferred `const` with a direct conditional or object-literal initializer, point at the variable's name in its declaration or at a later use. A conditional can show each arm's origin even when their types print the same, and `retainedArm` identifies the one input type the checker returned, when only one matches. This describes type reduction, not which branch JavaScript runs. An `inferred-initializer` step gives the declaration type if the initializer is an object literal or the conditional result does not already show that type.

For an identifier that reaches a loop, `loop-computed` reports a fresh result and `loop-cache-read` reports reuse. When the original cache write was observed, typewake also shows which reference caused it and any matching provisional result observed while checking the first path into that loop. A loop step points to the loop header; `referenceLine` and `referenceColumn` point to the reference being checked at that step.

JSON uses schema version 1. `diagnostics` contains checker diagnostics overlapping the reference, before directive filtering. Inspection exits 0 even if the checker reports an error. An empty `steps` array means no supported transition was observed at this reference, not that the checker skipped control flow.

## Conditional trace JSON and exit status

```sh
./typewake trace examples/parse.ts:3:15 --json
```

Stdout contains one JSON object on success. Schema version 1 includes `typewakeVersion`, `typescriptVersion`, the selected node's `file`, `line` and `column`, `source`, `result`, `events`, and `omitted`. `omitted` counts events beyond the capture limit. Event IDs `step`, `parent`, and `previous` link decisions, nested checks, and consecutive iterations of one conditional loop. `checkId`, `extendsId`, `inferIds`, and `resultId` identify checker types within a single run.

`resultShape` reports whether an object result is a `tuple`, `array`, or `object`. When expanding an aliased object changes its display, `expandedResult` adds a bounded checker rendering; it may abbreviate members.

The result `never` is a successful trace. typewake exits 0 when it resolves the reference, 1 when the checker cannot resolve it, and 2 for an invalid command, location, or project. Error messages go to stderr. By default this is an isolated evaluation of the reference.

Use `typewake trace FILE:LINE:COLUMN --check` to see project diagnostics alongside the isolated type. For example, a generic pipeline can evaluate to `number[]` in isolation while the project rejects a type argument.

The check includes diagnostics at the selected position or inside the selected type reference. If that reference directly annotates a variable, the check also includes diagnostics on that variable’s name. Add `--json` for the compiler's full diagnostic messages and locations. At a rejected nested type argument, the output also shows the enclosing reference. For TS2589, `checkedLimits` gives the observed guard and counter.

For a nested-depth or local-budget limit, `instantiationPath` shows the active stack, outermost first. Each group gives the frames and the number of times it repeats. `blocked` identifies the next instantiation that the checker refused to enter. Long stacks retain the beginning and end, with a count of omitted middle frames. Locations identify declarations when available. An unnamed conditional type points to the condition in the original source. At the local budget limit, this shows where the checker stopped, not which types used the most of the budget.

Named union results include their members in the trace and in checked inspection. Checked inspection exits 0 when it completes, even when it finds a project error. Use `typewake tsc --noEmit` for the compiler's exit status. Omit `--check` to trace the isolated evaluation.

The trace shows conditional checks that run during this evaluation. It also shows intersections that collapse to `never` during instantiation when the trace observed a single source expression for that intersection. Use `--find never` to locate these steps. Cached or lazy types may have a result with no events. JSON includes deferred checks and raw inference slots, including possible fallbacks on false branches; the terminal summary skips deferred checks and only displays successful slots.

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

typewake's original source code is subject to the [Mozilla Public License 2.0](LICENSE).
The source for each release is available under its version tag in the
[typewake repository](https://github.com/Snowflyt/typewake).

The bundled TypeScript compiler and Go code retain their upstream licenses;
see [LICENSES](LICENSES/).

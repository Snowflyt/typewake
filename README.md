# Typewake

Typewake records how the TypeScript checker evaluates conditional types. The prototype follows the Go checker in TypeScript 7.0.2, including `infer`, branch selection, and tail-loop transitions.

## Try it

Install Git, Node.js 22.18 or newer, and Go 1.26.4. Allow a few GiB for the upstream checkout and Go build cache.

```sh
npm ci
npm run setup:upstream
npm run build
npm test
TYPEWAKE_FILE=demo.ts ./dist/typewake-tsc --ignoreConfig --strict --noEmit test/fixtures/demo.ts
```

CI builds and tests on Linux, macOS, and Windows.

The build applies `patches/7.0.2/checker.patch` to a temporary copy of the upstream checker, then passes that file and the shared trace code to `go build -overlay`. It produces a stock compiler for tests and a separate instrumented compiler in `dist/`.

The trace is JSONL on stderr. `TYPEWAKE_FILE` matches the basename of the file declaring the conditional type. An `infer` event field reports the checker slots at the decision, which can include constraint fallbacks. For example, `ParseInt<"bad">` can have `N: number` in the slot and still take the false branch to `never`.

For a new TypeScript version, add its patch and run the trace and stock-compiler comparisons before distributing that version. The prototype supports one version and runs from source; use-site selection and prebuilt distributions are future work.

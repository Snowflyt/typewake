# typewake

typewake inspects what TypeScript's checker did at a source location. It can show why a conditional type took a branch, what a generic call inferred, how a variable narrowed, and which type comparisons did the most instantiation work.

It bundles the TypeScript 7.0.2 checker (the Go implementation), not your project's installed TypeScript. Use `tsc` to find the error, then point typewake at the check you want to understand.

![Terminal recording: typewake traces the failed match and probes the route with a trailing slash](docs/route.gif)

## Try it

Install Git, Node.js 22.18 or newer, and Go 1.27.0 or newer. From a clone of this repository:

```sh
npm ci
npm run setup:upstream
npm run build
```

The executable is `./dist/typewake` (`dist/typewake.exe` on Windows). It runs without Node.js or Go. The build also produces a stock TypeScript compiler for comparison tests.

If you have a native archive, use `./typewake` (`typewake.exe` on Windows) from the extracted folder. If typewake is on your PATH, use `typewake` and run the examples from a [source checkout](https://github.com/Snowflyt/typewake).

## Why did this type lose a route parameter?

[`examples/route.ts`](examples/route.ts) is supposed to extract both parameter names:

```ts
type RouteParams<T extends string> = T extends `${string}:${infer Name}/${infer Rest}`
  ? Name | RouteParams<Rest>
  : never;

type Params = RouteParams<"/org/:orgId/user/:userId">;
```

```sh
./dist/typewake trace examples/route.ts:5:15
```

The result is just `"orgId"`. The trace shows why: the first match inferred `Rest = "user/:userId"`, and that string didn't match the pattern because it has no slash after the parameter. Try the same type with a trailing slash, without editing the file:

```sh
./dist/typewake trace examples/route.ts:5 --probe 'RouteParams<"/org/:orgId/user/:userId/">'
```

The result is now `"orgId" | "userId"`. To fix the type, give the last parameter its own branch:

```ts
type RouteParams<T extends string> = T extends `${string}:${infer Name}/${infer Rest}`
  ? Name | RouteParams<Rest>
  : T extends `${string}:${infer Last}`
    ? Last
    : never;
```

## What else can I inspect?

| Question                                                         | Command                                     |
| ---------------------------------------------------------------- | ------------------------------------------- |
| Which conditional type branches ran?                             | `typewake trace file.ts:line:column`        |
| What did a generic call infer, or why did it reject an argument? | `typewake call file.ts:line[:column]`       |
| Where did a narrowed variable type come from?                    | `typewake flow file.ts:line:column`         |
| Which union members did an assignment get compared against?      | `typewake relation file.ts:line`            |
| Which comparisons instantiated the most types?                   | `typewake relation file.ts --cost`          |
| Where did the project instantiate the most types?                | `typewake hotspots --project tsconfig.json` |

For example, run `./dist/typewake relation examples/compare.ts:10 --cost`. The assignment succeeds, but most of its comparison work happens inside `service.execute`. The numbers are instantiations attributed to comparisons, not elapsed time or a complete profile of the file.

typewake uses the nearest `tsconfig.json` by default. If the root config only lists project references, pass the config that includes the file, for example `--project tsconfig.app.json`. Locations use one-based lines and UTF-16 columns. The inspection commands support `--json`. Use `typewake tsc` to run the bundled compiler normally.

[Command reference](docs/commands.md) · [Packaging](docs/releases.md)

## License

typewake is licensed under [MPL-2.0](LICENSE). The bundled TypeScript and Go code retain their [upstream licenses](LICENSES/).

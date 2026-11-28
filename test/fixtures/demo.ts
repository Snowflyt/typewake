export type ParseInt<S> = S extends `${infer N extends number}` ? N : never;
export type Parsed = ParseInt<"42" | "bad" | "1.5">;

export type TrimLeft<S extends string> = S extends ` ${infer Rest}` ? TrimLeft<Rest> : S;
export type Trimmed = TrimLeft<"  meow">;

type Equal<A, B> =
  (<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;
type Assert<T extends true> = T;
type CheckParsed = Assert<Equal<Parsed, 42 | 1.5>>;
type CheckTrimmed = Assert<Equal<Trimmed, "meow">>;

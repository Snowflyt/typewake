import type { ParseInt } from "./aliases.js";

export type Values = /* 🐈 */ [ParseInt<"42">, ParseInt<"bad">];
export type Nested = ParseInt<ParseInt<"7">>;
export type Digits = DropGuard<[3]>;
export type Branches = Outer<"a">;

type DropGuard<T extends number[]> = T extends [...infer Kept, number] ? Kept : T;

type Outer<T> = T extends string ? Inner<`x${T}`> & ("a" | "b") : never;
type Inner<T> = T extends `x${infer Rest}` ? Rest : never;

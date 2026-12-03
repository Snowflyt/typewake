import type { ParseInt } from "./aliases.js";

export type Values = /* 🐈 */ [ParseInt<"42">, ParseInt<"bad">];
export type Nested = ParseInt<ParseInt<"7">>;
export type Digits = DropGuard<[3]>;
export type Branches = Outer<"a">;

type DropGuard<T extends number[]> = T extends [...infer Kept, number] ? Kept : T;

type Outer<T> = T extends string ? Inner<`x${T}`> & ("a" | "b") : never;
type Inner<T> = T extends `x${infer Rest}` ? Rest : never;

export type Twin = TwinChecks<"a">;

type TwinChecks<T> = T extends string ? Left<`l${T}`> & Right<`r${T}`> : never;
type Left<T> = T extends `l${infer Tail}` ? Tail : never;
type Right<T> = T extends `r${infer Tail}` ? Tail : never;

type PickArm<T> = T extends string ? "yes" : "no";

export type Both = PickArm<any>;

type AcceptsRequest<T> = T extends { request: { port: number; token: string } } ? true : false;
export type WrongPort = AcceptsRequest<{ request: { port: "443"; token: string } }>;
export type MissingToken = AcceptsRequest<{ request: { port: number } }>;
export type ValidRequest = AcceptsRequest<{ request: { port: number; token: string } }>;

type KeepSlots<T> = { [K in keyof T]: boolean };
type RemapSlots<T> = { [K in keyof T as K]: T[K] };
export type Kept = KeepSlots<[first: number, second: string]>;
export type Remapped = RemapSlots<[first: number, second: string]>;

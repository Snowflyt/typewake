type FromReturn<F> = F extends () => infer T ? T : "mismatch";
type FromParameter<F> = F extends (value: infer T) => void ? T : "mismatch";
type FromNested<F> = F extends () => (value: infer T) => void ? T : "mismatch";
type FromPredicate<F> = F extends (value: unknown) => value is infer T ? T : "mismatch";

export type Returned = FromReturn<() => never>;
export type Accepted = FromParameter<(value: never) => void>;
export type Nested = FromNested<() => (value: never) => void>;
export type Narrowed = FromPredicate<(value: unknown) => value is string>;

type FromBoth<F> = F extends (value: infer T) => infer T ? T : "mismatch";
export type Mixed = FromBoth<(value: string) => "return">;

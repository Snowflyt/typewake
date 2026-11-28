type ParseInt<S> = S extends `${infer N extends number}` ? N : never;

type Parsed = ParseInt<"42">;
type Rejected = ParseInt<"bad">;

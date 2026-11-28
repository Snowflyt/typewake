export type ParseInt<S> = S extends `${infer N extends number}` ? N : never;

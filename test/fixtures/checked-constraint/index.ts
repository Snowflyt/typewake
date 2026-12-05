type Read<T extends { value: number }> = T["value"];

export type Valid = Read<{ value: 1 }>; export type Broken = Read<{ value: "x  y" }>;
// @ts-expect-error
export type Suppressed = Read<{ value: "y" }>;

type Outer<T> = T[];
export type Nested = Outer<Read<{ value: "z" }>>;

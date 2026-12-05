type Narrow<T> = T & string;
export type Wrong = Narrow<number>;
export type Right = Narrow<"a">;
export type AlreadyNever = Narrow<never>;

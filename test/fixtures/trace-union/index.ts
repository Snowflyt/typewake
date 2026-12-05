type Options<T extends string> = T extends unknown ? T | "fallback" : never;
export type Final = Options<"ok" | "bad">;

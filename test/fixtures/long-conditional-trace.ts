type InferElement<T> = T extends [infer Element] ? Element : never;
type Inspect<T> = Extract<keyof T, "result"> extends never ? InferElement<T> : never;

export type Input = Inspect<[never]>;

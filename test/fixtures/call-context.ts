type R = number | PromiseLike<number>;
const bad: () => NoInfer<R> = async () => Promise.reject("x");
const plain: () => R = async () => Promise.reject("x");
const explicit: () => NoInfer<R> = async () => Promise.reject<number>("x");
const unrelated: number = "x";

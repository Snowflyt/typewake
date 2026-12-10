interface Source<T> {
  service: { execute<U extends T>(data: U): [U, T] };
}

interface Target<T> {
  service: { execute<U extends T>(data: U): [U, T] };
}

declare const source: Source<string>;
export const target: Target<string> = source;

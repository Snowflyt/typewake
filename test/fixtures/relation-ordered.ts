interface Pair<A, B> {
  readonly a: A;
  readonly b: B;
}
export function check<T, U, E>(
  left: Pair<T, E>,
  right: Pair<U, E>,
  pick: { (p: Pair<T | null, E>): 1; (p: unknown): 2 },
) {
  pick(right);
  const result: 1 = pick(left);
  return result;
}

interface Box<A> {
  readonly a: A;
}
function f<T, U extends T, V>(u: Box<U>, v: Box<V>) {
  const ok: Box<T> = u;
  const bad: Box<V> = u;
}

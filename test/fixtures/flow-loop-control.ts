function f(p: number): string {
  let acc = "";
  let b: boolean | string = "q";
  let k1 = 0;
  while (k1 < 2) {
    k1 = k1 + 1;
    // No self-assignment.
    let k3 = 0;
    while (k3 < 1) {
      k3 = k3 + 1;
      const s: string = b;
      acc = acc.concat(typeof s, ",");
    }
    if (p > 0) {
      b = true;
    }
  }
  return acc;
}
console.log(f(3));

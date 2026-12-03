export {};
function a(value: string | number) {
  if (typeof value === "string") {
    value.toUpperCase();
  } else {
    value.toFixed();
  }
}
function b(value: string | boolean) {
  if (typeof value === "boolean") {
    value.valueOf();
  }
}

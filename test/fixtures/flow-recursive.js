/** @type {(value?: unknown, other?: unknown) => string | false} */
const compare = function why(value, other) {
  if (value === other) return '';
  /** @type {string | false} */
  let answer = '';
  answer = why(value, other);
  return answer;
};

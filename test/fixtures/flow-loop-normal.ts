let value: string | boolean = "start";
let i = 0;
while (i++ < 2) {
  value = true;
}
const resolved: string | true = value;
const repeated: string | true = value;

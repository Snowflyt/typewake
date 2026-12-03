type Bare = { id: string };
type Flagged = Bare & { flags: string[] };
declare const props: { bare: Bare } | { flagged: Flagged };

const picked: Bare | Flagged = "bare" in props ? props.bare : props.flagged;
if ("flags" in picked) {
  picked.flags[0];
}

declare const direct: Bare | Flagged;
if ("flags" in direct) {
  direct.flags[0];
}

type Distinct = { id: string; kind: "bare" };
declare const distinctProps: { bare: Distinct } | { flagged: Flagged };
const distinct: Distinct | Flagged =
  "bare" in distinctProps ? distinctProps.bare : distinctProps.flagged;
if ("flags" in distinct) {
  distinct.flags[0];
}

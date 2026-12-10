type RouteParams<T extends string> = T extends `${string}:${infer Name}/${infer Rest}`
  ? Name | RouteParams<Rest>
  : never;

type Params = RouteParams<"/org/:orgId/user/:userId">;

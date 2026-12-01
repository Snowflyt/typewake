declare function fetcher<Result>(options: unknown): Promise<Result>;

type Routes<Route> = Route extends "x" ? { IN: { value: number }; OUT: string } : never;

function request<Route extends string, T = Routes<Route>>(
  route: Route,
  body?: T extends Record<"IN", unknown> ? T["IN"] : never,
) {
  return fetcher<T extends Record<"OUT", unknown> ? T["OUT"] : T>({ route, body });
}

declare function useCallback<T>(callback: T, deps: unknown[]): T;

export const callback = useCallback((data: { value: number }) => {
  return request("x", data);
}, []);

export const explicit = useCallback((data: { value: number }) => {
  return request<"x">("x", data);
}, []);

declare function wantsNumber(arg: number): void;
wantsNumber("wrong");

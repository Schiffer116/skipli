import { data, redirect } from "react-router";

import { isRefreshFailure } from "./apiFetch";

// What an error a loader throws for an answer is about, as its data: the open
// board, the session that couldn't be refreshed, or anything else asked for.
export type FailedRequest = "board" | "session" | "other";

// For loaders: turn a failed API response into something the router handles
// (a login redirect, or a status the route's ErrorPage can describe) instead
// of letting `res.json()` choke on an error body.
export function throwIfNotOk(
  res: Response,
  about: Exclude<FailedRequest, "session"> = "other",
) {
  if (res.status === 401) {
    throw redirect("/login");
  }
  if (!res.ok) {
    throw data<FailedRequest>(isRefreshFailure(res) ? "session" : about, {
      status: res.status,
      statusText: res.statusText,
    });
  }
}

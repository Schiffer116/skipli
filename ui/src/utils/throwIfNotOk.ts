import { data, redirect } from "react-router";

import { isRefreshFailure, isSomeoneElsesSession } from "./apiFetch";

// What an error a loader throws for an answer is about, as its data: the open
// board, the session that couldn't be refreshed, or anything else asked for.
export type FailedRequest = "board" | "session" | "other";

// The sign-in page, saying that someone else has signed in.
export const SOMEONE_ELSE = "someone-else";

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
  if (isSomeoneElsesSession(res)) {
    throw redirect(`/login?${SOMEONE_ELSE}`);
  }
  if (!res.ok) {
    throw data<FailedRequest>(isRefreshFailure(res) ? "session" : about, {
      status: res.status,
      statusText: res.statusText,
    });
  }
}

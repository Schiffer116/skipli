import { sessionSignal } from "@/offline/session";

import { requestSessionCookies } from "./sessionCookies";

let refreshing: Promise<Response> | null = null;

// Signing out aborts it too, or its answer would sign the person back in.
function refresh(session: AbortSignal) {
  return requestSessionCookies(
    (signal) => fetch("/api/auth/refresh", { method: "POST", signal }),
    { signal: session, mode: "shared" },
  );
}

// Says that an answer is that of a failed refresh of the session, which signing
// in again gets around.
const REFRESH_FAILED = "X-Session-Refresh-Failed";
export const isRefreshFailure = (res: Response) =>
  res.headers.has(REFRESH_FAILED);

// A refusal of the refresh is never passed on as one of the request: a waiting
// change or a saved board would be dropped for it. Only a failure of the server
// keeps its status, and any other becomes a 502.
export function refreshFailure({ status, statusText }: Response) {
  const headers = { [REFRESH_FAILED]: "true" };
  return status >= 500 || status === 429
    ? new Response(null, { status, statusText, headers })
    : new Response(null, { status: 502, statusText: "Bad Gateway", headers });
}

// A request made as the signed-in person. Signing out aborts it. It answers 401
// only if the session is over: when refreshing the session fails otherwise, the
// person may still be signed in, so that failure is the answer.
export async function apiFetch(input: string, init?: RequestInit) {
  const request = { ...init, signal: sessionSignal() };
  const res = await fetch(input, request);
  if (res.status !== 401) return res;

  refreshing ??= refresh(request.signal).finally(() => (refreshing = null));
  const refreshed = await refreshing;
  if (refreshed.ok) return fetch(input, request);
  return refreshed.status === 401 ? res : refreshFailure(refreshed);
}

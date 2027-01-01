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

// Names the person a request is made for. Someone else may have signed in since,
// in another tab: the API then answers 412, and neither reads nor changes
// anything. It names them in its answer too, once it has checked.
const SESSION_OWNER = "X-Session-Owner";
export const isSomeoneElsesSession = (res: Response) => res.status === 412;
export const isSessionOf = (res: Response, userId: string) =>
  res.headers.get(SESSION_OWNER) === userId;

// The owner is the person this tab is for, or null where whoever is signed in
// is meant.
type OwnedRequest = RequestInit & {
  owner: string | null;
  // How long each try may wait for an answer to begin, in ms, before it fails.
  answerWithin?: number;
};

// How long to wait for an answer that is asked for again if it doesn't come. On
// an HTTP/2 connection that died without closing, every request waits. Chromium
// checks the connection only when one is made after 10 quiet seconds, and then
// replaces it 10 seconds later. So this is longer, and a later try gets through.
export const ANSWER_LIMIT = 15_000;

async function fetchWithin(
  input: string,
  request: RequestInit & { signal: AbortSignal },
  limit?: number,
) {
  if (limit === undefined) return fetch(input, request);
  const { signal } = request;
  const limited = new AbortController();
  const abort = () => limited.abort(signal.reason);
  if (signal.aborted) abort();
  // Still listening once the answer has begun: signing out ends it, too.
  signal.addEventListener("abort", abort, { once: true });
  const timer = setTimeout(
    () => limited.abort(new DOMException("No answer", "TimeoutError")),
    limit,
  );
  try {
    return await fetch(input, { ...request, signal: limited.signal });
  } catch (error) {
    signal.removeEventListener("abort", abort);
    throw error;
  } finally {
    clearTimeout(timer);
  }
}

// A request made as the signed-in person. Signing out aborts it. It answers 401
// only if the session is over: when refreshing the session fails otherwise, the
// person may still be signed in, so that failure is the answer.
export async function apiFetch(
  input: string,
  { owner, answerWithin, ...init }: OwnedRequest,
) {
  const headers = new Headers(init.headers);
  if (owner !== null) headers.set(SESSION_OWNER, owner);
  const request = { ...init, headers, signal: sessionSignal() };
  const res = await fetchWithin(input, request, answerWithin);
  if (res.status !== 401) return res;

  refreshing ??= refresh(request.signal).finally(() => (refreshing = null));
  const refreshed = await refreshing;
  if (refreshed.ok) return fetchWithin(input, request, answerWithin);
  return refreshed.status === 401 ? res : refreshFailure(refreshed);
}

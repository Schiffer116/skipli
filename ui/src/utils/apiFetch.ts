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

// A request made as the signed-in person. Signing out aborts it. It answers 401
// only if the session is over: when refreshing it fails for another reason, the
// person may still be signed in, so that failure is the answer.
export async function apiFetch(input: string, init?: RequestInit) {
  const request = { ...init, signal: sessionSignal() };
  const res = await fetch(input, request);
  if (res.status !== 401) return res;

  refreshing ??= refresh(request.signal).finally(() => (refreshing = null));
  const { ok, status, statusText } = await refreshing;
  if (ok) return fetch(input, request);
  return status === 401 ? res : new Response(null, { status, statusText });
}

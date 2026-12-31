import { sessionSignal } from "@/offline/session";

import { requestSessionCookies } from "./sessionCookies";

let refreshing: Promise<boolean> | null = null;

// Signing out aborts it too, or its answer would sign the person back in.
async function refresh(session: AbortSignal) {
  const res = await requestSessionCookies(
    (signal) => fetch("/api/auth/refresh", { method: "POST", signal }),
    { signal: session, mode: "shared" },
  );
  return res.ok;
}

// A request made as the signed-in person. Signing out aborts it.
export async function apiFetch(input: string, init?: RequestInit) {
  const request = { ...init, signal: sessionSignal() };
  const res = await fetch(input, request);
  if (res.status !== 401) return res;

  refreshing ??= refresh(request.signal).finally(() => (refreshing = null));
  return (await refreshing) ? fetch(input, request) : res;
}

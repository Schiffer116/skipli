import { sessionSignal } from "@/offline/session";

let refreshing: Promise<boolean> | null = null;

async function refresh() {
  const res = await fetch("/api/auth/refresh", { method: "POST" });
  return res.ok;
}

// A request made as the signed-in person. Signing out aborts it.
export async function apiFetch(input: string, init?: RequestInit) {
  const request = { ...init, signal: sessionSignal() };
  const res = await fetch(input, request);
  if (res.status !== 401) return res;

  refreshing ??= refresh().finally(() => (refreshing = null));
  return (await refreshing) ? fetch(input, request) : res;
}

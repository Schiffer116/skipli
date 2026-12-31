const LOCK = "skipli:sessionCookies";
const TIME_LIMIT = 10_000;

// Sends a request whose answer sets or clears the session cookies. The
// browser applies those as the answer arrives, whatever the app does with it,
// so the answers have to arrive in the order the requests were made: across
// all tabs, one request waits for the one before it to be answered. Refreshes
// may share, as they all renew the same session. Giving up on a request, when
// signal aborts or it takes too long, also keeps its cookies out.
export function requestSessionCookies<T>(
  send: (signal: AbortSignal) => Promise<T>,
  { signal, mode }: { signal?: AbortSignal; mode?: LockMode } = {},
): Promise<T> {
  return navigator.locks.request(LOCK, { signal, mode }, async () => {
    const request = new AbortController();
    const abort = () => request.abort();
    const timer = setTimeout(abort, TIME_LIMIT);
    signal?.addEventListener("abort", abort);
    try {
      return await send(request.signal);
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener("abort", abort);
    }
  });
}

const LOCK = "skipli:sessionCookies";
const TIME_LIMIT = 10_000;

// Sends a request whose answer sets or clears the session cookies. The
// browser applies those as the answer arrives, whatever the app does with it,
// so the answers have to arrive in the order the requests were made: across
// all tabs, one request waits for the one before it to be answered. Refreshes
// may share, as they all renew the same session.
//
// Waiting its turn is limited, as the tab before may be frozen, and so is
// waiting for the answer. Giving up on a request, then or when signal aborts,
// also keeps its cookies out.
export async function requestSessionCookies<T>(
  send: (signal: AbortSignal) => Promise<T>,
  { signal, mode }: { signal?: AbortSignal; mode?: LockMode } = {},
): Promise<T> {
  signal?.throwIfAborted();
  const request = new AbortController();
  const abort = () => request.abort(signal?.reason);
  signal?.addEventListener("abort", abort);

  const limit = () =>
    setTimeout(
      () => request.abort(new DOMException("No answer", "TimeoutError")),
      TIME_LIMIT,
    );
  let timer = limit();
  const sendInTurn = () => {
    clearTimeout(timer);
    timer = limit();
    return send(request.signal);
  };

  try {
    // Only secure contexts have locks, so not the dev server opened over
    // plain http from another machine.
    if (!("locks" in navigator)) return await sendInTurn();
    return await navigator.locks.request(
      LOCK,
      { signal: request.signal, mode },
      sendInTurn,
    );
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener("abort", abort);
  }
}

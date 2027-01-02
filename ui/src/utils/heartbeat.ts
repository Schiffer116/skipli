// API Gateway closes a connection that's been quiet for 10 minutes.
const KEEPALIVE = 5 * 60_000;
// How long the server may take to answer a ping.
const ANSWER_TIME = 3_000;
// A timer this late ran while the device slept, and says nothing.
const LATE = 2_000;
// A connection that brought something this recently works.
const RECENT = 10_000;

// Keeps an open socket from being closed as idle, and finds out when it died
// without closing, as while a laptop sleeps: once the server has answered a ping
// on it, one without an answer calls onSilent. A server that answers none, as
// older ones, is never taken for silent. One that is known to answer isn't asked
// at once.
export function createHeartbeat(
  ws: { send: (data: string) => void },
  onSilent: () => void,
  { answers }: { answers: boolean },
) {
  let activeAt = Date.now();
  let timer: ReturnType<typeof setTimeout> | undefined;

  const ping = (repeated = false) => {
    ws.send(JSON.stringify({ action: "ping" }));
    // By the clock, as performance.now() may stand still during sleep.
    const sentAt = Date.now();
    activeAt = sentAt;
    if (!answers || timer !== undefined) return;
    timer = setTimeout(() => {
      timer = undefined;
      const late = Date.now() - sentAt > ANSWER_TIME + LATE;
      if (late && !repeated) ping(true);
      else onSilent();
    }, ANSWER_TIME);
  };
  if (!answers) ping();
  const keepalive = setInterval(() => ping(), KEEPALIVE);

  return {
    // Something came: the connection works.
    heard(type: string) {
      if (type === "pong") answers = true;
      activeAt = Date.now();
      clearTimeout(timer);
      timer = undefined;
    },

    // The person or the connection is back: does it still work?
    check() {
      if (answers && Date.now() - activeAt >= RECENT) ping();
    },

    stop() {
      clearInterval(keepalive);
      clearTimeout(timer);
    },
  };
}

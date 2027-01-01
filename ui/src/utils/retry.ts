// The longest wait before something that failed is tried again: the first
// time, and doubled for each further one in a row, up to the last. Up to half
// of it is taken off at random, so that the people a busy server lost or
// refused together don't all come back together.
const FIRST_RETRY = 2_000;
export const LAST_RETRY = 30_000;
// The shortest time between two tries made because the person returned.
const RETURN_GAP = 2_000;
// One return to the tab is told by two events, this close together at most.
const SAME_RETURN = 500;

// Calls back when the connection is back, or the person is back at this tab,
// until the returned function is called.
export function onReturn(handler: (of: "connection" | "person") => void) {
  const whenOnline = () => handler("connection");
  const whenFocused = () => handler("person");
  const whenVisible = () => {
    if (document.visibilityState === "visible") handler("person");
  };
  window.addEventListener("online", whenOnline);
  // Another window beside this one doesn't hide it.
  window.addEventListener("focus", whenFocused);
  document.addEventListener("visibilitychange", whenVisible);
  return () => {
    window.removeEventListener("online", whenOnline);
    window.removeEventListener("focus", whenFocused);
    document.removeEventListener("visibilitychange", whenVisible);
  };
}

// Decides when attempt is made again. Whoever makes it says when each one
// begins and how it ended.
export function createRetry(attempt: () => void) {
  let state: "settled" | "trying" | "waiting" = "settled";
  let retries = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let stopListening: (() => void) | undefined;
  // Whether the person returned since the last try began, and when the last
  // one made for that did (performance.now()).
  let returned = false;
  let returnTriedAt = -Infinity;

  // They shouldn't have to wait. A return during a try counts once that try
  // has failed. One made for the other event of the same return counts for both,
  // but not for the connection: it may have failed for want of that.
  const comeBack = (of: "connection" | "person") => {
    const justTried = performance.now() - returnTriedAt < SAME_RETURN;
    if (of === "person" && justTried) return;
    returned = true;
    if (state === "waiting") now();
  };

  const wait = () => {
    clearTimeout(timer);
    state = "waiting";
    stopListening ??= onReturn(comeBack);
  };

  // As soon as the gap between returns allows.
  function now() {
    wait();
    const left = returnTriedAt + RETURN_GAP - performance.now();
    if (left > 0) {
      timer = setTimeout(now, left);
      return;
    }
    returnTriedAt = performance.now();
    attempt();
  }

  return {
    began() {
      clearTimeout(timer);
      state = "trying";
      returned = false;
      stopListening ??= onReturn(comeBack);
    },

    // It failed: try again after a while, longer each time in a row.
    later() {
      wait();
      if (returned) return now();
      // Offline there's nothing to reach until the browser says the connection
      // is back.
      if (!navigator.onLine) return;
      const longest = Math.min(FIRST_RETRY * 2 ** retries++, LAST_RETRY);
      timer = setTimeout(attempt, longest * (1 - Math.random() / 2));
    },

    // It failed, and can only succeed after the person was elsewhere.
    onceBack() {
      wait();
      if (returned) now();
    },

    // It succeeded, or never will.
    settled() {
      clearTimeout(timer);
      state = "settled";
      returned = false;
      stopListening?.();
      stopListening = undefined;
    },

    // The next failure is the first in a row.
    afresh: () => void (retries = 0),
  };
}

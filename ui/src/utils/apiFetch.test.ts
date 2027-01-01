import { beforeEach, expect, it, vi } from "vitest";

vi.stubGlobal("navigator", {});
const session = new AbortController();
vi.mock("@/offline/session", () => ({
  sessionSignal: () => session.signal,
}));

const { apiFetch, isRefreshFailure, isSomeoneElsesSession } =
  await import("./apiFetch");

let refreshed = 204;
let signedIn = false;
// Whose session the cookies are.
let person = "alice";
const request = vi.fn(async (url: string, init?: RequestInit) => {
  const owner = new Headers(init?.headers).get("X-Session-Owner");
  if (signedIn && owner && owner !== person) {
    return new Response(null, { status: 412 });
  }
  if (url !== "/api/auth/refresh") {
    return new Response(null, { status: signedIn ? 200 : 401 });
  }
  signedIn = refreshed === 204;
  return new Response(null, { status: refreshed });
});
vi.stubGlobal("fetch", request);

beforeEach(() => {
  signedIn = false;
  person = "alice";
  request.mockClear();
});

it("refreshes a session that ran out, then asks again", async () => {
  refreshed = 204;
  expect((await apiFetch("/api/boards", { owner: "alice" })).status).toBe(200);
  expect(request).toHaveBeenCalledTimes(3);
});

it("answers 401 when the session is over", async () => {
  refreshed = 401;
  const res = await apiFetch("/api/boards", { owner: "alice" });
  expect(res.status).toBe(401);
  expect(isRefreshFailure(res)).toBe(false);
});

it.each([
  [400, 502],
  [403, 502],
  [404, 502],
  [408, 502],
  [409, 502],
  [429, 429],
  [500, 500],
  [503, 503],
])("when refreshing answers %i, answers %i", async (status, answered) => {
  refreshed = status;
  const res = await apiFetch("/api/boards", { owner: "alice" });
  expect(res.status).toBe(answered);
  expect(isRefreshFailure(res)).toBe(true);
});

it("gives a failed refresh to every request that waited for it", async () => {
  refreshed = 500;
  const answers = await Promise.all([
    apiFetch("/a", { owner: "alice" }),
    apiFetch("/b", { owner: "alice" }),
  ]);
  expect(answers.map(({ status }) => status)).toEqual([500, 500]);
});

it("names whom the request is for, beside its own headers", async () => {
  signedIn = true;
  await apiFetch("/a", { owner: "alice", headers: { "X-Change-Id": "c1" } });
  const headers = new Headers(request.mock.lastCall?.[1]?.headers);
  expect(Object.fromEntries(headers)).toEqual({
    "x-change-id": "c1",
    "x-session-owner": "alice",
  });

  await apiFetch("/a", { owner: null });
  expect([...new Headers(request.mock.lastCall?.[1]?.headers)]).toEqual([]);
});

it("is refused when refreshing brings back someone else's session", async () => {
  refreshed = 204;
  person = "bob";
  const res = await apiFetch("/api/boards", { owner: "alice" });
  expect(isSomeoneElsesSession(res)).toBe(true);
});

// Leaving the owner out doesn't compile; this keeps null for the requests that
// mean whoever is signed in, and every other request going through apiFetch.
it("is told whom every request is for, but for two", () => {
  const sources = import.meta.glob<string>(
    ["/src/**/*.{ts,tsx}", "!/src/**/*.test.*"],
    { query: "?raw", import: "default", eager: true },
  );
  const withText = (text: RegExp) =>
    Object.keys(sources)
      .filter((file) => text.test(sources[file]))
      .sort();
  expect(withText(/owner: null[,\s}]/)).toEqual([
    "/src/pages/AcceptInvite.tsx",
    "/src/pages/Boards/loaders.ts",
  ]);
  expect(sources["/src/pages/Boards/loaders.ts"]).toMatch(
    /^(?![^]*owner: null[^]*owner: null)[^]*"\/api\/me", { owner: null }/,
  );
  expect(withText(/\bfetch\(\s*["`]\/api\/(?!auth\/)/)).toEqual([]);
});

it("waits for an answer to begin only as long as told, and then lets it finish", async () => {
  vi.useFakeTimers();
  try {
    const signals: AbortSignal[] = [];
    const unanswered = async (_: string, init?: RequestInit) => {
      const signal = init!.signal!;
      signals.push(signal);
      return new Promise<Response>((_, reject) =>
        signal.addEventListener("abort", () => reject(signal.reason)),
      );
    };
    const limited = { owner: "alice", answerWithin: 15_000 };

    request.mockImplementationOnce(unanswered);
    const failed = vi.fn();
    apiFetch("/api/boards", limited).catch(failed);
    await vi.advanceTimersByTimeAsync(14_900);
    expect(failed).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(100);
    expect(failed).toHaveBeenCalledOnce();

    request.mockImplementationOnce(async (_, init) => {
      signals.push(init!.signal!);
      return new Response(null);
    });
    await apiFetch("/api/boards", limited);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(signals[1].aborted).toBe(false);

    // Signing out ends one that is waited for, and one that has begun.
    request.mockImplementationOnce(unanswered);
    const ended = apiFetch("/api/boards", limited);
    session.abort();
    await expect(ended).rejects.toBe(session.signal.reason);
    expect(signals[1].aborted).toBe(true);
  } finally {
    vi.useRealTimers();
  }
});

import { beforeEach, expect, it, vi } from "vitest";

vi.stubGlobal("navigator", {});
vi.mock("@/offline/session", () => ({
  sessionSignal: () => new AbortController().signal,
}));

const { apiFetch, isRefreshFailure } = await import("./apiFetch");

let refreshed = 204;
let signedIn = false;
const request = vi.fn(async (url: string) => {
  if (url !== "/api/auth/refresh") {
    return new Response(null, { status: signedIn ? 200 : 401 });
  }
  signedIn = refreshed === 204;
  return new Response(null, { status: refreshed });
});
vi.stubGlobal("fetch", request);

beforeEach(() => {
  signedIn = false;
  request.mockClear();
});

it("refreshes a session that ran out, then asks again", async () => {
  refreshed = 204;
  expect((await apiFetch("/api/boards")).status).toBe(200);
  expect(request).toHaveBeenCalledTimes(3);
});

it("answers 401 when the session is over", async () => {
  refreshed = 401;
  const res = await apiFetch("/api/boards");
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
  const res = await apiFetch("/api/boards");
  expect(res.status).toBe(answered);
  expect(isRefreshFailure(res)).toBe(true);
});

it("gives a failed refresh to every request that waited for it", async () => {
  refreshed = 500;
  const answers = await Promise.all([apiFetch("/a"), apiFetch("/b")]);
  expect(answers.map(({ status }) => status)).toEqual([500, 500]);
});

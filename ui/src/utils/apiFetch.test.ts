import { beforeEach, expect, it, vi } from "vitest";

vi.stubGlobal("navigator", {});
vi.mock("@/offline/session", () => ({
  sessionSignal: () => new AbortController().signal,
}));

const { apiFetch } = await import("./apiFetch");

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
  expect((await apiFetch("/api/boards")).status).toBe(401);
});

it("answers with the error, not 401, when refreshing fails otherwise", async () => {
  refreshed = 500;
  const answers = await Promise.all([apiFetch("/a"), apiFetch("/b")]);
  expect(answers.map(({ status }) => status)).toEqual([500, 500]);
});

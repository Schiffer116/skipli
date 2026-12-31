import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { requestSessionCookies } from "./sessionCookies";
import { isUnreachable } from "./unreachable";

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const failure = (request: Promise<unknown>) =>
  request.then(
    () => null,
    (error: unknown) => error,
  );

// Never answered; rejects when it's given up, as fetch does.
const unanswered = vi.fn(
  (signal: AbortSignal) =>
    new Promise((_, reject) =>
      signal.addEventListener("abort", () => reject(signal.reason)),
    ),
);
const sent = () => vi.waitFor(() => expect(unanswered).toHaveBeenCalled());
beforeEach(() => {
  unanswered.mockClear();
});

it("gives up on a request that isn't answered, so the next can go", async () => {
  const first = failure(requestSessionCookies(unanswered));
  await sent();
  await vi.advanceTimersByTimeAsync(5_000);
  const next = requestSessionCookies(async () => "answered");

  await vi.advanceTimersByTimeAsync(5_000);

  expect(isUnreachable(await first)).toBe(true);
  expect(await next).toBe("answered");
});

it("gives up waiting for a tab that never finishes", async () => {
  let finish = () => {};
  const frozen = requestSessionCookies(
    () => new Promise<void>((resolve) => (finish = resolve)),
  );
  const send = vi.fn(async () => {});
  const waiting = failure(requestSessionCookies(send));

  await vi.advanceTimersByTimeAsync(10_000);

  expect(isUnreachable(await waiting)).toBe(true);
  expect(send).not.toHaveBeenCalled();
  finish();
  await frozen;
});

it("tells a sign-out from giving up", async () => {
  const session = new AbortController();
  const request = failure(
    requestSessionCookies(unanswered, { signal: session.signal }),
  );
  await sent();

  session.abort();

  const error = await request;
  expect(error).toMatchObject({ name: "AbortError" });
  expect(isUnreachable(error)).toBe(false);
});

it("sends without taking turns where there are no locks", async () => {
  vi.stubGlobal("navigator", {});
  expect(await requestSessionCookies(async () => "answered")).toBe("answered");
});

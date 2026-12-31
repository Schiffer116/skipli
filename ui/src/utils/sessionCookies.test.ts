import { afterEach, expect, it, vi } from "vitest";

import { requestSessionCookies } from "./sessionCookies";

afterEach(() => {
  vi.useRealTimers();
});

it("gives up on a request that isn't answered, so the next can go", async () => {
  vi.useFakeTimers();
  const sent = vi.fn();
  const unanswered = requestSessionCookies((signal) => {
    sent();
    return new Promise((_, reject) =>
      signal.addEventListener("abort", () => reject(signal.reason)),
    );
  });
  const failed = expect(unanswered).rejects.toThrow("aborted");
  const next = requestSessionCookies(async () => "answered");
  await vi.waitFor(() => expect(sent).toHaveBeenCalled());

  await vi.advanceTimersByTimeAsync(10_000);

  await failed;
  expect(await next).toBe("answered");
});

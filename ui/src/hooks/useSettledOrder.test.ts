// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useSettledOrder } from "./useSettledOrder";

beforeEach(() => void vi.useFakeTimers());
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const open = () =>
  renderHook(({ ids, held }) => useSettledOrder(ids, held), {
    initialProps: { ids: ["a", "b", "c"], held: false },
  });
const pass = (ms: number) => act(() => vi.advanceTimersByTime(ms));

describe("useSettledOrder", () => {
  it("keeps the order through a drag and catches up once the glide is over", () => {
    const { result, rerender } = open();
    rerender({ ids: ["b", "a", "c"], held: true });
    pass(5000);
    expect(result.current).toEqual(["a", "b", "c"]);

    rerender({ ids: ["b", "a", "c"], held: false });
    pass(250);
    expect(result.current).toEqual(["a", "b", "c"]);
    pass(50);
    expect(result.current).toEqual(["b", "a", "c"]);
  });

  it("adds new items last and drops removed ones at once", () => {
    const { result, rerender } = open();
    rerender({ ids: ["new", "c", "a"], held: false });
    expect(result.current).toEqual(["a", "c", "new"]);
  });
});

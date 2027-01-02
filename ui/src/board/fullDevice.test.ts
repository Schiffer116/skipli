// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

// A device whose storage is full, so that it holds no copy of the board.
vi.mock("@/offline/copy", () => ({
  loadPending: async () => [],
  loadBoard: async () => undefined,
  forgetBoard: async () => {},
  updateBoard: async () => {},
  saveBoard: async () => {
    throw new DOMException("full", "QuotaExceededError");
  },
}));
vi.mock("@/offline/pending", () => ({
  onDropped: () => () => {},
  pending: () => ({ settled: async () => {} }),
}));
vi.mock("@/pages/Boards/favorites", () => ({ useMe: () => ({ id: "u1" }) }));
vi.mock("@/utils/socket", () => ({
  socket: {
    join: () => () => {},
    onChange: () => () => {},
    onOpen: () => () => {},
    onUpdated: () => () => {},
    takeEarly: () => null,
    openedAt: () => 100,
  },
}));
let status = 200;
const requested = vi.fn();
vi.mock("@/utils/apiFetch", async (original) => ({
  ...(await original<object>()),
  apiFetch: async () => {
    requested();
    const card = { id: "c1", name: "Fresh", description: "", tasks: [] };
    return new Response(
      status === 200 ? JSON.stringify({ id: "b1", cards: [card] }) : null,
      { status },
    );
  },
}));

const { default: useOpenBoard } = await import("./useOpenBoard");

const openBoard = async () => {
  vi.useFakeTimers();
  requested.mockClear();
  const onFresh = vi.fn();
  const { result } = renderHook(() =>
    useOpenBoard("b1", { cards: [], held: false, onFresh }),
  );
  await act(() => vi.advanceTimersByTimeAsync(10 * 60_000));
  return { names: result.current.cards.map(({ name }) => name), onFresh };
};

afterEach(() => vi.useRealTimers());

it("shows a board it can't keep a copy of, and loads it only once", async () => {
  status = 200;
  const { names, onFresh } = await openBoard();
  expect(names).toEqual(["Fresh"]);
  expect(onFresh).toHaveBeenCalledOnce();
  expect(requested).toHaveBeenCalledOnce();
});

it("doesn't take a refused board for a deleted one for want of a copy", async () => {
  status = 503;
  const { onFresh } = await openBoard();
  expect(onFresh).not.toHaveBeenCalled();
});

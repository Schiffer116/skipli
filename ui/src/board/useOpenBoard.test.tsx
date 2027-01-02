// @vitest-environment jsdom
import { renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";

import { ANSWER_LIMIT, apiFetch } from "@/utils/apiFetch";

import useOpenBoard from "./useOpenBoard";

vi.mock("@/pages/Boards/favorites", () => ({ useMe: () => ({ id: "u1" }) }));
vi.mock("@/utils/socket", () => ({
  socket: {
    join: () => () => {},
    onChange: () => () => {},
    onOpen: () => () => {},
    onUpdated: () => () => {},
    takeEarly: () => null,
    openedAt: () => 1,
  },
}));
vi.mock("@/offline/pending", () => ({
  onDropped: () => () => {},
  pending: () => ({ settled: async () => {} }),
}));
vi.mock("@/utils/apiFetch", async (original) => ({
  ...(await original()),
  apiFetch: vi.fn(() => new Promise<Response>(() => {})),
}));

// Without a limit, a board that reconnected lacks what it missed for as long as
// the browser's dead HTTP connection holds up the request.
it("waits for the board to load again only as long as the limit", async () => {
  const { unmount } = renderHook(() =>
    useOpenBoard("b1", { cards: [], held: false, onFresh: () => {} }),
  );
  await vi.waitFor(() =>
    expect(apiFetch).toHaveBeenCalledWith("/api/boards/b1", {
      owner: "u1",
      answerWithin: ANSWER_LIMIT,
    }),
  );
  unmount();
});

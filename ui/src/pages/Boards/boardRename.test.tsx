// @vitest-environment jsdom
// A teammate renames the board that a person has open.
import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import useOpenBoard from "@/board/useOpenBoard";
import type { Change } from "@/offline/changes";
import { saveBoard, updateBoard } from "@/offline/copy";
import type { BoardDetail } from "@/utils/socket";

import Boards from "./Boards";
import BoardView from "./BoardView";
import type { BoardViewData, Favorite } from "./loaders";

const updated = vi.hoisted(
  () => new Set<(boardId: string, changed: BoardDetail) => void>(),
);
vi.mock("@/utils/socket", () => ({
  socket: {
    join: () => () => {},
    onChange: () => () => {},
    onOpen: () => () => {},
    onUpdated: (handler: () => void) => {
      updated.add(handler);
      return () => void updated.delete(handler);
    },
    takeEarly: () => [],
    openedAt: () => 1,
  },
}));

// This person's changes that wait to be sent.
const waiting = vi.hoisted(() => [] as { change: Change }[]);
vi.mock("@/offline/copy", async (original) => ({
  ...(await original()),
  loadPending: async () => waiting,
  saveBoard: vi.fn(async () => {}),
  updateBoard: vi.fn(async () => {}),
}));
vi.mock("@/offline/pending", () => ({
  make: vi.fn(),
  onDropped: () => () => {},
  pending: () => ({ settled: async () => {} }),
}));

// Each load of the board, answered when the test says so.
const loads = vi.hoisted(() => [] as ((name: string) => void)[]);
vi.mock("@/utils/apiFetch", async (original) => ({
  ...(await original()),
  apiFetch: () =>
    new Promise<Response>((resolve) =>
      loads.push((name) => {
        // A real one takes the event loop an unknown time to read.
        const json = async () => ({ ...board, name });
        resolve({ ok: true, status: 200, json } as Response);
      }),
    ),
}));

vi.mock("./OfflineBanner", () => ({ default: () => null }));
vi.mock("./Header", () => ({
  default: ({ favorites }: { favorites: Favorite[] }) => (
    <nav>{favorites.map(({ name }) => name).join()}</nav>
  ),
}));
vi.mock("./Board/Board", () => ({
  default: function Board({
    board,
    onFresh,
  }: {
    board: BoardViewData;
    onFresh: () => void;
  }) {
    const { cards, fetchedAt } = board;
    useOpenBoard("b1", { cards, held: false, onFresh, fetchedAt });
    return (
      <>
        <h1>{board.name}</h1>
        <p>{board.description}</p>
        <input aria-label="Card name" />
      </>
    );
  },
}));

const me = { id: "u1", email: "me@example.com", name: "Me" };
const board = {
  id: "b1",
  name: "Plans",
  description: "Q3",
  owner: "u2",
  members: [me],
  cards: [],
};

// Only ends a test that hangs.
const TIME_LIMIT = 30_000;

beforeEach(async () => {
  waiting.length = 0;
  loads.length = 0;
  vi.mocked(saveBoard).mockClear();
  vi.mocked(updateBoard).mockClear();
  const router = createMemoryRouter(
    [
      {
        path: "/boards",
        Component: Boards,
        loader: () => ({
          me,
          favorites: [
            { id: "b1", name: "Plans", owner: "u2" },
            { id: "b2", name: "Other", owner: "u2" },
          ],
        }),
        children: [
          {
            path: ":boardId",
            Component: BoardView,
            loader: () => ({ ...board, fetchedAt: 2 }),
          },
        ],
      },
    ],
    { initialEntries: ["/boards/b1"] },
  );
  render(<RouterProvider router={router} />);
  // The heading shows a moment before the page listens, longer on a busy machine:
  // the header and the cards each do.
  await vi.waitFor(() => expect(updated.size).toBe(2), TIME_LIMIT);
}, TIME_LIMIT);
afterEach(cleanup);

// Does it, and lets everything that follows from it finish: only promises do.
const finish = (action: () => void) =>
  act(async () => {
    action();
    await new Promise((resolve) => setTimeout(resolve));
  });
const tell = (changed: BoardDetail, boardId = "b1") =>
  finish(() => updated.forEach((handler) => handler(boardId, changed)));
const answer = (load: number, name: string) => finish(() => loads[load](name));
const heading = () => screen.getByRole("heading").textContent;
const bar = () => screen.getByRole("navigation").textContent;

it("shows at once, and keeps what is being typed", async () => {
  const field = screen.getByLabelText<HTMLInputElement>("Card name");
  await userEvent.type(field, "Half a na");

  await tell({ name: "Plans 2027" });
  expect(heading()).toBe("Plans 2027");
  expect(screen.getByText("Q3")).toBeTruthy();
  expect(bar()).toBe("Plans 2027,Other");
  expect(updateBoard).toHaveBeenLastCalledWith("u1", "b1", {
    name: "Plans 2027",
  });

  await answer(0, "Plans 2027");
  expect(loads).toHaveLength(1);
  expect(screen.getByLabelText("Card name")).toBe(field);
  expect(field.value).toBe("Half a na");
});

it("isn't undone by a load that began before it", async () => {
  await tell({ description: "Q4" });
  await tell({ name: "New" });
  expect(loads).toHaveLength(2);
  await answer(1, "New");
  await answer(0, "Plans");
  expect(heading()).toBe("New");
  expect(vi.mocked(saveBoard).mock.calls.map(([, { name }]) => name)).toEqual([
    "New",
  ]);
});

it("ends with the server's name when two arrive in the wrong order", async () => {
  await tell({ name: "Second" });
  await tell({ name: "First" });
  await answer(1, "Second");
  expect(heading()).toBe("Second");
  expect(bar()).toBe("Second,Other");
  expect(updateBoard).toHaveBeenLastCalledWith(
    "u1",
    "b1",
    expect.objectContaining({ name: "Second" }),
  );
});

it("doesn't replace this person's own rename that still waits", async () => {
  waiting.push({
    change: { type: "updateBoard", boardId: "b1", name: "Mine" },
  });
  await tell({ name: "Theirs", description: "Theirs too" });
  expect(heading()).toBe("Mine");
  expect(screen.getByText("Theirs too")).toBeTruthy();
  await answer(0, "Theirs");
  expect(heading()).toBe("Mine");
  expect(bar()).toBe("Mine,Other");
  expect(saveBoard).toHaveBeenLastCalledWith(
    "u1",
    expect.objectContaining({ name: "Mine" }),
  );
});

it("is ignored for a board that isn't open", async () => {
  await tell({ name: "Elsewhere" }, "b3");
  expect(heading()).toBe("Plans");
  expect(loads).toHaveLength(0);
});

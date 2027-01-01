// @vitest-environment jsdom
// What a person has open or is typing on a board when a teammate renames it.
import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { updateBoard } from "@/offline/copy";
import type { BoardDetail } from "@/utils/socket";

import Boards from "./Boards";
import BoardView from "./BoardView";
import type { BoardViewData, Favorite } from "./loaders";

const updated = vi.hoisted(
  () => new Set<(boardId: string, changed: BoardDetail) => void>(),
);
vi.mock("@/utils/socket", () => ({
  socket: {
    onUpdated: (handler: () => void) => {
      updated.add(handler);
      return () => void updated.delete(handler);
    },
  },
}));
vi.mock("@/offline/copy", () => ({ updateBoard: vi.fn() }));
vi.mock("@/offline/pending", () => ({ make: vi.fn() }));
vi.mock("@/offline/guest", () => ({ GUEST: { id: "guest" } }));
vi.mock("./OfflineBanner", () => ({ default: () => null }));
vi.mock("./Header", () => ({
  default: ({ favorites }: { favorites: Favorite[] }) => (
    <nav>{favorites.map(({ name }) => name).join()}</nav>
  ),
}));
vi.mock("./Board/Board", () => ({
  default: ({ board }: { board: BoardViewData }) => (
    <>
      <h1>{board.name}</h1>
      <p>{board.description}</p>
      <input aria-label="Card name" />
    </>
  ),
}));

afterEach(cleanup);

const me = { id: "u1", email: "me@example.com", name: "Me" };

async function openBoard() {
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
            loader: () => ({
              id: "b1",
              name: "Plans",
              description: "Q3",
              owner: "u2",
              members: [me],
              cards: [],
            }),
          },
        ],
      },
    ],
    { initialEntries: ["/boards/b1"] },
  );
  render(<RouterProvider router={router} />);
  await screen.findByRole("heading", { name: "Plans" });
}

const tell = (boardId: string, changed: BoardDetail) =>
  act(async () => updated.forEach((handler) => handler(boardId, changed)));

it("shows a teammate's rename and keeps what is being typed", async () => {
  await openBoard();
  const field = screen.getByLabelText<HTMLInputElement>("Card name");
  await userEvent.type(field, "Half a na");

  await tell("b1", { name: "Plans 2027" });
  await tell("b1", { description: "Q4" });
  expect(screen.getByRole("heading").textContent).toBe("Plans 2027");
  expect(screen.getByText("Q4")).toBeTruthy();
  expect(screen.getByRole("navigation").textContent).toBe("Plans 2027,Other");
  expect(screen.getByLabelText("Card name")).toBe(field);
  expect(field.value).toBe("Half a na");
  expect(vi.mocked(updateBoard).mock.calls).toEqual([
    ["u1", "b1", { name: "Plans 2027" }],
    ["u1", "b1", { description: "Q4" }],
  ]);
});

it("ignores a board that is no longer open", async () => {
  await openBoard();
  await tell("b3", { name: "Elsewhere" });
  expect(screen.getByRole("heading").textContent).toBe("Plans");
});

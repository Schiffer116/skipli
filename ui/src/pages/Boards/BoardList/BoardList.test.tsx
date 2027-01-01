// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, Outlet, RouterProvider } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import type { BoardListData } from "../loaders";
import BoardList from "./BoardList";

vi.mock("@/offline/pending", () => ({ make: vi.fn() }));
vi.mock("./SortableBoards", () => ({
  default: ({ boards }: { boards: { id: string; name: string }[] }) =>
    boards.map(({ id, name }) => <p key={id}>{name}</p>),
}));

afterEach(cleanup);

it("says when loading failed, and loads again only when asked", async () => {
  const list = (name: string) =>
    ({
      boards: [{ id: "b1", name }],
      teamBoards: [],
    }) as unknown as BoardListData;
  const loader = vi
    .fn<() => BoardListData>()
    .mockReturnValueOnce({ ...list("Last seen"), failed: true })
    .mockReturnValue(list("Loaded"));
  const router = createMemoryRouter([
    {
      element: <Outlet context={{ me: { id: "u1" }, favorites: [] }} />,
      children: [{ path: "/", loader, Component: BoardList }],
    },
  ]);
  render(<RouterProvider router={router} />);

  expect(await screen.findByText("Last seen")).toBeTruthy();
  expect(screen.getByRole("alert").textContent).toContain("couldn't be loaded");
  expect(loader).toHaveBeenCalledTimes(1);

  await userEvent.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByText("Loaded")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(loader).toHaveBeenCalledTimes(2);
});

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

// Opens the list, which fails to load the first time.
function open(failed: BoardListData["failed"]) {
  const list = (name: string) =>
    ({
      boards: [{ id: "b1", name }],
      teamBoards: [],
    }) as unknown as BoardListData;
  const loader = vi
    .fn<() => BoardListData>()
    .mockReturnValueOnce({ ...list("Last seen"), failed })
    .mockReturnValue(list("Loaded"));
  const router = createMemoryRouter([
    {
      element: <Outlet context={{ me: { id: "u1" }, favorites: [] }} />,
      children: [{ path: "/", loader, Component: BoardList }],
    },
  ]);
  render(<RouterProvider router={router} />);
  return loader;
}

it("says when loading failed, and loads again only when asked", async () => {
  const loader = open("other");
  expect(await screen.findByText("Last seen")).toBeTruthy();
  expect(screen.getByRole("alert").textContent).toContain("couldn't be loaded");
  expect(screen.queryByRole("link")).toBeNull();
  expect(loader).toHaveBeenCalledTimes(1);

  await userEvent.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByText("Loaded")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(loader).toHaveBeenCalledTimes(2);
});

it("offers to sign in again when refreshing the session failed", async () => {
  open("session");
  const link = await screen.findByRole("link", { name: "Sign in again" });
  expect(link.getAttribute("href")).toBe("/login");
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
});

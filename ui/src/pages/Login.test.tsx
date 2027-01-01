// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { forgetMe } from "./Boards/loaders";
import Login from "./Login";

vi.mock("./Boards/loaders", () => ({ forgetMe: vi.fn() }));
vi.mock("./sendCode", () => ({
  sendCode: async () => ({ ok: true, session: "s1" }),
}));
vi.mock("@/offline/signOut", () => ({ finishSignOut: vi.fn() }));

afterEach(() => {
  cleanup();
  sessionStorage.clear();
  vi.mocked(forgetMe).mockReset();
});

const open = (address: string) =>
  render(
    <MemoryRouter initialEntries={[address]}>
      <Login />
    </MemoryRouter>,
  );

it("says when someone else signed in, and asks again who that is", () => {
  open("/login?someone-else");
  expect(screen.getByRole("status").textContent).toMatch(/^Someone else/);
  expect(forgetMe).toHaveBeenCalledOnce();
});

it("otherwise says nothing of it", () => {
  open("/login");
  expect(screen.queryByRole("status")).toBeNull();
  expect(forgetMe).not.toHaveBeenCalled();
});

const BOARD = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69";

it.each([
  ["keeps the board to open", `/login?board=${BOARD}`, BOARD],
  ["forgets one from before", "/login", null],
  [
    "keeps nothing that isn't a board's id",
    "/login?board=//evil.example",
    null,
  ],
])("asking for a code %s", async (_, address, kept) => {
  sessionStorage.setItem("board", "1b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69");
  open(address);
  await userEvent.type(screen.getByLabelText("Email"), "me@example.com{Enter}");
  await vi.waitFor(() => expect(sessionStorage.getItem("session")).toBe("s1"));
  expect(sessionStorage.getItem("board")).toBe(kept);
});

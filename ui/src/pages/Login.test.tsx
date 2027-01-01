// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { forgetMe } from "./Boards/loaders";
import Login from "./Login";

vi.mock("./Boards/loaders", () => ({ forgetMe: vi.fn() }));
vi.mock("@/offline/signOut", () => ({ finishSignOut: vi.fn() }));

afterEach(() => {
  cleanup();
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

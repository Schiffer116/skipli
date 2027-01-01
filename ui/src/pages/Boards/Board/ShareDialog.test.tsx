// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";

import { apiFetch } from "@/utils/apiFetch";

import ShareDialog from "./ShareDialog";

const me = { id: "u1", email: "me@example.com", name: "Me" };
vi.mock("../favorites", () => ({ useMe: () => me }));
vi.mock("@/offline/network", () => ({ useOffline: () => false }));
vi.mock("@/offline/copy", () => ({ updateBoard: vi.fn() }));
vi.mock("@/utils/apiFetch", () => ({
  apiFetch: vi.fn(async () => new Response(null, { status: 204 })),
}));

afterEach(cleanup);

const invite = async () => {
  const user = userEvent.setup();
  render(<ShareDialog boardId="b1" name="Board" owner="u1" members={[me]} />);
  await user.click(screen.getByRole("button", { name: "Share" }));
  await user.type(
    screen.getByLabelText("Email address"),
    "you@example.com{Enter}",
  );
  return user;
};

it("invites for the person the tab is for", async () => {
  await invite();
  expect(apiFetch).toHaveBeenCalledWith(
    "/api/boards/b1/invite",
    expect.objectContaining({ owner: me.id, method: "POST" }),
  );
});

it("says how the invited person gets in, until it closes", async () => {
  const user = await invite();
  expect((await screen.findByRole("status")).textContent).toBe(
    "Skipli doesn't send an email. Let them know: they'll see this board when they sign in with you@example.com.",
  );
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "Share" }));
  expect(screen.queryByRole("status")).toBeNull();
});

it("says nothing of getting in when inviting fails", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce(
    new Response(null, { status: 400 }),
  );
  await invite();
  await screen.findByRole("alert");
  expect(screen.queryByRole("status")).toBeNull();
});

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

const invite = async (members = [me]) => {
  const user = userEvent.setup();
  render(
    <ShareDialog boardId="b1" name="Board" owner="u1" members={members} />,
  );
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

const emailSent = (sent: boolean) => Response.json({ emailSent: sent });

it.each([
  ["that they were mailed", emailSent(true), /^We emailed you@example.com\./],
  [
    "that they weren't",
    emailSent(false),
    /^you@example.com has access, but no email was sent\. Let them know/,
  ],
  [
    "so too for an older API",
    new Response(null, { status: 204 }),
    /no email was sent/,
  ],
])("says %s, until it closes", async (_, answer, text) => {
  vi.mocked(apiFetch).mockResolvedValueOnce(answer);
  const user = await invite();
  expect((await screen.findByRole("status")).textContent).toMatch(text);
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "Share" }));
  expect(screen.queryByRole("status")).toBeNull();
});

it("says when someone was a member already", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce(emailSent(false));
  await invite([me, { id: "u2", email: "You@example.com", name: "You" }]);
  expect((await screen.findByRole("status")).textContent).toBe(
    "you@example.com already has access to this board.",
  );
});

it("says that someone was mailed whose removal it had not heard of", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce(emailSent(true));
  await invite([me, { id: "u2", email: "you@example.com", name: "You" }]);
  expect((await screen.findByRole("status")).textContent).toMatch(
    /^We emailed/,
  );
});

it("says nothing of getting in when inviting fails", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce(
    new Response(null, { status: 400 }),
  );
  await invite();
  await screen.findByRole("alert");
  expect(screen.queryByRole("status")).toBeNull();
});

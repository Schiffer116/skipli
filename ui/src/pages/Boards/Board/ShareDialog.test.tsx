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

it("invites for the person the tab is for", async () => {
  const user = userEvent.setup();
  render(<ShareDialog boardId="b1" name="Board" owner="u1" members={[me]} />);
  await user.click(screen.getByRole("button", { name: "Share" }));
  await user.type(
    screen.getByLabelText("Email address"),
    "you@example.com{Enter}",
  );
  expect(apiFetch).toHaveBeenCalledWith(
    "/api/boards/b1/invite",
    expect.objectContaining({ owner: me.id, method: "POST" }),
  );
});

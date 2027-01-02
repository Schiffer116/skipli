// @vitest-environment jsdom
import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { isLeaving } from "@/board/membership";
import { forgetBoard, updateBoard } from "@/offline/copy";
import { apiFetch } from "@/utils/apiFetch";
import { socket } from "@/utils/socket";

import ShareDialog from "./ShareDialog";

const ann = { id: "u1", email: "ann@example.com", name: "Ann" };
const bo = { id: "u2", email: "bo@example.com", name: "Bo" };
const cy = { id: "u3", email: "cy@example.com", name: "Cy" };

let me = ann;
let offline = false;
vi.mock("../favorites", () => ({ useMe: () => me }));
vi.mock("@/offline/network", () => ({
  useOffline: () => offline,
  isOffline: () => offline,
}));
vi.mock("@/offline/copy", () => ({
  updateBoard: vi.fn(),
  forgetBoard: vi.fn(async () => {}),
  loadPending: async () => [],
  saveBoard: async () => {},
}));
vi.mock("@/offline/pending", () => ({
  pending: () => ({ settled: async () => {} }),
}));
vi.mock("@/utils/throwIfNotOk", () => ({ throwIfNotOk: () => {} }));
vi.mock("@/utils/apiFetch", () => ({ apiFetch: vi.fn() }));
let tellRemoved: (boardId: string, memberId: string) => void = () => {};
vi.mock("@/utils/socket", () => ({
  socket: { onMemberRemoved: vi.fn() },
}));

const answer = (status: number) => new Response(null, { status });
const removals = () =>
  vi
    .mocked(apiFetch)
    .mock.calls.filter(([, init]) => init.method === "DELETE")
    .map(([url, { owner }]) => [url, owner]);

beforeEach(() => {
  me = ann;
  offline = false;
  vi.mocked(apiFetch).mockReset().mockResolvedValue(answer(204));
  vi.mocked(socket.onMemberRemoved).mockImplementation((handler) => {
    tellRemoved = handler;
    return () => {};
  });
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

// Opens the dialog of Ann's board, shared with Bo and Cy.
async function openDialog(members = [ann, bo, cy]) {
  const user = userEvent.setup();
  const router = createMemoryRouter(
    [
      {
        path: "/boards/b1",
        element: (
          <ShareDialog boardId="b1" name="Plans" owner="u1" members={members} />
        ),
      },
      { path: "/boards", element: <p>Your boards</p> },
    ],
    { initialEntries: ["/boards/b1"] },
  );
  render(<RouterProvider router={router} />);
  await user.click(screen.getByRole("button", { name: "Share" }));
  return user;
}
const people = () =>
  within(screen.getByRole("list"))
    .getAllByRole("listitem")
    .map((item) => item.querySelector("p")!.textContent);
const actions = () =>
  within(screen.getByRole("list"))
    .queryAllByRole("button")
    .map((button) => button.getAttribute("aria-label") ?? button.textContent);

it("offers the owner to remove each other member, and a member to leave", async () => {
  await openDialog();
  expect(actions()).toEqual(["Remove Bo", "Remove Cy"]);
  cleanup();
  me = bo;
  await openDialog();
  expect(actions()).toEqual(["Leave board"]);
});

it("removes someone once confirmed, by keyboard", async () => {
  const user = await openDialog();
  screen.getByRole("button", { name: "Remove Bo" }).focus();
  await user.keyboard("{Enter}");
  expect(screen.getByRole("alertdialog").textContent).toContain("Remove Bo?");
  await user.keyboard("{Escape}");
  expect(removals()).toEqual([]);

  await user.keyboard("{Enter}{Tab}{Enter}");
  expect(removals()).toEqual([["/api/boards/b1/members/u2", "u1"]]);
  expect(people()).toEqual(["Ann (you)", "Cy"]);
  expect(updateBoard).toHaveBeenCalledWith("u1", "b1", { members: [ann, cy] });
  await vi.waitFor(() =>
    expect(document.activeElement).toBe(screen.getByRole("dialog")),
  );
});

it("says when removing fails, and can be tried again", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce(answer(500));
  const user = await openDialog();
  await user.click(screen.getByRole("button", { name: "Remove Bo" }));
  await user.click(screen.getByRole("button", { name: "Remove" }));
  expect(screen.getByRole("alert").textContent).toBe(
    "Couldn't remove them. Try again.",
  );
  await user.click(screen.getByRole("button", { name: "Remove" }));
  expect(people()).toEqual(["Ann (you)", "Cy"]);
});

// The server tells of the removal before it answers that it didn't finish.
it("can finish a removal that failed after the person was gone", async () => {
  vi.mocked(apiFetch).mockImplementationOnce(async () => {
    act(() => tellRemoved("b1", "u2"));
    return answer(500);
  });
  const user = await openDialog();
  await user.click(screen.getByRole("button", { name: "Remove Bo" }));
  await user.click(screen.getByRole("button", { name: "Remove" }));
  expect(screen.getByRole("alert").textContent).toBe(
    "Couldn't remove them. Try again.",
  );
  await user.click(screen.getByRole("button", { name: "Cancel" }));
  expect(people()).toEqual(["Ann (you)", "Cy", "Bo"]);

  await user.click(screen.getByRole("button", { name: "Remove Bo" }));
  await user.click(screen.getByRole("button", { name: "Remove" }));
  expect(removals()).toHaveLength(2);
  expect(people()).toEqual(["Ann (you)", "Cy"]);
});

it("finishes the removal of someone just invited by the id it had", async () => {
  const user = await openDialog([ann]);
  await user.type(
    screen.getByLabelText("Email address"),
    "Bo@example.com{Enter}",
  );
  vi.mocked(apiFetch)
    .mockResolvedValueOnce(
      Response.json({ id: "b1", members: [ann, bo], cards: [] }),
    )
    .mockResolvedValueOnce(answer(500));
  await user.click(screen.getByRole("button", { name: "Remove Bo" }));
  await user.click(screen.getByRole("button", { name: "Remove" }));
  await user.click(screen.getByRole("button", { name: "Remove" }));
  const removal = ["/api/boards/b1/members/u2", "u1"];
  expect(removals()).toEqual([removal, removal]);
  expect(people()).toEqual(["Ann (you)"]);
});

it("removes someone just invited, who is listed by address, by their id", async () => {
  const user = await openDialog([ann]);
  await user.type(
    screen.getByLabelText("Email address"),
    "Bo@example.com{Enter}",
  );
  vi.mocked(apiFetch).mockResolvedValueOnce(
    Response.json({ id: "b1", members: [ann, bo], cards: [] }),
  );
  await user.click(screen.getByRole("button", { name: "Remove Bo" }));
  await user.click(screen.getByRole("button", { name: "Remove" }));
  expect(removals()).toEqual([["/api/boards/b1/members/u2", "u1"]]);
  expect(people()).toEqual(["Ann (you)"]);
  // Nor does it go on saying that they have access.
  expect(screen.queryByRole("status")).toBeNull();
});

it("leaves for the boards page once confirmed", async () => {
  me = bo;
  let duringRequest = false;
  vi.mocked(apiFetch).mockImplementation(async () => {
    duringRequest = isLeaving("b1");
    return answer(204);
  });
  const user = await openDialog();
  await user.click(screen.getByRole("button", { name: "Leave board" }));
  await user.click(screen.getByRole("button", { name: "Leave board" }));
  await screen.findByText("Your boards");
  expect(removals()).toEqual([["/api/boards/b1/members/u2", "u2"]]);
  expect(forgetBoard).toHaveBeenCalledWith("u2", "b1");
  expect(duringRequest).toBe(true);
  expect(isLeaving("b1")).toBe(false);
});

it("stays on the board when leaving fails", async () => {
  me = bo;
  vi.mocked(apiFetch).mockRejectedValueOnce(new TypeError("Failed to fetch"));
  const user = await openDialog();
  await user.click(screen.getByRole("button", { name: "Leave board" }));
  await user.click(screen.getByRole("button", { name: "Leave board" }));
  expect(screen.getByRole("alert").textContent).toContain("Couldn't leave");
  expect(forgetBoard).not.toHaveBeenCalled();
  expect(isLeaving("b1")).toBe(false);
});

it.each([
  [ann, "Remove Bo", "Removing people needs a connection"],
  [bo, "Leave board", "Leaving the board needs a connection"],
])("is disabled offline (%#)", async (person, name, hint) => {
  me = person;
  offline = true;
  await openDialog();
  expect(screen.getByRole<HTMLButtonElement>("button", { name }).disabled).toBe(
    true,
  );
  expect(screen.getByText(hint)).toBeTruthy();
});

it("takes out who left or was removed elsewhere", async () => {
  await openDialog();
  await act(async () => tellRemoved("b2", "u2"));
  expect(people()).toEqual(["Ann (you)", "Bo", "Cy"]);
  await act(async () => tellRemoved("b1", "u2"));
  expect(people()).toEqual(["Ann (you)", "Cy"]);
  expect(updateBoard).toHaveBeenCalledWith("u1", "b1", { members: [ann, cy] });
});

it("takes out someone who leaves soon after being invited here", async () => {
  const user = await openDialog([ann, cy]);
  await user.type(
    screen.getByLabelText("Email address"),
    "bo@example.com{Enter}",
  );
  expect(people()).toEqual(["Ann (you)", "Cy", "bo"]);
  // The read may be a moment out of date.
  vi.mocked(apiFetch).mockResolvedValueOnce(
    Response.json({ id: "b1", members: [ann, bo, cy], cards: [] }),
  );
  await act(async () => tellRemoved("b1", "u2"));
  await vi.waitFor(() => expect(people()).toEqual(["Ann (you)", "Cy"]));
});

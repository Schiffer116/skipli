// @vitest-environment jsdom
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { signOut } from "@/offline/signOut";
import { apiFetch } from "@/utils/apiFetch";

import Header from "./Header";
import type { Favorite, Me } from "./loaders";

const unsent = vi.hoisted(() => ({ queued: 0 }));
vi.mock("@/offline/pending", () => ({ usePending: () => unsent }));
vi.mock("@/offline/network", () => ({ useOffline: () => false }));
vi.mock("@/offline/signOut", () => ({ signOut: vi.fn() }));
vi.mock("@/utils/apiFetch", async (original) => ({
  ...(await original()),
  apiFetch: vi.fn(),
}));
vi.mock("@/utils/theme", () => ({
  readTheme: () => "system",
  setTheme: vi.fn(),
}));

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.mocked(signOut).mockReset();
  unsent.queued = 0;
});

const me: Me = { id: "u1", email: "me@example.com", name: "Me" };

const favorite = (id: string, name: string) =>
  ({ id, name, owner: me.id }) as Favorite;

const favorites = [
  favorite("a", "Alpha"),
  favorite("b", "Bravo"),
  favorite("c", "Charlie"),
];

function Where() {
  return <p data-testid="where">{useLocation().pathname}</p>;
}

function renderBar(orderFavorites = vi.fn()) {
  render(
    <MemoryRouter initialEntries={["/boards"]}>
      <Header
        me={me}
        setMe={vi.fn()}
        favorites={favorites}
        orderFavorites={orderFavorites}
      />
      <Where />
    </MemoryRouter>,
  );
  const bar = screen.getByRole("navigation", { name: "Favorite boards" });
  const link = (name: string) => within(bar).getByRole("link", { name });
  const where = () => screen.getByTestId("where").textContent;
  return { link, where, orderFavorites };
}

// Presses on `from`, moves by dx/dy, and releases on `to`. A real browser then
// clicks the element under the pointer, which after a drag is often the dragged
// link itself. Returns false when that click was cancelled.
async function drag(
  user: ReturnType<typeof userEvent.setup>,
  from: HTMLElement,
  to: HTMLElement,
  dx: number,
  dy: number,
) {
  await user.pointer([
    { keys: "[MouseLeft>]", target: from, coords: { x: 10, y: 10 } },
    { coords: { x: 10 + dx / 2, y: 10 + dy / 2 }, target: from },
    { coords: { x: 10 + dx, y: 10 + dy }, target: to },
  ]);
  // The release and the click it causes come in one go, as in a browser.
  fireEvent.mouseUp(to, { clientX: 10 + dx, clientY: 10 + dy });
  return fireEvent.click(to);
}

describe("favorites bar", () => {
  it("a plain click still opens the board", async () => {
    const user = userEvent.setup();
    const { link, where, orderFavorites } = renderBar();

    await user.click(link("Bravo"));

    expect(where()).toBe("/boards/b");
    expect(orderFavorites).not.toHaveBeenCalled();
  });

  it("dropping a drag does not navigate, and saves the new order", async () => {
    const user = userEvent.setup();
    const { link, where, orderFavorites } = renderBar();

    // Charlie dragged left onto Alpha's spot, released over Charlie itself.
    const clicked = await drag(user, link("Charlie"), link("Charlie"), -220, 0);

    expect(clicked).toBe(false);
    expect(where()).toBe("/boards");
    expect(orderFavorites).toHaveBeenCalledExactlyOnceWith([
      favorites[2],
      favorites[0],
      favorites[1],
    ]);
  });

  it("swallows only the click that follows a drag", () => {
    // dnd-kit swallows every click for 50ms after a drag ends (its own timer),
    // so the timers are faked and advanced past that window, not waited out.
    vi.useFakeTimers();
    const { link, where } = renderBar();
    const charlie = link("Charlie");

    fireEvent.mouseDown(charlie, { button: 0, clientX: 10, clientY: 10 });
    fireEvent.mouseMove(document, { clientX: 60, clientY: 10 });
    fireEvent.mouseMove(document, { clientX: -210, clientY: 10 });
    fireEvent.mouseUp(charlie, { button: 0, clientX: -210, clientY: 10 });
    expect(fireEvent.click(charlie)).toBe(false);
    expect(where()).toBe("/boards");

    vi.advanceTimersByTime(50);
    fireEvent.click(link("Bravo"));
    expect(where()).toBe("/boards/b");
  });
});

describe("signing out", () => {
  // Signing out takes until finish is called.
  function holdSignOut() {
    let finish = () => {};
    vi.mocked(signOut).mockImplementation(
      () => new Promise<void>((resolve) => (finish = resolve)),
    );
    return () => finish();
  }

  it("says it's working, and takes one click only", async () => {
    const finish = holdSignOut();
    const user = userEvent.setup();
    const { where } = renderBar();
    await user.click(screen.getByRole("button", { name: /Me/ }));
    await user.click(screen.getByRole("button", { name: "Sign out" }));

    const button = screen.getByRole<HTMLButtonElement>("button", {
      name: "Signing out…",
    });
    expect(button.disabled).toBe(true);
    await user.click(button);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeNull();
    expect(signOut).toHaveBeenCalledOnce();

    finish();
    await vi.waitFor(() => expect(where()).toBe("/login"));
  });

  it("says so too when it discards unsaved changes", async () => {
    unsent.queued = 2;
    const finish = holdSignOut();
    const user = userEvent.setup();
    const { where } = renderBar();
    await user.click(screen.getByRole("button", { name: /Me/ }));
    await user.click(screen.getByRole("button", { name: "Sign out" }));
    await user.click(
      screen.getByRole("button", { name: "Sign out and discard" }),
    );

    const dialog = within(screen.getByRole("alertdialog"));
    const button = dialog.getByRole<HTMLButtonElement>("button", {
      name: "Signing out…",
    });
    expect(button.disabled).toBe(true);
    await user.click(button);
    expect(signOut).toHaveBeenCalledOnce();

    finish();
    await vi.waitFor(() => expect(where()).toBe("/login"));
  });
});

describe("changing your name", () => {
  const rename = async () => {
    const user = userEvent.setup();
    renderBar();
    await user.click(screen.getByTitle(me.email));
    await user.clear(screen.getByLabelText("Name"));
    await user.type(screen.getByLabelText("Name"), "New{Enter}");
  };

  it("is asked for the person the tab is for", async () => {
    vi.mocked(apiFetch).mockResolvedValue(Response.json(me));
    await rename();
    expect(apiFetch).toHaveBeenCalledWith(
      "/api/me",
      expect.objectContaining({ owner: me.id, method: "PUT" }),
    );
  });

  it("says when someone else has signed in", async () => {
    vi.mocked(apiFetch).mockResolvedValue(new Response(null, { status: 412 }));
    await rename();
    await screen.findByText(/Someone else signed in on this browser/);
  });
});

// @vitest-environment jsdom
// Alice's old tab, after Bob and then Alice again signed in beside it.
import "fake-indexeddb/auto";

import { locks } from "node:worker_threads";

import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { loaderArguments } from "./Boards/loaderArguments";

// jsdom has no Web Locks.
Object.defineProperty(navigator, "locks", { value: locks });
vi.mock("@/utils/socket", () => ({
  socket: { joinEarly: () => () => {} },
}));

const alice = { id: "alice", email: "alice@example.com", name: "Alice" };
const bob = { id: "bob", email: "bob@example.com", name: "Bob" };

// Whose session the browser's cookies are, and how /api/me answers.
let session: typeof alice | null = null;
const answerMe = async () => Response.json(session);
let me = answerMe;
vi.stubGlobal("fetch", async (url: string) => {
  if (url === "/api/auth/verify") session = alice;
  if (url === "/api/auth/signout") session = null;
  if (url.startsWith("/api/auth/")) return new Response(null, { status: 204 });
  if (url === "/api/me") return me();
  return Response.json({ boards: [], teamBoards: [] });
});

// A tab has its own modules, and shares the device's storage and cookies.
async function openTab() {
  vi.resetModules();
  const { boardsLoader } = await import("./Boards/loaders");
  const { signOut } = await import("@/offline/signOut");
  const { default: Verify } = await import("./Verify");
  return { openBoards: () => boardsLoader(loaderArguments()), signOut, Verify };
}

// Loading the app's modules for three tabs takes long on a busy machine. This only
// ends a test that hangs.
const TIME_LIMIT = 120_000;

afterEach(() => {
  cleanup();
  localStorage.clear();
  sessionStorage.clear();
  me = answerMe;
});

it.each([
  ["hasn't answered", () => new Promise<Response>(() => {})],
  ["fails", async () => new Response(null, { status: 500 })],
])(
  "ends the session of a new sign-in when /api/me %s",
  async (_, unanswered) => {
    session = alice;
    const oldTab = await openTab();
    await oldTab.openBoards();
    session = bob;
    await (await openTab()).openBoards();

    const newTab = await openTab();
    sessionStorage.setItem("email", alice.email);
    sessionStorage.setItem("session", "s1");
    const router = createMemoryRouter(
      [{ path: "/verify", element: <newTab.Verify /> }, { path: "/boards" }],
      { initialEntries: ["/verify"] },
    );
    const signedIn = new Promise<void>((resolve) =>
      router.subscribe(({ location }) => {
        if (location.pathname === "/boards") resolve();
      }),
    );
    render(<RouterProvider router={router} />);
    await userEvent.type(
      screen.getByLabelText("Verification code"),
      "12345678",
    );
    await userEvent.click(screen.getByRole("button", { name: "Verify" }));
    await act(() => signedIn);
    expect(session).toBe(alice);
    me = unanswered;
    void newTab.openBoards().catch(() => {});

    await oldTab.signOut(alice.id);
    expect(session).toBeNull();
  },
  TIME_LIMIT,
);

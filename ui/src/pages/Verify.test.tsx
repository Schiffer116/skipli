// @vitest-environment jsdom
import { locks } from "node:worker_threads";

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { requestSessionCookies } from "@/utils/sessionCookies";

import Verify from "./Verify";

// jsdom has no Web Locks.
Object.defineProperty(navigator, "locks", { value: locks });

vi.mock("@/offline/session", () => ({
  guestState: () => null,
  setActiveUser: vi.fn(),
  setSignOutPending: vi.fn(),
}));
vi.mock("./Boards/loaders", () => ({ forgetMe: vi.fn() }));

const fetchMock = vi.fn();

beforeEach(() => {
  sessionStorage.setItem("email", "me@example.com");
  sessionStorage.setItem("session", "old");
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  cleanup();
  sessionStorage.clear();
  vi.unstubAllGlobals();
});

const open = () =>
  render(
    <MemoryRouter>
      <Verify />
    </MemoryRouter>,
  );

describe("Verify", () => {
  it("keeps only the first 8 digits", async () => {
    open();
    const input = screen.getByLabelText<HTMLInputElement>("Verification code");
    await userEvent.type(input, "12a3-45 678 9");
    expect(input.value).toBe("12345678");
  });

  it("replaces the digit in the clicked box", async () => {
    open();
    const input = screen.getByLabelText<HTMLInputElement>("Verification code");
    await userEvent.type(input, "12345678");
    document.querySelectorAll("[data-box]").forEach((box, index) => {
      vi.spyOn(box, "getBoundingClientRect").mockReturnValue(
        new DOMRect(index * 10, 0, 10, 10),
      );
    });
    fireEvent.click(input, { clientX: 25 });
    expect([input.selectionStart, input.selectionEnd]).toEqual([2, 3]);
    await userEvent.keyboard("9");
    expect(input.value).toBe("12945678");
  });

  it("takes a pasted code with a space in it", async () => {
    open();
    const input = screen.getByLabelText<HTMLInputElement>("Verification code");
    await userEvent.click(input);
    await userEvent.paste("1234 5678");
    expect(input.value).toBe("12345678");
  });

  it("resends the code and stores the new session", async () => {
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ session: "new" }), { status: 200 }),
    );
    open();
    await userEvent.click(screen.getByRole("button", { name: "Resend code" }));

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/auth/send",
      expect.objectContaining({
        body: JSON.stringify({ email: "me@example.com" }),
      }),
    );
    expect(await screen.findByText(/new code is on its way/)).toBeTruthy();
    expect(sessionStorage.getItem("session")).toBe("new");
  });

  it("shows the cooldown when resending too soon", async () => {
    fetchMock.mockResolvedValue(new Response("{}", { status: 429 }));
    open();
    await userEvent.click(screen.getByRole("button", { name: "Resend code" }));

    expect((await screen.findByRole("alert")).textContent).toContain(
      "Wait a minute before requesting another.",
    );
    expect(sessionStorage.getItem("session")).toBe("old");
  });

  it("signs in only once a sign-out under way is answered", async () => {
    let answer = () => {};
    const signedOut = requestSessionCookies(
      () => new Promise<void>((resolve) => (answer = resolve)),
    );
    fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
    open();
    await userEvent.type(
      screen.getByLabelText("Verification code"),
      "12345678",
    );
    await userEvent.click(screen.getByRole("button", { name: "Verify" }));
    await screen.findByRole("button", { name: "Verifying…" });
    expect(fetchMock).not.toHaveBeenCalled();

    answer();
    await signedOut;
    await vi.waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/auth/verify",
        expect.anything(),
      ),
    );
  });
});

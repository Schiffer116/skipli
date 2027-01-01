// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { createMemoryRouter, data, RouterProvider } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import ErrorPage from "./ErrorPage";

beforeEach(() => void vi.spyOn(console, "error").mockImplementation(() => {}));
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

// The title, and the ways on, for an error a loader throws.
async function shown(about: string | null, status: number) {
  const router = createMemoryRouter([
    {
      path: "/",
      loader: () => {
        throw data(about, { status });
      },
      errorElement: <ErrorPage />,
    },
  ]);
  render(<RouterProvider router={router} />);
  const title = (await screen.findByRole("heading")).textContent;
  const ways = [
    ...screen.queryAllByRole("link"),
    ...screen.queryAllByRole("button"),
  ].map((element) => element.textContent);
  return { title, ways };
}

const usual = {
  title: "Something went wrong",
  ways: ["Go to your boards", "Try again"],
};

it.each([403, 404, 429, 500, 503])(
  "a %i to the board list is the usual error, with a way to try again",
  async (status) => {
    expect(await shown("other", status)).toEqual(usual);
  },
);

it("a 503 to a board doesn't say that the person is offline", async () => {
  expect(await shown("board", 503)).toEqual(usual);
});

it.each([
  ["board", 403, "You don't have access"],
  ["board", 404, "Page not found"],
  [null, 404, "Page not found"],
])("%s, %i: %s", async (about, status, title) => {
  expect(await shown(about, status)).toEqual({
    title,
    ways: ["Go to your boards"],
  });
});

it.each([
  ["board offline", "Not available offline"],
  ["signed-out offline", "You're offline"],
])("%s: %s", async (about, title) => {
  expect((await shown(about, 503)).title).toBe(title);
});

it("offers to sign in again when the session couldn't be refreshed", async () => {
  const { title, ways } = await shown("session", 502);
  expect(title).toBe("Something went wrong");
  expect(ways).toEqual(["Go to your boards", "Sign in again", "Try again"]);
  const link = screen.getByRole("link", { name: "Sign in again" });
  expect(link.getAttribute("href")).toBe("/login");
});

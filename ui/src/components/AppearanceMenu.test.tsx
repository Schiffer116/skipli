// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { useListItemOpacity } from "@/utils/dropPreview";

import AppearanceMenu from "./AppearanceMenu";

vi.mock("@/utils/theme", () => ({
  readTheme: () => "system",
  setTheme: vi.fn(),
}));

afterEach(() => {
  cleanup();
  localStorage.clear();
});

function DraggedItem() {
  return <p data-testid="item">{useListItemOpacity(true)}</p>;
}

const toggle = async () => {
  await userEvent.click(screen.getByRole("button", { name: /^Appearance/ }));
  await userEvent.click(
    screen.getByRole("menuitemcheckbox", { name: "Show drop preview" }),
  );
};
const opacity = () => screen.getByTestId("item").textContent;

describe("AppearanceMenu", () => {
  it("turns the drop preview off and on again, and remembers it", async () => {
    render(
      <>
        <AppearanceMenu />
        <DraggedItem />
      </>,
    );
    expect(opacity()).toBe("0.5");

    await toggle();
    expect(opacity()).toBe("0");
    expect(localStorage.getItem("skipli:dropPreview")).toBe("off");

    await toggle();
    expect(opacity()).toBe("0.5");
    expect(localStorage.getItem("skipli:dropPreview")).toBeNull();
  });
});

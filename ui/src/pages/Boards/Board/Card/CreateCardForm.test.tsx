// @vitest-environment jsdom
import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { renderInBoard } from "../renderInBoard";
import CreateCardForm from "./CreateCardForm";

afterEach(cleanup);

const make = vi.fn(async () => {});
const setShowCreateCardForm = vi.fn();

function open() {
  renderInBoard(
    <>
      <button>Empty space</button>
      <CreateCardForm />
    </>,
    { make, setShowCreateCardForm },
  );
}

describe("Create a card", () => {
  it("closes when the user clicks outside the form", async () => {
    const user = userEvent.setup();
    open();
    await user.type(screen.getByPlaceholderText("Name"), "Half typed");
    await user.click(screen.getByRole("button", { name: "Empty space" }));

    expect(setShowCreateCardForm).toHaveBeenCalledExactlyOnceWith(false);
    expect(make).not.toHaveBeenCalled();
  });

  it("stays open when the user clicks inside the form", async () => {
    const user = userEvent.setup();
    open();
    await user.click(screen.getByPlaceholderText("Name"));
    await user.click(screen.getByText("Create a card"));

    expect(setShowCreateCardForm).not.toHaveBeenCalled();
  });
});

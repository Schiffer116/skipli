// @vitest-environment jsdom
import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { renderInBoard } from "../renderInBoard";
import EditCardDialog from "./EditCardDialog";
import EditTaskDialog from "./Task/EditTaskDialog";

afterEach(cleanup);

const make = vi.fn(async () => {});

function open(dialog: React.ReactNode) {
  make.mockClear();
  renderInBoard(dialog, { make });
}

// Stops a submit before React sees it.
const holdBack = (e: Event) => {
  e.preventDefault();
  e.stopPropagation();
};

const card = <EditCardDialog id="c1" name="Todo" description="" />;

describe("Edit card", () => {
  it("saves the new name and description, then closes", async () => {
    const user = userEvent.setup();
    open(card);
    await user.click(screen.getByRole("button", { name: "Edit card" }));
    await user.clear(screen.getByLabelText("Name"));
    await user.type(screen.getByLabelText("Name"), "Done");
    await user.type(screen.getByLabelText("Description"), "Shipped");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(make).toHaveBeenCalledExactlyOnceWith({
      type: "updateCard",
      boardId: "b1",
      cardId: "c1",
      name: "Done",
      description: "Shipped",
    });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  // In a browser the click's own handlers, then React's re-render, run
  // before the form is submitted: a Save that closes the dialog removes the
  // form first, and the browser drops the submit ("form is not connected").
  // jsdom submits before re-rendering, so hold back the submit and check
  // the click alone leaves the form in place.
  it("keeps the form open until it's submitted", async () => {
    const user = userEvent.setup();
    open(card);
    await user.click(screen.getByRole("button", { name: "Edit card" }));

    document.addEventListener("submit", holdBack, true);
    await user.click(screen.getByRole("button", { name: "Save" }));
    document.removeEventListener("submit", holdBack, true);

    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(make).not.toHaveBeenCalled();
  });

  it("saves on Enter", async () => {
    const user = userEvent.setup();
    open(card);
    await user.click(screen.getByRole("button", { name: "Edit card" }));
    await user.type(screen.getByLabelText("Name"), "!{Enter}");

    expect(make).toHaveBeenCalledOnce();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("changes nothing on Cancel or Escape", async () => {
    const user = userEvent.setup();
    open(card);
    await user.click(screen.getByRole("button", { name: "Edit card" }));
    await user.type(screen.getByLabelText("Name"), "!");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).toBeNull();

    await user.click(screen.getByRole("button", { name: "Edit card" }));
    await user.type(screen.getByLabelText("Name"), "!");
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();

    expect(make).not.toHaveBeenCalled();
  });

  // A teammate's edits to the fields left alone survive.
  it("saves nothing when nothing changed", async () => {
    const user = userEvent.setup();
    open(card);
    await user.click(screen.getByRole("button", { name: "Edit card" }));
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(make).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("stays open without saving an empty name", async () => {
    const user = userEvent.setup();
    open(card);
    await user.click(screen.getByRole("button", { name: "Edit card" }));
    await user.clear(screen.getByLabelText("Name"));
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(make).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });
});

describe("Edit task", () => {
  it("saves only the field it changed, then closes", async () => {
    const user = userEvent.setup();
    open(<EditTaskDialog id="t1" cardId="c1" name="Milk" description="" />);
    await user.click(screen.getByRole("button", { name: "Edit task" }));
    document.addEventListener("submit", holdBack, true);
    await user.click(screen.getByRole("button", { name: "Save" }));
    document.removeEventListener("submit", holdBack, true);
    expect(screen.getByRole("dialog")).toBeTruthy();

    await user.type(screen.getByLabelText("Name"), " and eggs");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(make).toHaveBeenCalledExactlyOnceWith({
      type: "updateTask",
      boardId: "b1",
      cardId: "c1",
      taskId: "t1",
      name: "Milk and eggs",
    });
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

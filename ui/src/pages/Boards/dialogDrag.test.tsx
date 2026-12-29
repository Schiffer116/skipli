// @vitest-environment jsdom
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { createMemoryRouter, Outlet, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import Board from "./Board/Board";
import SortableBoards from "./BoardList/SortableBoards";
import type { BoardViewData, Me } from "./loaders";

const cards = [{ id: "c1", name: "Todo", description: "", tasks: [] }];

vi.mock("@/board/useOpenBoard", () => ({
  default: () => ({ cards, make: vi.fn() }),
}));
vi.mock("@/board/usePresence", () => ({ default: () => [] }));

const me: Me = { id: "u1", email: "me@example.com", name: "Me" };
const board = {
  id: "b1",
  name: "Home",
  description: "",
  owner: me.id,
  favorite: false,
  members: [],
  cardsWithTasks: cards,
  taskCount: 0,
  doneCount: 0,
};

const list = <SortableBoards boards={[board]} setBoards={vi.fn()} editable />;
const openBoard = (
  <Board board={board as unknown as BoardViewData} onFresh={vi.fn()} />
);

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal("matchMedia", () => ({
    matches: false,
    addEventListener() {},
    removeEventListener() {},
  }));
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
});

function show(page: React.ReactNode) {
  const router = createMemoryRouter(
    [
      {
        element: (
          <Outlet
            context={{ me, favorites: [], toggleFavorite: () => {} }}
          />
        ),
        children: [
          { path: "/start/:boardId", element: page },
          { path: "/boards/:boardId", element: <p>Opened</p> },
        ],
      },
    ],
    { initialEntries: ["/start/b1"] },
  );
  render(<RouterProvider router={router} />);
}

const wait = (ms: number) =>
  act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

// dnd-kit announces every drag to screen readers.
const announced = () =>
  document.querySelector("[id^=DndLiveRegion]")!.textContent !== "";

const touchAt = (clientY: number) => {
  const touches = [{ clientX: 50, clientY }];
  return { touches, changedTouches: touches };
};

// Each lets go again, and answers whether it started a drag. dnd-kit holds
// back clicks for 50ms after one.
async function longPress(element: Element) {
  fireEvent.touchStart(element, touchAt(50));
  await wait(300);
  fireEvent.touchMove(element, touchAt(90));
  await wait(50);
  const dragged = announced();
  fireEvent.touchEnd(element, touchAt(90));
  await wait(100);
  return dragged;
}

async function dragByMouse(element: Element) {
  fireEvent.mouseDown(element, { button: 0, clientX: 50, clientY: 50 });
  fireEvent.mouseMove(element, { clientX: 50, clientY: 90 });
  await wait(50);
  const dragged = announced();
  fireEvent.mouseUp(element);
  await wait(100);
  return dragged;
}

const overlay = () => document.querySelector("[data-slot=dialog-overlay]")!;

describe.each([
  ["board", list, "Edit board", "Home"],
  ["card", openBoard, "Edit card", "Todo"],
])("The edit dialog of a %s", (_, page, button, title) => {
  const open = async () => {
    show(page);
    fireEvent.click(screen.getByRole("button", { name: button }));
    await wait(0);
  };

  it("doesn't drag it on a press in a field or outside the dialog", async () => {
    await open();
    expect(await longPress(screen.getByLabelText("Name"))).toBe(false);
    expect(await longPress(overlay())).toBe(false);
    expect(await dragByMouse(screen.getByLabelText("Name"))).toBe(false);
    expect(await dragByMouse(overlay())).toBe(false);
  });

  // The dialog's scroll lock reads where each touch starts there.
  it("lets touches in the dialog reach the document", async () => {
    await open();
    const reached = vi.fn();
    document.addEventListener("touchstart", reached);
    fireEvent.touchStart(screen.getByLabelText("Name"), touchAt(50));
    document.removeEventListener("touchstart", reached);
    expect(reached).toHaveBeenCalledOnce();
  });

  it.each([
    ["touch", longPress],
    ["mouse", dragByMouse],
  ])("leaves it draggable by %s", async (_, drag) => {
    show(page);
    const name = screen.getByText(title, {
      selector: "[data-slot=card-title]",
    });
    expect(await drag(name)).toBe(true);
  });
});

describe("A board in the list", () => {
  it("opens on a click on it, not on one outside its edit dialog", async () => {
    show(list);
    fireEvent.click(screen.getByRole("button", { name: "Edit board" }));
    await wait(0);
    fireEvent.click(overlay());
    await wait(0);
    expect(screen.queryByText("Opened")).toBeNull();

    fireEvent.click(screen.getByText("Home"));
    await wait(0);
    expect(screen.getByText("Opened")).toBeTruthy();
  });
});

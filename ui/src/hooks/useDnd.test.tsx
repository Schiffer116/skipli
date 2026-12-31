// @vitest-environment jsdom
import type { DragEndEvent, DragStartEvent } from "@dnd-kit/core";
import { act, cleanup, renderHook } from "@testing-library/react";
import { useState } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import type { CardType } from "@/pages/Boards/Board/Card";

import useDnd from "./useDnd";

const task = (id: string) => ({
  id,
  cardId: "c1",
  name: id,
  description: "",
  status: "pending" as const,
});
const card = (id: string, tasks: CardType["tasks"] = []) => ({
  id,
  name: id,
  description: "",
  tasks,
});
const cards: CardType[] = [
  card("c1", [task("t1"), task("t2"), task("t3")]),
  card("c2"),
  card("c3"),
];

afterEach(cleanup);

// Drags one item and drops it over another, and answers what that changed.
function drop(id: string, overId: string, masonry = false) {
  const make = vi.fn(async () => {});
  const { result } = renderHook(
    () => {
      const [activeCard, setActiveCard] = useState<CardType | null>(null);
      const [activeTask, setActiveTask] = useState<
        CardType["tasks"][number] | null
      >(null);
      return useDnd(
        cards,
        make,
        activeCard,
        setActiveCard,
        activeTask,
        setActiveTask,
        masonry,
      );
    },
    {
      wrapper: ({ children }) => (
        <MemoryRouter initialEntries={["/boards/b1"]}>
          <Routes>
            <Route path="/boards/:boardId" element={children} />
          </Routes>
        </MemoryRouter>
      ),
    },
  );
  const active = { id };
  act(() => result.current.onDragStart({ active } as DragStartEvent));
  act(() =>
    result.current.onDragEnd({ active, over: { id: overId } } as DragEndEvent),
  );
  return make.mock.calls.flat();
}

it.each(["c1", "c2", "c3", "t1", "t2", "t3"])(
  "changes nothing when %s is dropped where it was",
  (id) => {
    expect(drop(id, id)).toEqual([]);
    expect(drop(id, id, true)).toEqual([]);
  },
);

it("moves a card or task to either end", () => {
  expect(drop("c2", "c1")).toMatchObject([
    { type: "moveCard", cardId: "c2", beforeId: null, afterId: "c1" },
  ]);
  expect(drop("t1", "t3")).toMatchObject([
    { type: "moveTask", taskId: "t1", beforeId: "t3", afterId: null },
  ]);
});

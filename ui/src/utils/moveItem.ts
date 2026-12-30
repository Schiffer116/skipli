import type { UniqueIdentifier } from "@dnd-kit/core";
import { arrayMove } from "@dnd-kit/sortable";

// The items after dropping the one with this id on another.
export function moveItem<T extends { id: string }>(
  items: T[],
  id: UniqueIdentifier,
  overId: UniqueIdentifier,
) {
  return arrayMove(
    items,
    items.findIndex((item) => item.id === id),
    items.findIndex((item) => item.id === overId),
  );
}

import type { CollisionDetection } from "@dnd-kit/core";

// Ranks drop targets by how far their vertical axis is from the dragged
// item's, for items in a row. Unlike closestCenter it ignores height, so a
// tall card gives way as soon as a short one.
export const closestVerticalAxis: CollisionDetection = ({
  collisionRect,
  droppableRects,
  droppableContainers,
}) => {
  const axis = collisionRect.left + collisionRect.width / 2;

  return droppableContainers
    .flatMap((droppableContainer) => {
      const { id } = droppableContainer;
      const rect = droppableRects.get(id);
      if (!rect) return [];
      const value = Math.abs(rect.left + rect.width / 2 - axis);
      return [{ id, data: { droppableContainer, value } }];
    })
    .sort((a, b) => a.data.value - b.data.value);
};

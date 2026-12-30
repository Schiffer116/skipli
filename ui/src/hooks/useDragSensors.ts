import { useSensor, useSensors } from "@dnd-kit/core";
import { sortableKeyboardCoordinates } from "@dnd-kit/sortable";

import { OwnKeyboardSensor } from "@/utils/keyboardSensor";
import { OwnMouseSensor, OwnTouchSensor } from "@/utils/pointerSensors";

// How dragging a board, card or task starts: a mouse moves 5px, a finger
// presses for a quarter of a second, or the keyboard picks it up.
export default function useDragSensors() {
  return useSensors(
    useSensor(OwnMouseSensor, {
      activationConstraint: { distance: 5 },
    }),
    useSensor(OwnTouchSensor, {
      activationConstraint: { delay: 250, tolerance: 5 },
    }),
    useSensor(OwnKeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );
}

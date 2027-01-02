import { useSyncExternalStore } from "react";

import { readStored, writeStored } from "./deviceStorage";

// Whether a dragged board, card or task also shows faded where it would be
// dropped, rather than leaving an empty space there. Chosen per device in
// the header's Appearance menu, and on by default.
const DROP_PREVIEW_KEY = "skipli:dropPreview";

const readShown = () => readStored(DROP_PREVIEW_KEY) !== "off";

let shown = readShown();
const listeners = new Set<() => void>();

function update(next: boolean) {
  shown = next;
  listeners.forEach((listener) => listener());
}

export function setDropPreview(next: boolean) {
  writeStored(DROP_PREVIEW_KEY, next ? null : "off");
  update(next);
}

// Keeps up with the choice changing in another tab.
window.addEventListener("storage", (e) => {
  if (e.key === DROP_PREVIEW_KEY || e.key === null) update(readShown());
});

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}

export const useDropPreview = () => useSyncExternalStore(subscribe, () => shown);

// The opacity of an item in its list, whose copy follows the pointer while
// it is dragged. At 0 it still takes up its space.
export function useListItemOpacity(isDragging: boolean) {
  const preview = useDropPreview();
  if (!isDragging) return 1;
  return preview ? 0.5 : 0;
}

import { useSyncExternalStore } from "react";

// Whether a dragged board, card or task also shows faded where it would be
// dropped, rather than leaving an empty space there. Chosen per device in
// the header's Appearance menu, and on by default.
const DROP_PREVIEW_KEY = "skipli:dropPreview";

function readStored() {
  try {
    return localStorage.getItem(DROP_PREVIEW_KEY) !== "off";
  } catch {
    return true;
  }
}

let shown = readStored();
const listeners = new Set<() => void>();

function update(next: boolean) {
  shown = next;
  listeners.forEach((listener) => listener());
}

export function setDropPreview(next: boolean) {
  try {
    if (next) localStorage.removeItem(DROP_PREVIEW_KEY);
    else localStorage.setItem(DROP_PREVIEW_KEY, "off");
  } catch {
    // Not remembered, but still applied for now.
  }
  update(next);
}

// Keeps up with the choice changing in another tab.
window.addEventListener("storage", (e) => {
  if (e.key === DROP_PREVIEW_KEY || e.key === null) update(readStored());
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

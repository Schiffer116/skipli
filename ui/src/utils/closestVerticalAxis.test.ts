import type { ClientRect, DroppableContainer } from "@dnd-kit/core";
import { describe, expect, it } from "vitest";

import { closestVerticalAxis } from "./closestVerticalAxis";

const rect = (left: number, height: number): ClientRect => ({
  left,
  right: left + 320,
  top: 0,
  bottom: height,
  width: 320,
  height,
});

const rects = new Map([
  ["short", rect(0, 100)],
  ["long", rect(336, 2000)],
]);

// The order of the targets with a short card dragged this far right.
const targets = (dragged: number, ids = ["short", "long"]) =>
  closestVerticalAxis({
    active: {} as never,
    collisionRect: rect(dragged, 100),
    droppableRects: rects,
    droppableContainers: ids.map((id) => ({ id }) as DroppableContainer),
    pointerCoordinates: null,
  }).map(({ id }) => id);

describe("closestVerticalAxis", () => {
  it("picks a long card once the dragged card is over halfway to it", () => {
    expect(targets(160)).toEqual(["short", "long"]);
    expect(targets(180)).toEqual(["long", "short"]);
  });

  it("leaves out targets that haven't been measured", () => {
    expect(targets(180, ["short", "unmeasured"])).toEqual(["short"]);
  });
});

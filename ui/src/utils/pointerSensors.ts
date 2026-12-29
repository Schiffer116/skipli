import { MouseSensor, TouchSensor } from "@dnd-kit/core";

// Presses in and around a portaled dialog still bubble through React to the
// draggable that rendered it. Only start from inside the draggable's own
// element. Stopping the events at the dialog instead would keep them from
// the document, where the dialog's scroll lock needs each touch's start.
const fromInside = ({ target, currentTarget }: React.SyntheticEvent) =>
  currentTarget.contains(target as Node);

export class OwnMouseSensor extends MouseSensor {
  static activators = MouseSensor.activators.map((activator) => ({
    ...activator,
    handler: (...args: Parameters<typeof activator.handler>) =>
      fromInside(args[0]) && activator.handler(...args),
  }));
}

export class OwnTouchSensor extends TouchSensor {
  static activators = TouchSensor.activators.map((activator) => ({
    ...activator,
    handler: (...args: Parameters<typeof activator.handler>) =>
      fromInside(args[0]) && activator.handler(...args),
  }));
}

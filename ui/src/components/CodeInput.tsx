import { Fragment, useEffect, useRef, useState } from "react";

import { cn } from "@/lib/utils";

type InputRef = React.RefObject<HTMLInputElement | null>;

type CodeInputProps = Omit<
  React.ComponentProps<"input">,
  "value" | "onChange" | "maxLength" | "className" | "ref"
> & {
  ref: InputRef;
  length: number;
  value: string;
  onValueChange: (value: string) => void;
};

// A one-time code drawn as one box per digit, with a dash halfway. A single
// invisible input lies over the boxes, so pasting, code autofill and screen
// readers work as they do with any text field.
export default function CodeInput({
  ref,
  length,
  value,
  onValueChange,
  ...props
}: CodeInputProps) {
  const container = useRef<HTMLDivElement>(null);

  return (
    <div ref={container} className="relative">
      <Boxes
        inputRef={ref}
        length={length}
        value={value}
        invalid={Boolean(props["aria-invalid"])}
      />
      <input
        {...props}
        ref={ref}
        type="text"
        inputMode="numeric"
        autoComplete="one-time-code"
        className="absolute inset-0 size-full cursor-text text-base opacity-0"
        value={value}
        onChange={(e) =>
          onValueChange(e.target.value.replace(/\D/g, "").slice(0, length))
        }
        // Selects the digit in the clicked box, so typing replaces it.
        onClick={(e) => {
          const boxes = container.current!.querySelectorAll("[data-box]");
          const reached = [...boxes].filter(
            (box) => box.getBoundingClientRect().left <= e.clientX,
          );
          const start = Math.max(0, Math.min(reached.length - 1, value.length));
          e.currentTarget.setSelectionRange(
            start,
            Math.min(start + 1, value.length),
          );
        }}
      />
    </div>
  );
}

// Keeps the selection to itself: drawing the input again on every selection
// change would undo a value that autofill has set but not yet announced.
function Boxes({
  inputRef,
  length,
  value,
  invalid,
}: {
  inputRef: InputRef;
  length: number;
  value: string;
  invalid: boolean;
}) {
  // The selected range while focused; start equals end for a plain caret.
  const [[start, end], setSelection] = useState([-1, -1]);

  useEffect(() => {
    const update = () => {
      const input = inputRef.current;
      setSelection(
        input && document.activeElement === input
          ? [input.selectionStart ?? 0, input.selectionEnd ?? 0]
          : [-1, -1],
      );
    };
    update();
    const events = ["selectionchange", "focusin", "focusout"];
    // React's onSelect misses input.select(), which Verify uses. A field
    // losing focus is still the active element until the event is over.
    const later = () => queueMicrotask(update);
    for (const event of events) document.addEventListener(event, later);
    return () => {
      for (const event of events) document.removeEventListener(event, later);
    };
  }, [inputRef, value]);

  const isActive = (index: number) =>
    start === end
      ? start >= 0 && index === Math.min(start, length - 1)
      : index >= start && index < end;

  return (
    <div aria-hidden className="flex items-center gap-1 sm:gap-2">
      {Array.from({ length }, (_, index) => (
        <Fragment key={index}>
          {index === length / 2 && (
            <span className="h-0.5 w-2 shrink-0 rounded-full bg-muted-foreground sm:w-3" />
          )}
          <div
            data-box
            className={cn(
              "flex h-14 min-w-0 flex-1 items-center justify-center rounded-md border border-input bg-background text-2xl font-semibold tabular-nums transition-[color,box-shadow]",
              invalid && "border-2 border-destructive",
              isActive(index) && "border-ring ring-[3px] ring-ring/50",
            )}
          >
            {value[index]}
          </div>
        </Fragment>
      ))}
    </div>
  );
}

import { useSyncExternalStore } from "react";
import { Toaster as Sonner } from "sonner";

// Toasts match the page: dark while <html> has the dark class.
function subscribe(onChange: () => void) {
  const observer = new MutationObserver(onChange);
  observer.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ["class"],
  });
  return () => observer.disconnect();
}

const isDark = () => document.documentElement.classList.contains("dark");

const Toaster = () => {
  const dark = useSyncExternalStore(subscribe, isDark);

  return (
    <Sonner
      theme={dark ? "dark" : "light"}
      className="toaster group"
      style={
        {
          "--normal-bg": "var(--popover)",
          "--normal-text": "var(--popover-foreground)",
          "--normal-border": "var(--border)",
          fontFamily: "inherit",
        } as React.CSSProperties
      }
    />
  );
};

export { Toaster };

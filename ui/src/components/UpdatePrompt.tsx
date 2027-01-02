import { useRegisterSW } from "virtual:pwa-register/react";
import { toast } from "sonner";

// Offers a new version of the app once it has downloaded, rather than
// reloading on its own, which could lose an open dialog or a half-typed
// task. Left alone, the new version starts the next time the app opens.
export default function UpdatePrompt() {
  const { updateServiceWorker } = useRegisterSW({
    onNeedRefresh: () =>
      toast("A new version of Skipli is available.", {
        id: "update",
        duration: Infinity,
        cancel: { label: "Later", onClick: () => {} },
        action: { label: "Reload", onClick: () => void updateServiceWorker() },
      }),
  });

  return null;
}

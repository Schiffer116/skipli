import { useEffect, useState } from "react";

// Longer than the cards' glide in the masonry layout.
const SETTLE_MS = 300;

// The order to render absolutely positioned items in. Moving an element in
// the document ends its CSS transition, so a card moved there on a swap
// would jump instead of gliding. This keeps the previous order while held
// and until the glide is over, then catches up so that keyboard and screen
// reader order match what is shown. Items it hasn't seen yet go last.
export function useSettledOrder(ids: string[], held: boolean) {
  const order = ids.join();
  const [settled, setSettled] = useState(order);

  useEffect(() => {
    if (held || order === settled) return;
    const timer = setTimeout(() => setSettled(order), SETTLE_MS);
    return () => clearTimeout(timer);
  }, [held, order, settled]);

  const known = settled.split(",");
  const rank = (id: string) => {
    const index = known.indexOf(id);
    return index === -1 ? known.length : index;
  };
  return [...ids].sort((a, b) => rank(a) - rank(b));
}

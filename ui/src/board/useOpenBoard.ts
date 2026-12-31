import { useEffect, useState, useSyncExternalStore } from "react";

import { hasCopy, loadBoard } from "@/offline/copy";
import { sessionSignal } from "@/offline/session";
import { useMe } from "@/pages/Boards/favorites";
import type { CardType } from "@/pages/Boards/Board/Card";

import { openBoard } from "./board";
import { fetchBoard, isGone, type FetchedBoard } from "./fetch";

// The open board's cards and the way to change them, for as long as the
// board stays open. Each time its socket opens, the whole board loads again
// (once no longer held, during a drag): the cards show here, and the rest is
// passed to onFresh, or "gone" when the board was deleted or is no longer
// this person's.
export default function useOpenBoard(
  boardId: string,
  {
    cards: loaded,
    held,
    onFresh,
    fetchedAt,
  }: {
    cards: CardType[];
    held: boolean;
    onFresh: (board: FetchedBoard | "gone") => void;
    // When cards were read from the server, if they were.
    fetchedAt?: number;
  },
) {
  const userId = useMe().id;
  const [board] = useState(() =>
    openBoard(
      userId,
      boardId,
      loaded,
      async () => {
        const session = sessionSignal();
        try {
          const fresh = await fetchBoard(userId, boardId);
          onFresh(fresh);
          return fresh.cards;
        } catch (error) {
          // A board that's gone has left the Offline copy; signing out
          // leaves no copy at all. Without one, the answer has to tell.
          const gone = hasCopy(userId)
            ? !(await loadBoard(userId, boardId))
            : isGone(error);
          if (gone && !session.aborted) onFresh("gone");
          throw error;
        }
      },
      fetchedAt,
    ),
  );
  useEffect(() => board.start(), [board]);
  useEffect(() => board.hold(held), [board, held]);
  const cards = useSyncExternalStore(board.subscribe, board.cards);
  return { cards, make: board.make };
}

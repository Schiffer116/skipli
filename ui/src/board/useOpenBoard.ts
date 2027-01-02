import { useEffect, useState, useSyncExternalStore } from "react";

import { sessionSignal } from "@/offline/session";
import { useMe } from "@/pages/Boards/favorites";
import type { CardType } from "@/pages/Boards/Board/Card";
import { ANSWER_LIMIT } from "@/utils/apiFetch";

import { openBoard } from "./board";
import { fetchBoard, isGone, type FetchedBoard } from "./fetch";

// The open board's cards and the way to change them, for as long as the
// board stays open. Each time its socket opens, or a teammate renames the board,
// the whole board loads again (once no longer held, during a drag): the cards show here, and the rest is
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
      async (signal) => {
        const session = sessionSignal();
        try {
          const fresh = await fetchBoard(userId, boardId, {
            signal,
            answerWithin: ANSWER_LIMIT,
          });
          signal.throwIfAborted();
          onFresh(fresh);
          return fresh.cards;
        } catch (error) {
          if (!session.aborted && isGone(error)) onFresh("gone");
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

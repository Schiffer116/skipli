import { useEffect, useState } from "react";
import { useLoaderData, useRevalidator } from "react-router";

import { fields } from "@/offline/changes";
import { loadPending, updateBoard } from "@/offline/copy";
import { useMe } from "@/pages/Boards/favorites";
import type { BoardViewData } from "@/pages/Boards/loaders";
import { socket, type BoardDetail } from "@/utils/socket";

import type { FetchedBoard } from "./fetch";

// What a teammate changed, with this person's own renames that still wait to be
// sent on top: those reach the server later, and win there.
async function withWaitingRenames(
  userId: string,
  boardId: string,
  changed: BoardDetail,
): Promise<BoardDetail> {
  const pending = await loadPending(userId);
  return pending.reduce(
    (detail, { change }) =>
      change.type === "updateBoard" && change.boardId === boardId
        ? { ...detail, ...fields(change) }
        : detail,
    changed,
  );
}

// The open board as loaded, or as the server has it once it loads again
// (onFresh), with what teammates change of its header since. That doesn't load
// the page again, which would close what this person has open on the board and
// lose what they are typing. A board that turns out to be gone does load again, to
// say so.
export default function useFreshBoard() {
  const loaded = useLoaderData<BoardViewData>();
  const { revalidate } = useRevalidator();
  const userId = useMe().id;
  const [fresh, setFresh] = useState<{
    loaded: BoardViewData;
    board: BoardViewData;
  } | null>(null);

  const onFresh = (board: FetchedBoard | "gone") => {
    if (board === "gone") {
      void revalidate();
      return;
    }
    setFresh({ loaded, board });
    // Loading it has saved the board, but not its name in the list.
    const { name, description } = board;
    void updateBoard(userId, board.id, { name, description });
  };
  // Loading the page again starts over from what it loaded.
  const board = fresh?.loaded === loaded ? fresh.board : loaded;

  useEffect(
    () =>
      socket.onUpdated((boardId, changed) => {
        if (boardId !== loaded.id) return;
        void (async () => {
          const shown = await withWaitingRenames(userId, boardId, changed);
          setFresh((fresh) => ({
            loaded,
            board: {
              ...(fresh?.loaded === loaded ? fresh.board : loaded),
              ...shown,
            },
          }));
          await updateBoard(userId, boardId, shown);
        })();
      }),
    [loaded, userId],
  );
  return { board, onFresh };
}

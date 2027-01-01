import { useEffect, useState } from "react";
import { useLoaderData, useRevalidator } from "react-router";

import { updateBoard } from "@/offline/copy";
import { useMe } from "@/pages/Boards/favorites";
import type { BoardViewData } from "@/pages/Boards/loaders";
import { socket } from "@/utils/socket";

import type { FetchedBoard } from "./fetch";

// The open board as loaded, or as the server has it once it loads again
// (onFresh), with what teammates change of its header since. That doesn't load
// the page again, which would close what this person has open on the board, and
// lose what they are typing. A board that turns out to be gone loads again, to say so.
export default function useFreshBoard() {
  const loaded = useLoaderData<BoardViewData>();
  const { revalidate } = useRevalidator();
  const [fresh, setFresh] = useState<{
    loaded: BoardViewData;
    board: BoardViewData;
  } | null>(null);

  const onFresh = (board: FetchedBoard | "gone") => {
    if (board === "gone") void revalidate();
    else setFresh({ loaded, board });
  };
  // Loading the page again starts over from what it loaded.
  const board = fresh?.loaded === loaded ? fresh.board : loaded;

  const userId = useMe().id;
  useEffect(
    () =>
      socket.onUpdated((boardId, changed) => {
        if (boardId !== loaded.id) return;
        setFresh((fresh) => ({
          loaded,
          board: {
            ...(fresh?.loaded === loaded ? fresh.board : loaded),
            ...changed,
          },
        }));
        void updateBoard(userId, boardId, changed);
      }),
    [loaded, userId],
  );
  return { board, onFresh };
}

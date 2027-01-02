import {
  forgetBoard,
  loadPending,
  saveBoard,
  withChange,
  type SavedBoard,
} from "@/offline/copy";
import { apiFetch } from "@/utils/apiFetch";
import { throwIfNotOk } from "@/utils/throwIfNotOk";

// A board as GET /api/boards/{id} answers it: all of it, in one request.
export type FetchedBoard = Omit<SavedBoard, "savedAt">;

// Whether loading a board failed because it was deleted, or is no longer this
// person's (see throwIfNotOk).
export const isGone = (error: unknown) => {
  const { status } = (error as { init?: ResponseInit | null }).init ?? {};
  return status === 403 || status === 404;
};

// Reads a whole board from the server in one request, lays this person's
// Pending changes to it on top (the server doesn't have those yet), and
// keeps the result in the Offline copy. A board that's gone, or no longer
// theirs, leaves the Offline copy; that answer, like any other failure, is
// thrown as loaders throw it. One that is no longer wanted once it arrives, as a
// later one was asked for, is neither kept nor returned (signal).
export async function fetchBoard(
  userId: string,
  boardId: string,
  {
    signal,
    answerWithin,
  }: { signal?: AbortSignal; answerWithin?: number } = {},
): Promise<FetchedBoard> {
  const res = await apiFetch(`/api/boards/${encodeURIComponent(boardId)}`, {
    owner: userId,
    answerWithin,
  });
  if (res.status === 403 || res.status === 404) {
    await forgetBoard(userId, boardId);
  }
  throwIfNotOk(res, "board");
  const fetched: FetchedBoard = await res.json();

  const pending = await loadPending(userId);
  const board = pending.reduce(
    (board, { change }) => withChange(board, change),
    fetched,
  );
  signal?.throwIfAborted();
  // The device may be full. The board was loaded all the same.
  await saveBoard(userId, board).catch(() => {});
  return board;
}

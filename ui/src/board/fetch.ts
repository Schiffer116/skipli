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

// Whether fetchBoard failed because the board is gone, or no longer theirs.
export const isGone = (error: unknown) =>
  [403, 404].includes(
    (error as { init?: ResponseInit } | null)?.init?.status ?? 0,
  );

// Reads a whole board from the server in one request, lays this person's
// Pending changes to it on top (the server doesn't have those yet), and
// keeps the result in the Offline copy. A board that's gone, or no longer
// theirs, leaves the Offline copy; that answer, like any other failure, is
// thrown as loaders throw it.
export async function fetchBoard(
  userId: string,
  boardId: string,
): Promise<FetchedBoard> {
  const res = await apiFetch(`/api/boards/${encodeURIComponent(boardId)}`);
  if (res.status === 403 || res.status === 404) {
    await forgetBoard(userId, boardId);
  }
  throwIfNotOk(res);
  const fetched: FetchedBoard = await res.json();

  const pending = await loadPending(userId);
  const board = pending.reduce(
    (board, { change }) => withChange(board, change),
    fetched,
  );
  await saveBoard(userId, board);
  return board;
}

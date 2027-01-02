import { forgetBoard } from "@/offline/copy";
import { pending } from "@/offline/pending";
import type { Member } from "@/pages/Boards/loaders";
import { apiFetch } from "@/utils/apiFetch";

// Someone just invited is listed with their address as id, until the board loads
// again.
export const isJustInvited = ({ id, email }: Member) => id === email;

const requestRemoval = (userId: string, boardId: string, memberId: string) =>
  apiFetch(
    `/api/boards/${encodeURIComponent(boardId)}/members/${encodeURIComponent(memberId)}`,
    { owner: userId, method: "DELETE" },
  );

// Removes someone else from a board, as its owner. Resolves to whether the
// server has done so; if not, it can be tried again.
export async function removeMember(
  userId: string,
  boardId: string,
  memberId: string,
) {
  try {
    return (await requestRemoval(userId, boardId, memberId)).ok;
  } catch {
    return false;
  }
}

// The boards this tab is leaving: that they're gone is no news to it.
const leaving = new Set<string>();
export const isLeaving = (boardId: string) => leaving.has(boardId);

// Leaves a board, then its page with leavePage. Resolves to whether that was
// done; if not, it can be tried again.
export async function leaveBoard(
  userId: string,
  boardId: string,
  leavePage: () => void | Promise<void>,
) {
  leaving.add(boardId);
  try {
    // What was changed just before is still accepted.
    await pending().settled();
    const res = await requestRemoval(userId, boardId, userId);
    // A board deleted meanwhile has been left too.
    if (!res.ok && res.status !== 404) return false;
    await forgetBoard(userId, boardId).catch(() => {});
    await leavePage();
    return true;
  } catch {
    return false;
  } finally {
    leaving.delete(boardId);
  }
}

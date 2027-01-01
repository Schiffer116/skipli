import { isBoardChange, type BoardChange } from "@/offline/changes";
import { loadPending, updateBoard } from "@/offline/copy";
import { GUEST } from "@/offline/guest";
import { onDropped, pending } from "@/offline/pending";
import type { CardType } from "@/pages/Boards/Board/Card";
import { createRetry } from "@/utils/retry";
import { socket } from "@/utils/socket";

import { apply } from "./apply";
import { isGone } from "./fetch";

export type OpenBoard = {
  cards: () => CardType[];
  subscribe: (listener: () => void) => () => void;
  make: (change: BoardChange) => Promise<void>;
  // Goes live: opens the board's socket, which brings teammates' changes in.
  start: () => () => void;
  // While held (during a drag), the server's board waits, and shows once
  // let go.
  hold: (held: boolean) => void;
};

// A refetch is started again at once when a change was made while it was
// loading, up to this many times.
const REFETCHES = 3;

// The open board's cards, and the one way to change them. A Board change
// shows on screen first, then goes to the server over HTTP (or waits as a
// Pending change), which broadcasts it to teammates once it accepts it.
// Teammates' changes come in over the board's socket, and the whole board
// is fetched again with reload whenever that socket opens, to catch up on
// anything saved while it wasn't, when a teammate renames it, or when one of this person's changes to
// it was dropped. What's on screen is kept in the Offline copy too.
export function openBoard(
  userId: string,
  boardId: string,
  loaded: CardType[],
  // The signal aborts once another reload has begun: this one is out of date.
  reload: (signal: AbortSignal) => Promise<CardType[]>,
  // When loaded was read from the server (performance.now()), if it was.
  fetchedAt?: number,
): OpenBoard {
  let cards = loaded;
  const listeners = new Set<() => void>();

  // Counts what has been shown, so a reload can tell the board changed under it.
  let shown = 0;

  // Saves are batched while changes come quickly, and the last one is
  // never lost when the board closes.
  let unsaved = false;
  let saveTimer: ReturnType<typeof setTimeout> | undefined;
  const save = () => {
    clearTimeout(saveTimer);
    if (!unsaved) return;
    unsaved = false;
    void updateBoard(userId, boardId, { cards });
  };

  const set = (next: CardType[]) => {
    cards = next;
    shown++;
    unsaved = true;
    clearTimeout(saveTimer);
    saveTimer = setTimeout(save, 300);
    listeners.forEach((listener) => listener());
  };

  const show = (change: BoardChange) => {
    const next = apply(cards, change);
    if (next !== cards) set(next);
  };

  const receive = (change: BoardChange) => {
    if (change.boardId === boardId) show(change);
  };

  let live = false;
  let held = false;
  let letGo: (() => void) | null = null;

  // Replaces the cards with the server's, with this device's Pending
  // changes laid on top. Waits for the changes made so far to reach the
  // server first, and starts over if more are made while it loads. Until it
  // has loaded, the board lacks what was missed but looks live, so a failure
  // is tried again.
  let catchUps = 0;
  let superseded = new AbortController();
  const catchUp = async () => {
    const number = ++catchUps;
    superseded.abort();
    superseded = new AbortController();
    const { signal } = superseded;
    retry.began();
    for (let attempt = 0; attempt < REFETCHES && live; attempt++) {
      await pending().settled();
      if (signal.aborted) return;
      const before = shown;
      let fresh: CardType[];
      try {
        fresh = await reload(signal);
      } catch (error) {
        // A later one is under way, or the board was closed.
        if (!live || number !== catchUps) return;
        if (error instanceof Response) {
          retry.onceBack(); // Signed out, or someone else is signed in.
        } else if (isGone(error)) {
          retry.settled();
        } else {
          retry.later();
        }
        return;
      }
      // Only those to its cards: a rename of the board can wait too.
      const waiting = (await loadPending(userId))
        .map(({ change }) => change)
        .filter(isBoardChange)
        .filter((change) => change.boardId === boardId);
      if (held) await new Promise<void>((resolve) => (letGo = resolve));
      if (!live || shown !== before) continue;
      const next = waiting.reduce(apply, fresh);
      // Most often the board on screen was already up to date.
      if (JSON.stringify(next) !== JSON.stringify(cards)) set(next);
      if (number === catchUps) {
        retry.settled();
        retry.afresh();
      }
      return;
    }
    // Changes came faster than the board loaded.
    if (live && number === catchUps) retry.later();
  };

  const retry = createRetry(() => {
    // While the socket is closed, its opening will load the board.
    if (socket.openedAt(boardId) === undefined) retry.settled();
    else void catchUp();
  });

  return {
    cards: () => cards,

    subscribe(listener) {
      listeners.add(listener);
      return () => void listeners.delete(listener);
    },

    async make(change) {
      show(change);
      await pending().make(change);
    },

    hold(hold) {
      held = hold;
      if (held) return;
      letGo?.();
      letGo = null;
    },

    start() {
      live = true;
      // A guest's board is only ever on this device: there's no socket to
      // open and nothing to catch up on.
      if (userId === GUEST.id) {
        return () => {
          live = false;
          save();
        };
      }
      const leave = socket.join(boardId, userId);
      const stopReceiving = socket.onChange(receive);
      const stopCatchingUp = socket.onOpen((opened) => {
        if (opened === boardId) void catchUp();
      });
      // What changed shows already (useFreshBoard). Loading the board settles
      // what the name is when that crossed a load, or another rename.
      const stopUpdated = socket.onUpdated((updated) => {
        if (updated === boardId) void catchUp();
      });
      const stopDropped = onDropped((change) => {
        if ("boardId" in change && change.boardId === boardId) void catchUp();
      });
      // A socket opened ahead of the board (joinEarly) is already open, so
      // it won't say so again. If it opened before loaded was read, it has
      // carried every change saved since, and nothing was missed.
      const early = socket.takeEarly(boardId);
      early?.forEach(receive);
      const openedAt = socket.openedAt(boardId);
      const missedNothing =
        early !== null &&
        openedAt !== undefined &&
        fetchedAt !== undefined &&
        openedAt <= fetchedAt;
      if (openedAt !== undefined && !missedNothing) void catchUp();
      return () => {
        live = false;
        retry.settled();
        letGo?.();
        stopDropped();
        stopUpdated();
        stopCatchingUp();
        stopReceiving();
        leave();
        save();
      };
    },
  };
}

import {
  deleteDB,
  openDB,
  type DBSchema,
  type IDBPDatabase,
  type IDBPTransaction,
} from "idb";

import { apply } from "@/board/apply";
import type { CardType } from "@/pages/Boards/Board/Card";
import type { Me, Member } from "@/pages/Boards/loaders";

import {
  applyToList,
  fields,
  isBoardChange,
  type BoardList,
  type Change,
} from "./changes";
import { newId } from "./ids";
import { SIGN_OUTS_KEY } from "./session";
import type { PendingStore } from "./pending";

// The Offline copy: what one person's boards looked like when last seen
// on this device, plus their Pending changes. Each person
// gets a database of their own, so someone else signing in here never sees
// it, and signing out deletes just that one.

export type SavedBoard = {
  id: string;
  name: string;
  description: string;
  owner: string;
  members: Member[];
  cards: CardType[];
  savedAt: number;
  // A change to it was dropped, so it may show what the server never
  // had: online, it loads from the server next time it's opened.
  outOfDate?: true;
};

export type SavedList = BoardList & { savedAt: number; outOfDate?: true };

// id is the change id every attempt to send it carries (X-Change-Id).
export type PendingChange = {
  seq: number;
  id: string;
  change: Change;
  at: number;
};

interface Schema extends DBSchema {
  meta: { key: "me" | "list"; value: Me | SavedList };
  boards: { key: string; value: SavedBoard };
  pending: { key: number; value: PendingChange };
}

type Database = IDBPDatabase<Schema>;

// The copies this tab has open. A copy is opened when a session starts and
// stays open until it's deleted, here or in another tab. Everything below
// works on an open one only and never opens it again, so whatever arrives
// after signing out can't bring the copy back.
const databases = new Map<string, Promise<Database | null | undefined>>();

const nameFor = (userId: string) => `skipli-offline-${userId}`;

const deletedListeners = new Set<() => void>();

// Calls back when a copy open in this tab was deleted from outside it:
// another tab signed out, or moved a guest's boards into an account.
export function onDeletedElsewhere(listener: () => void) {
  deletedListeners.add(listener);
  return () => void deletedListeners.delete(listener);
}

// How long to wait for the browser. It opens or deletes a copy only once an
// earlier deletion is done, and that waits for every tab to close the copy,
// which a frozen one doesn't.
const WAIT_LIMIT = 3_000;

// Resolves to undefined if work isn't done in time. It goes on regardless.
async function limited<T>(work: Promise<T>): Promise<T | undefined> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const limit = new Promise<undefined>((resolve) => {
    timer = setTimeout(() => resolve(undefined), WAIT_LIMIT);
  });
  try {
    return await Promise.race([work, limit]);
  } finally {
    clearTimeout(timer);
  }
}

// Opens the copy, or resolves to null when there is none and create is
// false, or to undefined when it can't be opened in time.
async function connect(userId: string, create: boolean) {
  let givenUp = false;
  let missing = false;
  let db: Database | undefined;
  let blocked = false;
  // Leaves a copy opened since alone.
  const forget = () => {
    if (databases.get(userId) === connection) databases.delete(userId);
  };
  const opening = openDB<Schema>(nameFor(userId), 3, {
    async upgrade(db, oldVersion, _, tx) {
      if (oldVersion < 1) {
        if (!create || givenUp) {
          missing = true;
          // Aborted, the database is never made.
          tx.done.catch(() => {});
          tx.abort();
          return;
        }
        db.createObjectStore("meta");
        db.createObjectStore("boards", { keyPath: "id" });
        db.createObjectStore("pending", {
          keyPath: "seq",
          autoIncrement: true,
        });
        return;
      }
      // Version 1 kept refused changes for a review that never came, and
      // gave pending ones no change id.
      if (oldVersion < 2) {
        db.deleteObjectStore("rejected" as never);
        await tx.objectStore("meta").delete("rejectedSeen" as never);
        let cursor = await tx.objectStore("pending").openCursor();
        while (cursor) {
          await cursor.update({ ...cursor.value, id: newId() });
          cursor = await cursor.continue();
        }
      }
      // Version 2's clean ups deleted whatever was done on the server when
      // they arrived; one now names the tasks it deletes. Which tasks an
      // old one saw is lost, so it is discarded.
      if (oldVersion < 3) {
        let cursor = await tx.objectStore("pending").openCursor();
        while (cursor) {
          const { change } = cursor.value;
          if (change.type === "cleanUp" && !change.taskIds) {
            await cursor.delete();
          }
          cursor = await cursor.continue();
        }
      }
    },
    // Another tab is deleting this copy, or a newer version of the app is
    // upgrading it: let it.
    blocking(_, newVersion) {
      blocked = true;
      db?.close();
      if (databases.get(userId) !== connection) return;
      forget();
      if (newVersion === null) {
        deletedListeners.forEach((listener) => listener());
      }
    },
    // The browser closed it, as when the site's data is cleared.
    terminated() {
      if (databases.get(userId) !== connection) return;
      forget();
      deletedListeners.forEach((listener) => listener());
    },
  }).then(
    (opened) => {
      db = opened;
      if (blocked || givenUp) db.close();
      return db;
    },
    (error) => {
      forget();
      if (missing) return null;
      throw error;
    },
  );
  const connection: Promise<Database | null | undefined> = limited(
    opening,
  ).then((db) => {
    if (db === undefined) {
      givenUp = true;
      forget();
    }
    return db;
  });
  databases.set(userId, connection);
  return connection;
}

// Opens this person's copy as their session starts, making it if this
// device has none. Only signing in, or starting as a guest, makes one.
// Resolves to false if it can't be opened now.
export async function createCopy(userId: string) {
  if (withoutCopy.has(userId)) return false;
  if (await databases.get(userId)) return true;
  return (await connect(userId, true)) !== undefined;
}

// Opens this person's copy if this device has one. Resolves to false if it
// can't be opened now, so whether there is one isn't known.
export async function openCopy(userId: string) {
  if (await databases.get(userId)) return true;
  return (await connect(userId, false)) !== undefined;
}

// The Pending changes of people whose copy couldn't be opened as their
// session started. Until this tab loads again they go without one: boards
// come from the server only, and changes wait here to be sent.
const withoutCopy = new Map<string, PendingChange[]>();
let lastSeq = 0;

export const hasCopy = (userId: string) => !withoutCopy.has(userId);

export function goWithoutCopy(userId: string) {
  if (withoutCopy.has(userId)) return;
  if (withoutCopy.size === 0) {
    window.addEventListener("beforeunload", keepTabOpen);
    // No copy tells this tab that another one signed out.
    window.addEventListener("storage", endedElsewhere);
  }
  withoutCopy.set(userId, []);
}

function returnToCopy(userId: string) {
  if (!withoutCopy.delete(userId) || withoutCopy.size > 0) return;
  window.removeEventListener("beforeunload", keepTabOpen);
  window.removeEventListener("storage", endedElsewhere);
}

// Has the browser ask before closing the tab loses changes not sent yet.
function keepTabOpen(event: BeforeUnloadEvent) {
  if ([...withoutCopy.values()].some((changes) => changes.length > 0)) {
    event.preventDefault();
  }
}

function endedElsewhere({ key }: StorageEvent) {
  if (key !== SIGN_OUTS_KEY) return;
  [...withoutCopy.keys()].forEach(returnToCopy);
  deletedListeners.forEach((listener) => listener());
}

const opened = async (userId: string) => (await databases.get(userId)) ?? null;

// For a change being kept, which must not be lost without a word.
async function required(userId: string) {
  const db = await opened(userId);
  if (!db) throw new Error("There is no Offline copy to keep this in");
  return db;
}

// Deletes the copy, leaving it to the browser if that takes too long. So a
// frozen tab doesn't keep what was in it, it's emptied first.
export async function deleteCopy(userId: string) {
  await limited(emptyAndDelete(userId));
}

async function emptyAndDelete(userId: string) {
  // One that couldn't be opened is being deleted already.
  const connection = hasCopy(userId)
    ? (databases.get(userId) ?? connect(userId, false))
    : null;
  databases.delete(userId);
  returnToCopy(userId);
  const db = await connection?.catch(() => null);
  if (db) empty(db);
  // Asked for without waiting for the copy to be empty: the browser does
  // that first, and a copy opened from here on is a new one, which this
  // can't delete however late it's done.
  await deleteDB(nameFor(userId));
}

function empty(db: Database) {
  const stores = ["meta", "boards", "pending"] as const;
  const tx = db.transaction(stores, "readwrite");
  void Promise.all([
    ...stores.map((store) => tx.objectStore(store).clear()),
    tx.done,
  ]).catch(() => {});
  db.close();
}

export async function loadMe(userId: string) {
  return (await (await opened(userId))?.get("meta", "me")) as Me | undefined;
}

export async function saveMe(me: Me) {
  await (await opened(me.id))?.put("meta", me, "me");
}

export async function loadList(userId: string) {
  return (await (await opened(userId))?.get("meta", "list")) as
    SavedList | undefined;
}

export async function saveList(userId: string, list: BoardList) {
  const db = await opened(userId);
  if (!db) return;
  const tx = db.transaction(["meta", "boards"], "readwrite");
  await tx.objectStore("meta").put({ ...list, savedAt: Date.now() }, "list");

  // A board missing from the list was deleted, or this person lost access
  // to it: it leaves the offline copy too.
  const listed = new Set(
    [...list.boards, ...list.teamBoards].map((board) => board.id),
  );
  for (const id of await tx.objectStore("boards").getAllKeys()) {
    if (!listed.has(id)) await tx.objectStore("boards").delete(id);
  }
  await tx.done;
}

export async function loadBoard(userId: string, boardId: string) {
  return (await opened(userId))?.get("boards", boardId);
}

export async function loadBoards(userId: string) {
  return (await (await opened(userId))?.getAll("boards")) ?? [];
}

export async function saveBoard(
  userId: string,
  board: Omit<SavedBoard, "savedAt">,
) {
  const db = await opened(userId);
  await db?.put("boards", { ...board, savedAt: Date.now() });
}

// Updates part of a saved board, if this device has it.
export async function updateBoard(
  userId: string,
  boardId: string,
  update: Partial<Omit<SavedBoard, "id" | "savedAt">>,
) {
  const db = await opened(userId);
  if (!db) return;
  const tx = db.transaction("boards", "readwrite");
  const board = await tx.store.get(boardId);
  if (board) await tx.store.put({ ...board, ...update, savedAt: Date.now() });
  await tx.done;
}

export async function forgetBoard(userId: string, boardId: string) {
  await (await opened(userId))?.delete("boards", boardId);
}

// A board with a change laid on top: a Board change to its cards, or a
// rename of it.
export function withChange<B extends Omit<SavedBoard, "savedAt">>(
  board: B,
  change: Change,
): B {
  if (!("boardId" in change) || change.boardId !== board.id) return board;
  if (isBoardChange(change)) {
    return { ...board, cards: apply(board.cards, change) };
  }
  if (change.type === "updateBoard") {
    return { ...board, ...fields(change) };
  }
  return board;
}

export async function loadPending(userId: string) {
  const unkept = withoutCopy.get(userId);
  if (unkept) return [...unkept];
  return (await (await opened(userId))?.getAll("pending")) ?? [];
}

type QueueTransaction = IDBPTransaction<
  Schema,
  ("pending" | "meta" | "boards")[],
  "readwrite"
>;

// Keeps a change and shows it in the Offline copy, within tx.
async function queueIn(
  tx: QueueTransaction,
  me: Me,
  change: Change,
  id: string,
) {
  const meta = tx.objectStore("meta");
  const boards = tx.objectStore("boards");
  await tx.objectStore("pending").add({
    id,
    change,
    at: Date.now(),
  } as PendingChange);

  const list = (await meta.get("list")) as SavedList | undefined;
  if (list) {
    await meta.put({ ...list, ...applyToList(list, change, me.id) }, "list");
  }
  if (change.type === "createBoard") {
    await boards.put({
      id: change.boardId,
      name: change.name,
      description: change.description,
      owner: me.id,
      members: [me],
      cards: [],
      savedAt: Date.now(),
    });
  } else if (change.type === "deleteBoard") {
    await boards.delete(change.boardId);
  } else if ("boardId" in change) {
    const board = await boards.get(change.boardId);
    if (board) await boards.put(withChange(board, change));
  }
}

const queueTransaction = async (userId: string) =>
  (await required(userId)).transaction(
    ["pending", "meta", "boards"],
    "readwrite",
  );

// Queues changes made elsewhere (a guest's, moving into this person's
// account) as this person's Pending changes, all or none, in order. One
// already queued under the same id is skipped, so doing it twice queues
// each once.
export async function queueAll(
  me: Me,
  changes: { id: string; change: Change }[],
) {
  const tx = await queueTransaction(me.id);
  const queued = new Set(
    (await tx.objectStore("pending").getAll()).map(({ id }) => id),
  );
  for (const { id, change } of changes) {
    if (!queued.has(id)) await queueIn(tx, me, change, id);
  }
  await tx.done;
}

function removeUnkept(userId: string, seq: number) {
  const unkept = withoutCopy.get(userId);
  if (!unkept) return false;
  withoutCopy.set(
    userId,
    unkept.filter((change) => change.seq !== seq),
  );
  return true;
}

// Where one person's Pending changes are kept.
export function pendingStore(me: Me): PendingStore {
  return {
    // Keeps a change and shows it in the Offline copy, both or neither.
    async queue(change, id) {
      const unkept = withoutCopy.get(me.id);
      if (unkept) {
        unkept.push({ seq: ++lastSeq, id, change, at: Date.now() });
        return;
      }
      const tx = await queueTransaction(me.id);
      await queueIn(tx, me, change, id);
      await tx.done;
    },

    all: () => loadPending(me.id),

    async remove(seq) {
      if (removeUnkept(me.id, seq)) return;
      await (await opened(me.id))?.delete("pending", seq);
    },

    // Discards a change, and marks what it touched as out of date.
    async drop({ seq, change }) {
      if (removeUnkept(me.id, seq)) return;
      const db = await opened(me.id);
      if (!db) return;
      const tx = db.transaction(["pending", "meta", "boards"], "readwrite");
      await tx.objectStore("pending").delete(seq);
      if (!isBoardChange(change)) {
        const meta = tx.objectStore("meta");
        const list = (await meta.get("list")) as SavedList | undefined;
        if (list) await meta.put({ ...list, outOfDate: true }, "list");
      }
      if ("boardId" in change) {
        const boards = tx.objectStore("boards");
        const board = await boards.get(change.boardId);
        if (board) await boards.put({ ...board, outOfDate: true });
      }
      await tx.done;
    },
  };
}

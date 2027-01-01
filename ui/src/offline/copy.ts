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
import {
  copyNumber,
  oldCopies,
  renameCopy,
  setOldCopy,
  signOuts,
} from "./session";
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

type SavedList = BoardList & { savedAt: number; outOfDate?: true };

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
const databases = new Map<string, Promise<Database | null>>();

// Numbered from the second one on: see deleteCopy.
function nameFor(userId: string) {
  const number = copyNumber(userId);
  return `skipli-offline-${userId}${number > 0 ? `-${number}` : ""}`;
}

const deletedListeners = new Set<() => void>();

// Calls back when a copy open in this tab was deleted from outside it:
// another tab signed out, or moved a guest's boards into an account.
export function onDeletedElsewhere(listener: () => void) {
  deletedListeners.add(listener);
  return () => void deletedListeners.delete(listener);
}

// Opens the copy, or resolves to null when there is none and create is false.
async function connect(userId: string, create: boolean) {
  let missing = false;
  let db: Database | undefined;
  let blocked = false;
  // Leaves a copy opened since alone.
  const forget = () => {
    if (databases.get(userId) === connection) databases.delete(userId);
  };
  const connection: Promise<Database | null> = openDB<Schema>(
    nameFor(userId),
    3,
    {
      async upgrade(db, oldVersion, _, tx) {
        if (oldVersion < 1) {
          if (!create) {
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
    },
  ).then(
    (opened) => {
      db = opened;
      if (blocked) db.close();
      return db;
    },
    (error) => {
      forget();
      if (missing) return null;
      throw error;
    },
  );
  databases.set(userId, connection);
  return connection;
}

// Opens this person's copy as their session starts, making it if this
// device has none. Only signing in, or starting as a guest, makes one.
export const createCopy = (userId: string) => openCurrent(userId, true);

// Opens this person's copy if this device has one.
export const openCopy = (userId: string) => openCurrent(userId, false);

async function openCurrent(userId: string, create: boolean) {
  if (await databases.get(userId)) return;
  const before = signOuts();
  for (;;) {
    const connection = connect(userId, create);
    const mine = databases.get(userId);
    const db = await connection;
    if (!db || db.name === nameFor(userId)) return;
    // Another tab's sign-out gave the copy a new name while this one waited
    // for the old. If this tab signed out, its copy is no longer listed.
    if (databases.get(userId) !== mine) return;
    databases.delete(userId);
    db.close();
    void deleteDB(db.name);
    // Only a later session makes the new one.
    if (signOuts() !== before) create = false;
  }
}

const opened = async (userId: string) => (await databases.get(userId)) ?? null;

// For a change being kept, which must not be lost without a word.
async function required(userId: string) {
  const db = await opened(userId);
  if (!db) throw new Error("There is no Offline copy to keep this in");
  return db;
}

const DELETE_LIMIT = 3_000;

// The browser deletes the copy only once every tab has closed it, which a
// frozen one doesn't. So this empties it first, and leaves the rest to the
// browser if that takes too long. Until that's done the browser opens no copy
// of the same name, so the person's next one gets another.
export async function deleteCopy(userId: string) {
  const name = nameFor(userId);
  let timer: ReturnType<typeof setTimeout> | undefined;
  const limit = new Promise<void>((resolve) => {
    const rename = () => {
      setOldCopy(name, userId);
      // Another tab may have renamed it already.
      if (nameFor(userId) === name) renameCopy(userId);
      resolve();
    };
    // In a tab that was frozen itself, the deletion may be done long since:
    // it gets a moment to hear so.
    timer = setTimeout(() => {
      timer = setTimeout(rename, 100);
    }, DELETE_LIMIT);
  });
  await Promise.race([emptyAndDelete(userId, name), limit]);
  clearTimeout(timer);
}

// Deletes the copies whose deletion wasn't done when the app was last open.
export async function deleteOldCopies() {
  await Promise.all(
    oldCopies().map(async ({ name, userId }) => {
      // Never renamed (storage was full): still the one in use.
      if (nameFor(userId) === name) return setOldCopy(name, null);
      const db = await openDB<Schema>(name).catch(() => null);
      await emptyAndClose(db);
      await deleteDB(name);
      setOldCopy(name, null);
    }),
  );
}

async function emptyAndDelete(userId: string, name: string) {
  const connection = databases.get(userId) ?? connect(userId, false);
  databases.delete(userId);
  await emptyAndClose(await connection.catch(() => null));
  await deleteDB(name);
  setOldCopy(name, null);
}

async function emptyAndClose(db: Database | null) {
  const stores = [...(db?.objectStoreNames ?? [])];
  if (db && stores.length > 0) {
    const tx = db.transaction(stores, "readwrite");
    await Promise.all([
      ...stores.map((store) => tx.objectStore(store).clear()),
      tx.done,
    ]).catch(() => {});
  }
  db?.close();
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

// An earlier version could save a board without its cards, when the board
// loaded while a rename or favorite of it waited. That counts as no copy, so
// the board comes from the server again, which saves it whole.
const isWhole = (board: SavedBoard | undefined): board is SavedBoard =>
  Array.isArray(board?.cards);

export async function loadBoard(userId: string, boardId: string) {
  const board = await (await opened(userId))?.get("boards", boardId);
  return isWhole(board) ? board : undefined;
}

export async function loadBoards(userId: string) {
  return ((await (await opened(userId))?.getAll("boards")) ?? []).filter(
    isWhole,
  );
}

export async function saveBoard(
  userId: string,
  board: Omit<SavedBoard, "savedAt">,
) {
  const db = await opened(userId);
  await db?.put("boards", { ...board, savedAt: Date.now() });
}

// Updates part of a saved board, if this device has it, and of the list, which
// has its name and description too.
export async function updateBoard(
  userId: string,
  boardId: string,
  update: Partial<Omit<SavedBoard, "id" | "savedAt">>,
) {
  const db = await opened(userId);
  if (!db) return;
  const tx = db.transaction(["meta", "boards"], "readwrite");
  const boards = tx.objectStore("boards");
  const board = await boards.get(boardId);
  if (board) await boards.put({ ...board, ...update, savedAt: Date.now() });
  const { name, description } = update;
  if (name !== undefined || description !== undefined) {
    const meta = tx.objectStore("meta");
    const list = (await meta.get("list")) as SavedList | undefined;
    const change = { type: "updateBoard", boardId, name, description } as const;
    if (list) {
      await meta.put({ ...list, ...applyToList(list, change, userId) }, "list");
    }
  }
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
    if (isWhole(board)) await boards.put(withChange(board, change));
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

// Where one person's Pending changes are kept.
export function pendingStore(me: Me): PendingStore {
  return {
    // Keeps a change and shows it in the Offline copy, both or neither.
    async queue(change, id) {
      const tx = await queueTransaction(me.id);
      await queueIn(tx, me, change, id);
      await tx.done;
    },

    all: () => loadPending(me.id),

    async remove(seq) {
      await (await opened(me.id))?.delete("pending", seq);
    },

    // Discards a change, and marks what it touched as out of date.
    async drop({ seq, change }) {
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

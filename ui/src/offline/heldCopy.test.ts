// The Offline copy while the browser can't open or delete it at once.
import "fake-indexeddb/auto";

import { openDB } from "idb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/pages/Boards/loaders";
import { loaderArguments } from "@/pages/Boards/loaderArguments";

const u1: Me = { id: "u1", email: "u1@example.com", name: "U1" };
const u2: Me = { id: "u2", email: "u2@example.com", name: "U2" };
const COPY = "skipli-offline-u1";

// A fake server with one board, and the changes it was sent, in order.
let me = u1;
let boardName = "Board";
let reachable = true;
let takesChanges = true;
let sent: string[] = [];
const board = () => ({
  id: "b1",
  name: boardName,
  description: "",
  owner: "u1",
  members: [],
  cards: [],
});
vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
  const isChange = init?.method !== undefined && !url.startsWith("/api/auth");
  if (!reachable || (isChange && !takesChanges)) {
    throw new TypeError("Failed to fetch");
  }
  if (isChange) {
    const { name } = JSON.parse(init.body as string) as { name: string };
    sent.push(`${me.id} ${name}`);
    if (init.method === "PUT") boardName = name;
    return new Response(null, { status: 204 });
  }
  if (url === "/api/me") return Response.json(me);
  if (url === "/api/boards/b1") return Response.json(board());
  if (url === "/api/boards") {
    return Response.json({ boards: [board()], teamBoards: [] });
  }
  return new Response(null, { status: 204 });
});
vi.mock("@/utils/socket", () => ({
  socket: { joinEarly: () => () => {} },
}));

const network = { onLine: true, locks: navigator.locks };
vi.stubGlobal("navigator", network);
vi.stubGlobal("window", new EventTarget());
function goOffline(offline: boolean) {
  network.onLine = !offline;
  reachable = !offline;
}

// Like the browser's: stored values are also its own enumerable keys.
class FakeStorage {
  [key: string]: unknown;
  getItem(key: string) {
    return Object.hasOwn(this, key) ? (this[key] as string) : null;
  }
  setItem(key: string, value: string) {
    this[key] = value;
  }
  removeItem(key: string) {
    delete this[key];
  }
}
const inStorage = (prefix: string) =>
  Object.keys(localStorage).filter((key) => key.startsWith(prefix));

// Every connection the page has open, which the browser closes with it.
let connections: IDBDatabase[] = [];
const open = IDBFactory.prototype.open;
vi.spyOn(IDBFactory.prototype, "open").mockImplementation(function (
  this: IDBFactory,
  ...args
) {
  const request = open.apply(this, args);
  request.addEventListener("success", () => connections.push(request.result));
  return request;
});

// Opens a database as another tab does. Frozen, it doesn't close it when
// another tab is waiting for that.
async function inAnotherTab(name: string, blocking?: () => void) {
  const db = await openDB(name, undefined, { blocking });
  connections.pop();
  return db;
}

// A page load: every module anew, without the last page's connections.
let page: Awaited<ReturnType<typeof importApp>>;
async function load() {
  await leavePage();
  page = await anotherPage();
}

async function anotherPage() {
  vi.resetModules();
  return importApp();
}

async function leavePage() {
  if (!page) return;
  const { startPending, stopPending } = page.pending;
  if (page.session.activeUser()) await startPending(me).settled();
  stopPending();
  connections.forEach((db) => db.close());
  connections = [];
}

async function importApp() {
  const copy = await import("./copy");
  const session = await import("./session");
  const pending = await import("./pending");
  const { signOut } = await import("./signOut");
  const loaders = await import("@/pages/Boards/loaders");
  copy.onDeletedElsewhere(() => session.endSession());
  const openBoards = async () => {
    await loaders.boardsLoader(loaderArguments());
    const { boards } = await loaders.boardListLoader(loaderArguments());
    return boards.map(({ name }) => name);
  };
  return {
    copy,
    session,
    pending,
    signOut: () => signOut(me.id),
    openBoards,
    ...loaders,
  };
}

// Resolves as what it starts does, letting the time limits in it pass.
async function passingLimits<T>(start: () => Promise<T>): Promise<T> {
  let done = false;
  const work = start();
  void work.catch(() => {}).then(() => (done = true));
  await vi.waitFor(async () => {
    await vi.advanceTimersByTimeAsync(1_000);
    expect(done).toBe(true);
  });
  return work;
}

// Has the browser take 5 s to open the copy, as on a slow device: requests
// for it wait behind an upgrade that is held up and then given up.
async function whileOpeningIsSlow<T>(name: string, start: () => Promise<T>) {
  const holder = await inAnotherTab(name);
  const upgrade = open.call(indexedDB, name, 99);
  upgrade.onupgradeneeded = () => upgrade.transaction!.abort();
  const over = new Promise<void>((resolve) => {
    upgrade.onerror = (event) => {
      event.preventDefault();
      resolve();
    };
  });
  const work = start();
  work.catch(() => {});
  // Long enough to be asking for it.
  await new Promise((resolve) => setImmediate(() => setTimeout(resolve)));
  await vi.advanceTimersByTimeAsync(5_000);
  holder.close();
  await over;
  return work;
}

const rename = (name: string) =>
  page.pending.make({ type: "updateBoard", boardId: "b1", name });
const queued = () => page.pending.pending().state().queued;
const settled = () => page.pending.pending().settled();
const databases = async () =>
  (await indexedDB.databases()).map(({ name }) => name);

beforeEach(async () => {
  vi.useFakeTimers({
    toFake: ["setTimeout", "clearTimeout"],
    shouldAdvanceTime: true,
  });
  vi.stubGlobal("localStorage", new FakeStorage());
  me = u1;
  boardName = "Board";
  sent = [];
  takesChanges = true;
  goOffline(false);
  await load();
});

afterEach(async () => {
  await leavePage();
  for (const { name } of await indexedDB.databases()) {
    await new Promise((resolve) => {
      indexedDB.deleteDatabase(name!).onsuccess = resolve;
    });
  }
  vi.useRealTimers();
});

describe("a copy that is slow to open", () => {
  // Leaves a rename to "Old" on the device, not sent yet.
  async function withUnsentChange() {
    await page.openBoards();
    goOffline(true);
    expect(await rename("Old")).toBe("waiting");
    goOffline(false);
    await load();
  }

  it("has its unsent changes sent before newer ones", async () => {
    await withUnsentChange();
    await whileOpeningIsSlow(COPY, page.openBoards);
    expect(await rename("New")).toBe("accepted");
    expect(sent).toEqual(["u1 Old", "u1 New"]);
    expect(boardName).toBe("New");
  });

  it("has its unsent changes counted before signing out", async () => {
    await withUnsentChange();
    takesChanges = false;
    expect(await whileOpeningIsSlow(COPY, page.openBoards)).toEqual(["Old"]);
    await vi.waitFor(() => expect(queued()).toBe(1));
  });

  it("has its unsent changes sent before signing out", async () => {
    await withUnsentChange();
    await whileOpeningIsSlow(COPY, page.openBoards);
    await settled();
    expect(queued()).toBe(0);
    await page.signOut();
    expect(sent).toEqual(["u1 Old"]);
  });

  it("keeps an offline change when the page goes away", async () => {
    await page.openBoards();
    await load();
    await whileOpeningIsSlow(COPY, page.openBoards);
    goOffline(true);
    expect(await rename("Offline")).toBe("waiting");
    goOffline(false);
    await load();
    await page.openBoards();
    expect(sent).toEqual(["u1 Offline"]);
  });

  it("shows its boards offline", async () => {
    await page.openBoards();
    await page.boardViewLoader({ params: { boardId: "b1" } } as never);
    goOffline(true);
    await load();
    expect(await whileOpeningIsSlow(COPY, page.openBoards)).toEqual(["Board"]);
  });

  it("gives a guest's board to the account signed in to, only", async () => {
    page.session.setGuestState("active");
    await page.boardsLoader(loaderArguments());
    await page.pending.make({
      type: "createBoard",
      boardId: "g1",
      name: "Guest's",
      description: "",
    });
    page.session.setGuestState("moving");
    await load();
    await whileOpeningIsSlow("skipli-offline-guest", page.openBoards);
    expect(page.session.guestState()).toBeNull();
    await page.signOut();

    me = u2;
    page.forgetMe();
    await page.openBoards();
    expect(sent).toEqual(["u1 Guest's"]);
  });
});

describe("a copy that a frozen tab keeps open", () => {
  let frozen: Awaited<ReturnType<typeof openDB>>;
  beforeEach(async () => {
    await page.openBoards();
    frozen = await inAnotherTab(COPY);
  });
  afterEach(() => frozen.close());

  it("doesn't keep its person from signing in again, with a copy", async () => {
    await passingLimits(page.signOut);
    expect(await page.openBoards()).toEqual(["Board"]);
    goOffline(true);
    expect(await rename("Offline")).toBe("waiting");

    await load();
    expect(await page.openBoards()).toEqual([]); // None opened here yet.
    expect(queued()).toBe(1);
    goOffline(false);
    await page.pending.pending().send();
    expect(sent).toEqual(["u1 Offline"]);
  });

  it("is deleted once that tab lets go, without ending the new session", async () => {
    await passingLimits(page.signOut);
    await page.openBoards();
    const session = page.session.sessionSignal();
    expect(inStorage("skipli:oldCopy:")).toHaveLength(1);

    frozen.close();

    await vi.waitFor(async () =>
      expect(await databases()).toEqual([`${COPY}-1`]),
    );
    await vi.waitFor(() => expect(inStorage("skipli:oldCopy:")).toEqual([]));
    expect(session.aborted).toBe(false);
    expect(await page.copy.loadMe("u1")).toEqual(u1);
  });

  it("gets a new name each time", async () => {
    await passingLimits(page.signOut);
    await page.openBoards();
    const second = await inAnotherTab(`${COPY}-1`);
    await passingLimits(page.signOut);
    await page.openBoards();
    expect(await databases()).toContain(`${COPY}-2`);
    expect(inStorage("skipli:oldCopy:")).toHaveLength(2);
    second.close();
  });

  it("is waited for when the new name can't be stored", async () => {
    vi.spyOn(localStorage, "setItem").mockImplementation(() => {
      throw new Error("Full");
    });
    await passingLimits(page.signOut);
    page.session.setSignOutPending(false);
    const loading = page.openBoards();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(await databases()).toEqual([COPY]);
    frozen.close();
    expect(await loading).toEqual(["Board"]);
  });
});

describe("a deletion that is late as another tab is writing", () => {
  it("leaves the next session alone", async () => {
    await page.openBoards();
    const writing = await inAnotherTab(COPY, () => writing.close());
    let busy = true;
    const tx = writing.transaction(["meta", "boards", "pending"], "readwrite");
    const written = (async () => {
      while (busy) await tx.objectStore("meta").get("me");
      await tx.done;
    })();

    await passingLimits(page.signOut);
    await page.openBoards();
    const session = page.session.sessionSignal();
    busy = false;
    await written;

    await vi.waitFor(async () =>
      expect(await databases()).toEqual([`${COPY}-1`]),
    );
    expect(session.aborted).toBe(false);
  });
});

describe("at the next start", () => {
  it("deletes an old copy whose deletion the page didn't finish", async () => {
    await page.openBoards();
    // The page went away right after giving the next copy a new name.
    page.session.setOldCopy(COPY, "u1");
    page.session.renameCopy("u1");
    await load();
    await page.openBoards();

    await page.copy.deleteOldCopies();

    expect(await databases()).toEqual([`${COPY}-1`]);
    expect(inStorage("skipli:oldCopy:")).toEqual([]);
    expect(await page.copy.loadMe("u1")).toEqual(u1);
  });

  it("keeps a copy that never got a new name", async () => {
    await page.openBoards();
    page.session.setOldCopy(COPY, "u1");
    await load();
    await page.copy.deleteOldCopies();
    expect(await databases()).toEqual([COPY]);
    await page.openBoards();
    expect(await page.copy.loadMe("u1")).toEqual(u1);
  });
});

// Has this tab hear nothing of the next request of this kind until it wakes,
// as when it's frozen meanwhile. The browser carries the request out.
function freezeDuring(method: "open" | "deleteDatabase") {
  let wake = () => {};
  const awake = new Promise<void>((resolve) => (wake = resolve));
  const asked = new Promise<void>((resolve) => {
    const request = IDBFactory.prototype[method];
    IDBFactory.prototype[method] = function (
      this: IDBFactory,
      ...args: [string]
    ) {
      IDBFactory.prototype[method] = request;
      const made = request.apply(this, args);
      const listen = made.addEventListener.bind(made) as (
        type: string,
        listener: (event: Event) => void,
      ) => void;
      made.addEventListener = (
        type: string,
        listener: (event: Event) => void,
      ) =>
        listen(type, (event) => {
          if (type === "success") void awake.then(() => listener(event));
          else listener(event);
        });
      setImmediate(() => setImmediate(resolve));
      return made;
    };
  });
  return { asked, wake };
}

describe("a tab frozen while opening the copy, as another one signs out", () => {
  // The other tab, and what the frozen one ends up doing.
  async function frozenWhileOpening() {
    await page.openBoards();
    const frozen = freezeDuring("open");
    const other = page;
    page = await anotherPage();
    const opening = page.openBoards().catch((error: unknown) => error);
    await frozen.asked;
    page = other;
    await passingLimits(page.signOut);
    return { opening, wake: frozen.wake };
  }

  it("leaves the next session's copy and its unsent changes", async () => {
    const { opening, wake } = await frozenWhileOpening();
    await page.openBoards();
    goOffline(true);
    expect(await rename("Offline")).toBe("waiting");
    const session = page.session.sessionSignal();

    wake();

    const answer = (await opening) as Response;
    expect(answer.headers.get("Location")).toBe("/login");
    expect(session.aborted).toBe(false);
    expect(page.session.activeUser()).toBe("u1");
    expect(await page.copy.loadPending("u1")).toHaveLength(1);
  });

  it("makes no copy when nobody signed in again", async () => {
    const { opening, wake } = await frozenWhileOpening();
    wake();
    const answer = (await opening) as Response;
    expect(answer.headers.get("Location")).toBe("/login");
    await vi.waitFor(async () => expect(await databases()).toEqual([]));
  });
});

it("a tab frozen while deleting the copy doesn't rename the next one", async () => {
  await page.openBoards();
  const frozen = freezeDuring("deleteDatabase");
  const signedOut = page.signOut();
  await frozen.asked;
  // Meanwhile someone signs in in another tab. This one's timer is overdue
  // when it wakes, and runs first.
  await vi.advanceTimersByTimeAsync(3_000);
  frozen.wake();
  await signedOut;
  expect(page.session.copyNumber("u1")).toBe(0);
  expect(inStorage("skipli:oldCopy:")).toEqual([]);
});

it("a session that waited for the old copy gets the new one", async () => {
  await page.openBoards();
  const frozen = await inAnotherTab(COPY);
  const deletion = freezeDuring("deleteDatabase");
  deletion.wake();
  let signedOut = false;
  const signingOut = page.signOut().then(() => (signedOut = true));
  // Before the copy is renamed, the same person signs in in another tab.
  await deletion.asked;
  expect(page.session.copyNumber("u1")).toBe(0);
  page.session.setSignOutPending(false);
  page = await anotherPage();
  const opening = page.openBoards();
  await vi.waitFor(async () => {
    await vi.advanceTimersByTimeAsync(1_000);
    expect(signedOut).toBe(true);
  });
  await signingOut;
  expect(page.session.copyNumber("u1")).toBe(1);

  frozen.close();

  await opening;
  expect(await rename("Online")).toBe("accepted");
  goOffline(true);
  expect(await rename("Offline")).toBe("waiting");
  expect(await page.copy.loadPending("u1")).toHaveLength(1);
});

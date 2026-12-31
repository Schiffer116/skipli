import "fake-indexeddb/auto";

import { deleteDB, openDB } from "idb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LoaderFunctionArgs } from "react-router";

const me = { id: "u1", email: "me@example.com", name: "Me" };
const onServer = {
  id: "b1",
  name: "Board",
  description: "",
  owner: me.id,
  members: [me],
  cards: [],
};

// A fake server, whose answers can be held back. As in a browser, aborting
// a request rejects it, and an answer that arrives sets its cookies.
const cookies = { idToken: true, refreshToken: true };
const requests: string[] = [];
// False: no request gets an answer, as with no connection.
let reachable = true;
const held = new Map<string, Promise<void>>();
function hold(url: string) {
  let release = () => {};
  held.set(url, new Promise((resolve) => (release = resolve)));
  return () => {
    held.delete(url);
    release();
  };
}
vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
  requests.push(url);
  if (!reachable) throw new TypeError("Failed to fetch");
  await Promise.race([
    held.get(url),
    new Promise((_, reject) =>
      init?.signal?.addEventListener("abort", () =>
        reject(init.signal?.reason),
      ),
    ),
  ]);
  if (url === "/api/auth/refresh") {
    cookies.idToken = true;
    return new Response(null, { status: 204 });
  }
  if (url === "/api/auth/signout") {
    cookies.idToken = cookies.refreshToken = false;
    return new Response(null, { status: 204 });
  }
  if (!cookies.idToken) return new Response(null, { status: 401 });
  if (url === "/api/me") return Response.json(me);
  if (url === "/api/boards/b1") return Response.json(onServer);
  if (url === "/api/boards") {
    return Response.json({ boards: [onServer], teamBoards: [] });
  }
  return new Response(null, { status: 204 });
});

vi.mock("@/utils/socket", () => ({
  socket: { joinEarly: () => () => {} },
}));
vi.stubGlobal("navigator", { onLine: true, locks: navigator.locks });
vi.stubGlobal("window", new EventTarget());
const stored = new Map<string, string>();
vi.stubGlobal("localStorage", {
  getItem: (key: string) => stored.get(key) ?? null,
  setItem: (key: string, value: string) => stored.set(key, value),
  removeItem: (key: string) => stored.delete(key),
});

const copy = await import("./copy");
const session = await import("./session");
const { signOut } = await import("./signOut");
const { requestSessionCookies } = await import("@/utils/sessionCookies");
const { make, pending, stopPending } = await import("./pending");
const { boardsLoader, boardListLoader, boardViewLoader, forgetMe } =
  await import("@/pages/Boards/loaders");

const openBoard = () =>
  boardViewLoader({
    params: { boardId: "b1" },
  } as unknown as LoaderFunctionArgs);
const requested = (url: string) =>
  vi.waitFor(() => expect(requests).toContain(url));
const databases = async () =>
  (await indexedDB.databases()).map(({ name }) => name);
const toSignIn = async (loading: Promise<unknown>) => {
  const answer = await loading.catch((error: unknown) => error);
  expect(answer).toBeInstanceOf(Response);
  expect((answer as Response).headers.get("Location")).toBe("/login");
};

// What main.tsx does when another tab deleted the copy.
copy.onDeletedElsewhere(() => {
  stopPending();
  session.endSession();
});
// Another tab signing out, as far as this one can tell.
async function signOutElsewhere() {
  session.countSignOut();
  session.setActiveUser(null);
  await deleteDB(`skipli-offline-${me.id}`);
}

const signIn = () => (cookies.idToken = cookies.refreshToken = true);

beforeEach(() => {
  requests.length = 0;
  reachable = true;
  signIn();
});

afterEach(async () => {
  vi.useRealTimers();
  held.clear();
  stopPending();
  forgetMe();
  await copy.deleteCopy(me.id);
  stored.clear();
});

describe.each([
  ["in this tab", signOut],
  ["in another tab", signOutElsewhere],
])("signing out %s", (_, signOut) => {
  it.each([
    ["a board", "/api/boards/b1", openBoard],
    ["the board list", "/api/boards", boardListLoader],
  ])("while %s loads leaves nothing here", async (_, url, load) => {
    await boardsLoader();
    requests.length = 0;
    const release = hold(url);
    const left = toSignIn(load());
    await requested(url);

    await signOut();
    release();

    await left;
    expect(await databases()).toEqual([]);
  });

  it("keeps an answer from before it out of the next session", async () => {
    await boardsLoader();
    const release = hold("/api/boards/b1");
    const left = toSignIn(openBoard());
    await requested("/api/boards/b1");

    await signOut();
    signIn();
    await boardsLoader();
    release();
    await left;
    expect(await copy.loadBoards(me.id)).toEqual([]);

    await openBoard();
    expect(await copy.loadBoards(me.id)).toMatchObject([{ id: "b1" }]);
  });

  it("while finding out who is signed in leaves nothing here", async () => {
    const release = hold("/api/me");
    const left = toSignIn(boardsLoader());
    await requested("/api/me");

    await signOut();
    release();

    await left;
    expect(await databases()).toEqual([]);
    expect(session.activeUser()).toBeNull();
  });

  it("leaves nothing for a later write to bring back", async () => {
    await boardsLoader();
    await openBoard();
    await signOut();

    await copy.saveMe(me);
    await copy.saveList(me.id, { boards: [], teamBoards: [] });
    await copy.saveBoard(me.id, onServer);
    await copy.updateBoard(me.id, "b1", { name: "Late" });
    await copy.forgetBoard(me.id, "b1");
    const store = copy.pendingStore(me);
    const change = { type: "deleteBoard", boardId: "b1" } as const;
    await expect(store.queue(change, "c1")).rejects.toThrow();
    await expect(copy.queueAll(me, [{ id: "c1", change }])).rejects.toThrow();
    await store.remove(1);
    await store.drop({ seq: 1, id: "c1", change, at: 0 });
    expect(await store.all()).toEqual([]);
    await copy.openCopy(me.id);

    expect(await databases()).toEqual([]);
  });
});

it("asks the server to end the session before trusting it again", async () => {
  await boardsLoader();
  session.setSignOutPending(true);
  forgetMe();
  requests.length = 0;

  await toSignIn(boardsLoader());
  expect(requests).toEqual(["/api/auth/signout"]);
});

it("signed in again, changes are kept as before", async () => {
  await boardsLoader();
  await signOut();
  signIn();
  await boardsLoader();
  expect(
    await make({ type: "updateBoard", boardId: "b1", name: "Renamed" }),
  ).toBe("accepted");
  expect((await copy.loadList(me.id))?.boards[0].name).toBe("Renamed");
});

describe("signing out while the session is being refreshed", () => {
  it("in this tab, stays signed out", async () => {
    await boardsLoader();
    cookies.idToken = false;
    const release = hold("/api/auth/refresh");
    const left = toSignIn(openBoard());
    await requested("/api/auth/refresh");

    await signOut();
    release();

    await left;
    expect(cookies).toEqual({ idToken: false, refreshToken: false });
  });

  it("in another tab, stays signed out", async () => {
    await boardsLoader();
    const release = hold("/api/auth/refresh");
    const refreshed = requestSessionCookies(
      () => fetch("/api/auth/refresh", { method: "POST" }),
      { mode: "shared" },
    );
    await requested("/api/auth/refresh");

    const signedOut = signOut();
    await vi.waitFor(async () => expect(await databases()).toEqual([]));
    release();

    await Promise.all([refreshed, signedOut]);
    expect(cookies).toEqual({ idToken: false, refreshToken: false });
  });
});

const fakeTimeouts = () =>
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });

it("shows the boards kept here when the session can't be refreshed", async () => {
  await boardsLoader();
  await boardListLoader();
  await openBoard();
  forgetMe();
  cookies.idToken = false;
  fakeTimeouts();
  hold("/api/auth/refresh");
  let done = false;
  const loading = Promise.all([boardsLoader(), boardListLoader()]).finally(
    () => (done = true),
  );
  await vi.waitFor(async () => {
    await vi.advanceTimersByTimeAsync(5_000);
    expect(done).toBe(true);
  });

  const [layout, list] = await loading;
  expect(layout.me).toEqual(me);
  expect(list.boards).toMatchObject([{ id: "b1" }]);
});

it("signs out here while another tab is frozen", async () => {
  await boardsLoader();
  await openBoard();
  // The frozen tab has the copy open and is waiting for an answer.
  const frozen = await openDB(`skipli-offline-${me.id}`);
  let thaw = () => {};
  const waiting = navigator.locks.request(
    "skipli:sessionCookies",
    () => new Promise<void>((resolve) => (thaw = resolve)),
  );
  fakeTimeouts();
  requests.length = 0;

  let done = false;
  const signedOut = signOut().then(() => (done = true));
  await vi.waitFor(async () => {
    await vi.advanceTimersByTimeAsync(5_000);
    expect(done).toBe(true);
  });
  await signedOut;

  expect(requests).toEqual([]);
  expect(session.signOutPending()).toBe(true);
  expect(session.activeUser()).toBeNull();
  for (const store of ["meta", "boards", "pending"]) {
    expect(await frozen.getAll(store)).toEqual([]);
  }

  // Once that tab is gone, the server is told too.
  frozen.close();
  thaw();
  await waiting;
  await toSignIn(boardsLoader());
  expect(requests).toEqual(["/api/auth/signout"]);
  expect(session.signOutPending()).toBe(false);
});

// Resolves as what it starts does, letting any time limit in it pass.
async function passingLimits<T>(start: () => Promise<T>) {
  fakeTimeouts();
  const work = start();
  let done = false;
  void work.catch(() => {}).then(() => (done = true));
  await vi.waitFor(async () => {
    await vi.advanceTimersByTimeAsync(1_000);
    expect(done).toBe(true);
  });
  vi.useRealTimers();
  return work;
}

describe("signing in again while another tab still holds the copy", () => {
  const change = { type: "updateBoard", boardId: "b1", name: "New" } as const;
  const closingIsAsked = () => {
    const closing = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(closing);
    return closing.defaultPrevented;
  };
  let frozen: Awaited<ReturnType<typeof openDB>>;

  async function signInAgain() {
    await passingLimits(signOut);
    signIn();
    return passingLimits(boardsLoader);
  }

  beforeEach(async () => {
    await boardsLoader();
    frozen = await openDB(`skipli-offline-${me.id}`);
  });
  afterEach(() => frozen.close());

  it("goes on without a copy", async () => {
    expect((await signInAgain()).me).toEqual(me);
    expect((await boardListLoader()).boards).toMatchObject([{ id: "b1" }]);
    expect(await openBoard()).toMatchObject({ name: "Board" });
    expect(await make(change)).toBe("accepted");
    expect(await copy.loadPending(me.id)).toEqual([]);
  });

  it("holds changes until they're sent, and asks before losing them", async () => {
    await signInAgain();
    reachable = false;
    expect(await make(change)).toBe("waiting");
    expect(await copy.loadPending(me.id)).toMatchObject([{ change }]);
    expect(closingIsAsked()).toBe(true);

    reachable = true;
    await pending().send();
    expect(await copy.loadPending(me.id)).toEqual([]);
    expect(closingIsAsked()).toBe(false);
  });

  it("ends the session when another tab signs out", async () => {
    await signInAgain();
    const current = session.sessionSignal();
    session.countSignOut();
    window.dispatchEvent(
      Object.assign(new Event("storage"), { key: "skipli:signOuts" }),
    );
    expect(current.aborted).toBe(true);
  });

  it("has a copy again once that tab let go and this one signed out", async () => {
    await signInAgain();
    frozen.close();
    await signOut();
    signIn();
    await boardsLoader();
    await openBoard();
    expect(await copy.loadBoards(me.id)).toMatchObject([{ id: "b1" }]);
  });
});

it("a deletion finishing late leaves the next session alone", async () => {
  await boardsLoader();
  // A tab that closes the copy when asked, but is still writing to it.
  const writing = await openDB(`skipli-offline-${me.id}`, undefined, {
    blocking: () => writing.close(),
  });
  let busy = true;
  const tx = writing.transaction(["meta", "boards", "pending"], "readwrite");
  const written = (async () => {
    while (busy) await tx.objectStore("meta").get("me");
    await tx.done;
  })();

  await passingLimits(signOut);
  signIn();
  const loading = boardsLoader();
  const current = session.sessionSignal();
  busy = false;
  await written;
  await loading;
  await openBoard();
  await vi.waitFor(async () => expect(await databases()).toHaveLength(1));

  expect(current.aborted).toBe(false);
  expect(await copy.loadBoards(me.id)).toMatchObject([{ id: "b1" }]);
});

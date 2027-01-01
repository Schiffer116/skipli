// One person's tab after someone else has signed in on the same browser, in
// another tab: the cookies are then the other person's.
import "fake-indexeddb/auto";

import { openDB } from "idb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { loaderArguments } from "@/pages/Boards/loaderArguments";

import type { Change } from "./changes";

vi.stubGlobal("navigator", { onLine: true });
vi.stubGlobal("window", new EventTarget());
const stored = new Map<string, string>();
vi.stubGlobal("localStorage", {
  getItem: (key: string) => stored.get(key) ?? null,
  setItem: (key: string, value: string) => stored.set(key, value),
  removeItem: (key: string) => stored.delete(key),
});
const joined: string[] = [];
vi.mock("@/utils/socket", () => ({
  socket: {
    joinEarly: (boardId: string, owner: string) => {
      joined.push(`${boardId} ${owner}`);
      return () => joined.push(`${boardId} ${owner} left`);
    },
  },
}));

const { deleteCopy, loadBoard, loadList, loadPending, pendingStore } =
  await import("./copy");
const { fetchBoard } = await import("@/board/fetch");
const { pending, stopPending } = await import("./pending");
const { activeUser, setActiveUser } = await import("./session");
const { signOut } = await import("./signOut");
const { boardListLoader, boardsLoader, boardViewLoader, forgetMe } =
  await import("@/pages/Boards/loaders");

const alice = { id: "alice", email: "alice@example.com", name: "Alice" };
const bob = { id: "bob", email: "bob@example.com", name: "Bob" };

const boardOf = ({ id }: typeof alice) => ({
  id: `${id}-board`,
  name: `${id}'s board`,
  description: "",
  owner: id,
  favorite: true,
  taskCount: 0,
  doneCount: 0,
  members: [],
  cards: [{ id: "c1", name: "Card", description: "", tasks: [] }],
});

// The API: it refuses what is made for someone other than who is signed in.
let session = alice;
// What a change is answered with instead of being accepted, if anything.
let failure: number | undefined;
// An API from before requests named their owner.
let old = false;
const accepted: string[] = [];
const ended: string[] = [];
const unnamed = new Set<string>();
vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
  if (url.startsWith("/api/auth/")) {
    ended.push(url);
    return new Response(null, { status: 204 });
  }
  const owner = new Headers(init.headers).get("X-Session-Owner");
  if (!owner) unnamed.add(url);
  if (!old && owner && owner !== session.id) {
    return new Response(null, { status: 412 });
  }
  const headers = old || !owner ? undefined : { "X-Session-Owner": owner };
  if (init.method && init.method !== "GET") {
    if (failure) return new Response(null, { status: failure });
    accepted.push(`${session.id} ${init.method} ${url}`);
    return new Response(null, { status: 204, headers });
  }
  if (url === "/api/me") return Response.json(session);
  const board = boardOf(session);
  if (url === "/api/boards") {
    const list = { boards: [board], teamBoards: [] };
    return Response.json(list, { headers });
  }
  return url === `/api/boards/${board.id}`
    ? Response.json(board, { headers })
    : new Response(null, { status: 403 });
});

const openList = async () => {
  const navigation = loaderArguments();
  const [layout, list] = await Promise.all([
    boardsLoader(navigation),
    boardListLoader(navigation),
  ]);
  return { ...layout, ...list };
};
const openBoard = (boardId: string) =>
  boardViewLoader({
    ...loaderArguments(`/boards/${boardId}`),
    params: { boardId },
  });
const location = (loading: Promise<unknown>) =>
  loading.then(
    () => "loaded",
    (answer: Response) => answer.headers.get("Location"),
  );
const rename = (name: string): Change => ({
  type: "updateBoard",
  boardId: "alice-board",
  name,
});
// Everything kept on the device for a person.
const kept = async ({ id }: typeof alice) => ({
  list: (await loadList(id))?.boards.map((board) => board.name),
  board: (await loadBoard(id, `${id}-board`))?.name,
  waiting: (await loadPending(id)).length,
});

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  session = alice;
  failure = undefined;
  old = false;
  await openList();
  await openBoard("alice-board");
  accepted.length = joined.length = ended.length = 0;
});

afterEach(async () => {
  stopPending();
  forgetMe();
  vi.useRealTimers();
  await deleteCopy(alice.id);
  await deleteCopy(bob.id);
  stored.clear();
});

// Bob signs in in another tab, which opens his boards.
function bobSignsIn() {
  session = bob;
  setActiveUser(bob.id);
}

const LOGIN = "/login?someone-else";

it("makes every request but the question who is signed in for a person", async () => {
  unnamed.clear();
  forgetMe();
  await openList();
  await fetchBoard(alice.id, "alice-board");
  const boardId = "alice-board";
  const changes: Change[] = [
    { type: "createBoard", boardId: "b2", name: "New", description: "" },
    rename("Renamed"),
    { type: "favoriteBoard", boardId, favorite: false },
    { type: "orderBoards", boardIds: [boardId] },
    { type: "orderFavorites", boardIds: [boardId] },
    { type: "deleteTask", boardId, cardId: "c1", taskId: "t1" },
    { type: "deleteBoard", boardId },
  ];
  for (const change of changes) {
    expect(await pending().make(change)).toBe("accepted");
  }
  expect([...unnamed]).toEqual(["/api/me"]);
});

describe("after someone else signed in in another tab", () => {
  it("neither shows nor keeps their board list", async () => {
    const before = await kept(alice);
    bobSignsIn();
    expect(await location(boardsLoader(loaderArguments()))).toBe(LOGIN);
    expect(await location(boardListLoader(loaderArguments()))).toBe(LOGIN);
    expect(await kept(alice)).toEqual(before);
    expect(before).toMatchObject({ board: "alice's board", waiting: 0 });
  });

  it("keeps a board held on the device when it loads again", async () => {
    bobSignsIn();
    const reload = fetchBoard(alice.id, "alice-board");
    expect(await location(reload)).toBe(LOGIN);
    expect((await kept(alice)).board).toBe("alice's board");
    expect((await openBoard("alice-board")).name).toBe("alice's board");
  });

  it("doesn't open a board of theirs", async () => {
    bobSignsIn();
    expect(await location(openBoard("bob-board"))).toBe(LOGIN);
    expect(await loadBoard(alice.id, "bob-board")).toBeUndefined();
    expect(joined).toEqual(["bob-board alice", "bob-board alice left"]);
  });

  it("keeps a change that is tried again, and sends it once its owner is back", async () => {
    failure = 500;
    expect(await pending().make(rename("Renamed"))).toBe("waiting");
    failure = undefined;
    bobSignsIn();
    await vi.advanceTimersByTimeAsync(10 * 60_000);
    await pending().settled();

    expect(accepted).toEqual([]);
    expect(pending().state()).toMatchObject({
      paused: true,
      waiting: 1,
      dropped: 0,
    });
    expect(await kept(alice)).toMatchObject({
      board: "Renamed",
      waiting: 1,
    });

    // Without a reload: the list loading for her is enough.
    session = alice;
    expect((await openList()).boards[0].name).toBe("Renamed");
    await pending().settled();
    expect(accepted).toEqual(["alice PUT /api/boards/alice-board"]);
    expect((await kept(alice)).waiting).toBe(0);
  });

  it("opens their boards as theirs once who is signed in is asked again", async () => {
    failure = 500;
    await pending().make(rename("Renamed"));
    failure = undefined;
    bobSignsIn();
    await pending().send();
    forgetMe();
    expect(await openList()).toMatchObject({
      me: bob,
      boards: [{ name: "bob's board" }],
    });
    await pending().settled();
    expect(accepted).toEqual([]);
    expect((await kept(alice)).waiting).toBe(1);
  });

  it("gives up a board's socket opened for the last person here", async () => {
    session = bob;
    forgetMe();
    expect((await openBoard("bob-board")).name).toBe("bob's board");
    expect(joined).toEqual(["bob-board alice", "bob-board alice left"]);
  });

  it("signing out leaves their session and their copy alone", async () => {
    bobSignsIn();
    await signOut(alice.id);
    expect(ended).toEqual([]);
    expect(activeUser()).toBe(bob.id);
    expect(await kept(alice)).toMatchObject({ board: undefined });
  });
});

it("sends a change kept by an earlier version as its owner's only", async () => {
  // As the versions before kept it: nothing in it says whose it is.
  const db = await openDB("skipli-offline-alice");
  const change = rename("Renamed before");
  await db.put("pending", { id: "c1", change, at: 1 });
  db.close();
  stopPending();
  forgetMe();

  session = bob;
  await openList();
  await pending().settled();
  expect(accepted).toEqual([]);

  session = alice;
  forgetMe();
  await openList();
  await pending().settled();
  expect(accepted).toEqual(["alice PUT /api/boards/alice-board"]);
});

it("doesn't resume for an answer that doesn't say whose session it is", async () => {
  await pendingStore(alice).queue(rename("Renamed"), "c1");
  bobSignsIn();
  await pending().send();
  old = true;
  await boardListLoader(loaderArguments());
  await pending().settled();
  expect(accepted).toEqual([]);
});

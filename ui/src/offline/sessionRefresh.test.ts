import "fake-indexeddb/auto";

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LoaderFunctionArgs } from "react-router";

import type { Change } from "./changes";

vi.stubGlobal("navigator", { onLine: true });
vi.stubGlobal("window", new EventTarget());
const stored = new Map<string, string>();
vi.stubGlobal("localStorage", {
  getItem: (key: string) => stored.get(key) ?? null,
  setItem: (key: string, value: string) => stored.set(key, value),
  removeItem: (key: string) => stored.delete(key),
});
vi.mock("@/utils/socket", () => ({
  socket: { joinEarly: () => () => {} },
}));

const { createCopy, deleteCopy, loadBoard, loadPending, saveBoard } =
  await import("./copy");
const { fetchBoard } = await import("@/board/fetch");
const { pending, startPending, stopPending } = await import("./pending");
const { boardsLoader, forgetMe } = await import("@/pages/Boards/loaders");

const alice = { id: "alice", email: "alice@example.com", name: "Alice" };
const bob = { id: "bob", email: "bob@example.com", name: "Bob" };

// A server whose session cookies belong to one person, or have run out, until
// a refresh is answered 204. It records the changes it accepts, and as whose.
let session: typeof alice | null = null;
let refreshAnswer = 204;
let refreshes = 0;
// What asking who is signed in waits for before it's answered.
let holdMe: Promise<void> | undefined;
const accepted: { as: string; made: string; id: string }[] = [];
vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
  if (url === "/api/auth/refresh") {
    refreshes++;
    if (refreshAnswer === 204) session = alice;
    return new Response(null, { status: refreshAnswer });
  }
  if (!session) return new Response(null, { status: 401 });
  if (url === "/api/me") {
    const me = session;
    await holdMe;
    return Response.json(me);
  }
  if (!init.method || init.method === "GET") {
    return Response.json({ boards: [], teamBoards: [] });
  }
  const { taskId, cardId } = JSON.parse(init.body as string);
  const id = new Headers(init.headers).get("X-Change-Id")!;
  accepted.push({ as: session.id, made: taskId ?? cardId, id });
  return new Response(null, { status: 201 });
});

const board = {
  id: "b1",
  name: "Board",
  description: "",
  owner: alice.id,
  members: [alice],
  cards: [{ id: "c1", name: "Card", description: "", tasks: [] }],
};
const createCard: Change = {
  type: "createCard",
  boardId: "b1",
  cardId: "c2",
  name: "New",
  createdAt: "",
};
const createTask = (taskId: string): Change => ({
  type: "createTask",
  boardId: "b1",
  cardId: "c1",
  taskId,
  name: taskId,
});
const changes = [createTask("t1"), createCard, createTask("t2")];
const made = ["t1", "c2", "t2"];
const waiting = async () =>
  (await loadPending(alice.id)).map(({ change }) => change);

const openBoards = () =>
  boardsLoader({
    request: new Request("http://localhost/boards/b1"),
    params: {},
  } as unknown as LoaderFunctionArgs);

// Longer than the longest wait before an attempt to send again.
const timePasses = async () => {
  await vi.advanceTimersByTimeAsync(10 * 60_000);
  await pending().settled();
};

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  session = null;
  refreshes = 0;
  holdMe = undefined;
  accepted.length = 0;
  await createCopy(alice.id);
  await saveBoard(alice.id, board);
  startPending(alice);
  await pending().settled();
});

afterEach(async () => {
  stopPending();
  forgetMe();
  vi.useRealTimers();
  await deleteCopy(alice.id);
  await deleteCopy(bob.id);
  stored.clear();
});

// Makes the changes while refreshing the session fails.
async function makeChanges(status: number) {
  refreshAnswer = status;
  for (const change of changes) {
    expect(await pending().make(change)).toBe("waiting");
  }
  expect(pending().state()).toMatchObject({
    paused: true,
    waiting: 3,
    dropped: 0,
  });
  return (await loadPending(alice.id)).map(({ id }) => id);
}

// Alice is found signed in, after a reload or signing in: each change is sent
// once, in order, as hers.
async function sentAsAlice(ids: string[]) {
  session = alice;
  forgetMe();
  await openBoards();
  await pending().settled();
  await timePasses();
  expect(accepted).toEqual(
    made.map((change, i) => ({ as: "alice", made: change, id: ids[i] })),
  );
  expect(await waiting()).toEqual([]);
}

// Whoever answers it, a failed refresh says nothing about the changes or the
// board that the session was refreshed for.
it.each([400, 401, 403, 404, 408, 409, 429, 500, 503])(
  "when refreshing the session answers %i, keeps changes and the saved board until it's known who is signed in",
  async (status) => {
    const ids = await makeChanges(status);
    await expect(fetchBoard(alice.id, "b1")).rejects.toBeDefined();
    expect((await loadBoard(alice.id, "b1"))?.cards).toHaveLength(2);

    // Not tried again on its own.
    const before = refreshes;
    await timePasses();
    expect(refreshes).toBe(before);
    expect(await waiting()).toEqual(changes);

    await sentAsAlice(ids);
  },
);

describe.each([401, 403, 500])(
  "someone else signing in after a refresh answered %i is not sent the changes",
  (status) => {
    it("while their code is checked", async () => {
      const ids = await makeChanges(status);
      // The new cookies arrive before the page has handled the answer.
      session = bob;
      await timePasses();
      expect(accepted).toEqual([]);
      expect(await waiting()).toEqual(changes);
      await sentAsAlice(ids);
    });

    it("while the app finds out who signed in", async () => {
      const ids = await makeChanges(status);
      session = bob;
      forgetMe();
      let answerMe = () => {};
      holdMe = new Promise((resolve) => (answerMe = resolve));
      const opening = openBoards();
      await timePasses();
      expect(accepted).toEqual([]);

      answerMe();
      expect((await opening).me).toEqual(bob);
      await timePasses();
      expect(accepted).toEqual([]);
      expect(await waiting()).toEqual(changes);
      await sentAsAlice(ids);
    });

    it("in another tab", async () => {
      const ids = await makeChanges(status);
      session = bob;
      // This tab still shows the first person's boards, and comes online.
      window.dispatchEvent(new Event("online"));
      await pending().send();
      await timePasses();
      expect(accepted).toEqual([]);
      expect(await waiting()).toEqual(changes);
      await sentAsAlice(ids);
    });
  },
);

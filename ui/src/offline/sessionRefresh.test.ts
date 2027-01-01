import "fake-indexeddb/auto";

import { afterEach, beforeEach, expect, it, vi } from "vitest";

import type { Change } from "./changes";

vi.stubGlobal("navigator", { onLine: true });
vi.stubGlobal("window", new EventTarget());

const { createCopy, deleteCopy, loadBoard, loadPending, saveBoard } =
  await import("./copy");
const { fetchBoard } = await import("@/board/fetch");
const { pending, startPending, stopPending } = await import("./pending");

const me = { id: "u1", email: "me@example.com", name: "Me" };

// A server whose session has run out until a refresh is answered 204. It
// records the changes it accepts, and every attempt to refresh.
let signedIn = false;
let refreshAnswer = 204;
let refreshes = 0;
const accepted: { made: string; id: string }[] = [];
vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
  if (url === "/api/auth/refresh") {
    refreshes++;
    signedIn = refreshAnswer === 204;
    return new Response(null, { status: refreshAnswer });
  }
  if (!signedIn) return new Response(null, { status: 401 });
  const { taskId, cardId } = JSON.parse(init.body as string);
  accepted.push({
    made: taskId ?? cardId,
    id: new Headers(init.headers).get("X-Change-Id")!,
  });
  return new Response(null, { status: 201 });
});

const board = {
  id: "b1",
  name: "Board",
  description: "",
  owner: me.id,
  members: [me],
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
  (await loadPending(me.id)).map(({ change }) => change);

beforeEach(async () => {
  signedIn = false;
  refreshes = 0;
  accepted.length = 0;
  await createCopy(me.id);
  await saveBoard(me.id, board);
  startPending(me);
  await pending().settled();
});

afterEach(async () => {
  stopPending();
  vi.useRealTimers();
  await deleteCopy(me.id);
});

// Only a 401 ends the session. Anything else, whoever answers it, says nothing
// about the changes or the board that the session was refreshed for.
it.each([400, 403, 404, 408, 409, 429, 500, 503])(
  "when refreshing the session answers %i, keeps changes and the saved board, then sends each once, in order",
  async (status) => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    refreshAnswer = status;
    for (const change of changes) {
      expect(await pending().make(change)).toBe("waiting");
    }
    expect(pending().state()).toMatchObject({
      paused: false,
      waiting: 3,
      dropped: 0,
    });
    const ids = (await loadPending(me.id)).map(({ id }) => id);
    await expect(fetchBoard(me.id, "b1")).rejects.toMatchObject({
      data: "session",
    });
    expect((await loadBoard(me.id, "b1"))?.cards).toHaveLength(2);

    // Tried again on its own, and kept for as long as that fails.
    const before = refreshes;
    await vi.advanceTimersByTimeAsync(5_000);
    await vi.waitFor(() => expect(refreshes).toBe(before + 1));
    await pending().settled();
    expect(await waiting()).toEqual(changes);
    expect(accepted).toEqual([]);

    refreshAnswer = 204;
    await vi.advanceTimersByTimeAsync(10_000);
    await vi.waitFor(async () => expect(await waiting()).toEqual([]));
    await pending().settled();
    expect(accepted).toEqual(made.map((id, i) => ({ made: id, id: ids[i] })));
    expect(pending().state()).toMatchObject({ queued: 0, dropped: 0 });
  },
);

it("when the session is over, keeps changes and the saved board until signing in again", async () => {
  refreshAnswer = 401;
  for (const change of changes) {
    expect(await pending().make(change)).toBe("waiting");
  }
  expect(pending().state()).toMatchObject({ paused: true, dropped: 0 });
  await expect(fetchBoard(me.id, "b1")).rejects.toBeInstanceOf(Response);
  expect(await waiting()).toEqual(changes);
  expect(await loadBoard(me.id, "b1")).toBeDefined();

  signedIn = true;
  startPending(me);
  await pending().settled();
  expect(accepted.map((change) => change.made)).toEqual(made);
  expect(await waiting()).toEqual([]);
});

import "fake-indexeddb/auto";

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { BoardChange, Change } from "@/offline/changes";
import type { CardType } from "@/pages/Boards/Board/Card";

// A fake server: records what's sent and answers with a status, or can't
// be reached at all.
const fetches: { url: string; init: RequestInit }[] = [];
let answer: () => number | "unreachable" = () => 200;

vi.mock("@/utils/apiFetch", async (original) => ({
  ...(await original()),
  apiFetch: async (url: string, init: RequestInit) => {
    fetches.push({ url, init });
    const status = answer();
    if (status === "unreachable") throw new TypeError("Failed to fetch");
    return new Response(`status ${status}`, { status });
  },
}));

const network = { onLine: true };
vi.stubGlobal("navigator", network);
vi.stubGlobal("window", new EventTarget());
vi.stubGlobal("document", new EventTarget());

const { createCopy, deleteCopy, loadBoard, loadPending, saveBoard } =
  await import("@/offline/copy");
const { pending, startPending, stopPending } =
  await import("@/offline/pending");
const sync = () => pending().send();
const { openBoard } = await import("./board");

const me = { id: "u1", email: "me@example.com", name: "Me" };

// A fake socket: playing back what teammates saved, and the socket opening.
const socket = await vi.hoisted(async () => {
  const changes = new Set<(change: unknown) => void>();
  const opens = new Set<(boardId: string) => void>();
  const updates = new Set<(boardId: string) => void>();
  const on =
    <T>(handlers: Set<T>) =>
    (handler: T) => {
      handlers.add(handler);
      return () => void handlers.delete(handler);
    };
  return {
    joined: [] as string[],
    // A socket opened ahead of the board: when, and what it brought since.
    openedAt: undefined as number | undefined,
    early: null as unknown[] | null,
    receive: (change: unknown) => changes.forEach((handler) => handler(change)),
    rename: (boardId: string) => updates.forEach((handler) => handler(boardId)),
    open: (boardId: string) => opens.forEach((handler) => handler(boardId)),
    module: {
      join(boardId: string) {
        socket.joined.push(boardId);
        return () =>
          void socket.joined.splice(socket.joined.indexOf(boardId), 1);
      },
      onChange: on(changes),
      onOpen: on(opens),
      onUpdated: on(updates),
      openedAt: () => socket.openedAt,
      takeEarly() {
        const early = socket.early;
        socket.early = null;
        return early;
      },
    },
  };
});
vi.mock("@/utils/socket", () => ({ socket: socket.module }));

const loaded: CardType[] = [
  { id: "c1", name: "Todo", description: "", tasks: [] },
];

const createTask = (taskId: string): BoardChange => ({
  type: "createTask",
  boardId: "b1",
  cardId: "c1",
  taskId,
  name: taskId,
});

const task = (id: string) => ({
  id,
  cardId: "c1",
  name: id,
  description: "",
  status: "pending",
});

const taskIds = (cards: { tasks: { id: string }[] }[]) =>
  cards.flatMap((card) => card.tasks.map((task) => task.id));

// What the server has when the board is loaded again.
let serverCards = loaded;
const reload = vi.fn(async (signal: AbortSignal) => {
  signals.push(signal);
  return serverCards;
});
const signals: AbortSignal[] = [];
let board: ReturnType<typeof openBoard>;
let stop: () => void;

beforeEach(async () => {
  fetches.length = 0;
  answer = () => 200;
  network.onLine = true;
  await createCopy(me.id);
  startPending(me);
  await pending().settled();
  serverCards = loaded;
  reload.mockClear();
  socket.openedAt = undefined;
  socket.early = null;
  board = openBoard(me.id, "b1", loaded, reload);
  stop = board.start();
});

afterEach(async () => {
  stop();
  stopPending();
  await deleteCopy(me.id);
});

describe("make", () => {
  it("shows the change at once, then sends it over HTTP", async () => {
    const made = board.make(createTask("t1"));
    expect(taskIds(board.cards())).toEqual(["t1"]);
    expect(fetches).toEqual([]);

    await made;
    expect(fetches.map((f) => f.url)).toEqual(["/api/boards/b1/changes"]);
    expect(await loadPending(me.id)).toEqual([]);
  });

  it("keeps the change as pending offline, and sends it on reconnect", async () => {
    network.onLine = false;
    await board.make(createTask("t1"));

    expect(taskIds(board.cards())).toEqual(["t1"]);
    expect(fetches).toEqual([]);
    expect(await loadPending(me.id)).toHaveLength(1);

    network.onLine = true;
    await sync();
    expect(await loadPending(me.id)).toEqual([]);
    expect(fetches).toHaveLength(1);
  });

  it.each([
    ["can't be reached", "unreachable" as const],
    ["answers with a server error", 503],
  ])("keeps the change as pending when the server %s", async (_, status) => {
    answer = () => status;
    await board.make(createTask("t1"));

    expect(taskIds(board.cards())).toEqual(["t1"]);
    expect(await loadPending(me.id)).toHaveLength(1);
    expect(reload).not.toHaveBeenCalled();

    // Later changes wait behind it, so they still arrive in order.
    answer = () => 200;
    await board.make(createTask("t2"));
    await sync();
    expect(
      fetches.slice(1).map((f) => JSON.parse(f.init.body as string).taskId),
    ).toEqual(["t1", "t2"]);
  });

  it("catches up with the server when the change is dropped", async () => {
    answer = () => 404;
    await board.make(createTask("t1"));

    await vi.waitFor(() => expect(taskIds(board.cards())).toEqual([]));
    expect(reload).toHaveBeenCalledOnce();
    expect(await loadPending(me.id)).toEqual([]);
  });

  it("catches up when a change that waited is dropped later", async () => {
    network.onLine = false;
    await board.make(createTask("t1"));
    expect(reload).not.toHaveBeenCalled();

    answer = () => 404;
    network.onLine = true;
    await sync();
    await vi.waitFor(() => expect(taskIds(board.cards())).toEqual([]));
  });

  it("leaves other boards' drops alone", async () => {
    answer = () => 404;
    await board.make({ ...createTask("t1"), boardId: "b2" });
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(reload).not.toHaveBeenCalled();
  });

  it("sends changes in the order they were made", async () => {
    await Promise.all(
      ["t1", "t2", "t3"].map((id) => board.make(createTask(id))),
    );
    expect(
      fetches.map((f) => JSON.parse(f.init.body as string).taskId),
    ).toEqual(["t1", "t2", "t3"]);
  });
});

describe("teammates' changes", () => {
  it("show on the board they were made on", () => {
    const listener = vi.fn();
    board.subscribe(listener);

    socket.receive(createTask("t1"));
    socket.receive({ ...createTask("t2"), boardId: "b2" });

    expect(taskIds(board.cards())).toEqual(["t1"]);
    expect(listener).toHaveBeenCalledOnce();
  });
});

describe("when the socket opens", () => {
  const catchUp = () => {
    socket.open("b1");
    return vi.waitFor(() => expect(reload).toHaveBeenCalled());
  };

  it("replaces the board with the server's, which may hold changes missed while it was closed", async () => {
    serverCards = [
      { id: "c1", name: "Todo", description: "", tasks: [task("t9")] },
    ];
    await catchUp();
    await vi.waitFor(() => expect(taskIds(board.cards())).toEqual(["t9"]));
  });

  it("keeps changes the server hasn't accepted yet on top", async () => {
    network.onLine = false;
    await board.make(createTask("t1"));
    network.onLine = true;
    answer = () => 503;
    serverCards = [
      { id: "c1", name: "Todo", description: "", tasks: [task("t9")] },
    ];

    await catchUp();
    await vi.waitFor(() =>
      expect(taskIds(board.cards())).toEqual(["t9", "t1"]),
    );
  });

  it.each<Change>([
    { type: "updateBoard", boardId: "b1", name: "Renamed" },
    { type: "favoriteBoard", boardId: "b1", favorite: true },
  ])("keeps the cards while a $type waits", async (change) => {
    await saveBoard(me.id, {
      id: "b1",
      name: "Board",
      description: "",
      owner: me.id,
      members: [me],
      cards: loaded,
    });
    answer = () => 503;
    await pending().make(change);
    await board.make(createTask("t1"));
    serverCards = [
      { id: "c1", name: "Todo", description: "", tasks: [task("t9")] },
    ];

    await catchUp();
    await vi.waitFor(() =>
      expect(taskIds(board.cards())).toEqual(["t9", "t1"]),
    );
    stop();
    await vi.waitFor(async () =>
      expect(taskIds((await loadBoard(me.id, "b1"))!.cards)).toEqual([
        "t9",
        "t1",
      ]),
    );
    expect(await loadPending(me.id)).toHaveLength(2);
  });

  it("waits for a change still on its way to the server", async () => {
    let release = () => {};
    answer = () => 200;
    const gate = new Promise<void>((resolve) => (release = resolve));
    reload.mockImplementationOnce(async () => {
      await gate;
      return serverCards;
    });
    // A change made before the socket opened is saved before the reload.
    const made = board.make(createTask("t1"));
    await catchUp();
    expect(fetches).toHaveLength(1);
    serverCards = [
      { id: "c1", name: "Todo", description: "", tasks: [task("t1")] },
    ];
    release();
    await made;
    await vi.waitFor(() => expect(taskIds(board.cards())).toEqual(["t1"]));
  });

  it("loads again when a change was made while it loaded", async () => {
    let release = () => {};
    const gate = new Promise<void>((resolve) => (release = resolve));
    reload.mockImplementationOnce(async () => {
      await gate;
      return loaded;
    });
    await catchUp();
    await board.make(createTask("t1"));
    serverCards = [
      { id: "c1", name: "Todo", description: "", tasks: [task("t1")] },
    ];
    release();

    await vi.waitFor(() => expect(reload).toHaveBeenCalledTimes(2));
    expect(taskIds(board.cards())).toEqual(["t1"]);
  });

  it("leaves the board as it is when loading it fails", async () => {
    reload.mockRejectedValueOnce(new Error("offline"));
    await board.make(createTask("t1"));
    await catchUp();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(taskIds(board.cards())).toEqual(["t1"]);
  });

  it("loads again for a teammate's rename, and no longer wants the load before", async () => {
    signals.length = 0;
    await catchUp();
    socket.rename("b2");
    socket.rename("b1");
    await vi.waitFor(() => expect(signals).toHaveLength(2));
    expect(signals.map(({ aborted }) => aborted)).toEqual([true, false]);
  });

  it("waits for a drag to end", async () => {
    serverCards = [
      { id: "c1", name: "Todo", description: "", tasks: [task("t9")] },
    ];
    board.hold(true);
    await catchUp();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(taskIds(board.cards())).toEqual([]);

    board.hold(false);
    await vi.waitFor(() => expect(taskIds(board.cards())).toEqual(["t9"]));
  });

  it("doesn't tell anyone when nothing changed", async () => {
    const listener = vi.fn();
    board.subscribe(listener);
    await catchUp();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(listener).not.toHaveBeenCalled();
  });

  it("ignores other boards' sockets", async () => {
    socket.open("b2");
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(reload).not.toHaveBeenCalled();
  });
});

describe("a reload that fails", () => {
  // The board is loaded again at once when its socket opens, and that fails.
  const refuse = async (error: unknown = { init: { status: 503 } }) => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
    vi.spyOn(Math, "random").mockReturnValue(0);
    serverCards = [{ ...loaded[0], tasks: [task("missed")] } as CardType];
    reload.mockRejectedValue(error);
    socket.openedAt = 100;
    socket.open("b1");
    await reloads(1);
  };
  const free = () => reload.mockImplementation(async () => serverCards);
  // Real time has to pass for the device's storage.
  const settle = () => new Promise((resolve) => setImmediate(resolve));
  const reloads = async (count: number) => {
    for (let n = 0; n < 20; n++) await settle();
    expect(reload).toHaveBeenCalledTimes(count);
  };
  const back = () => window.dispatchEvent(new Event("focus"));

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    free();
  });

  it("is tried again after growing waits, until the board is up to date", async () => {
    await refuse();
    vi.advanceTimersByTime(1_999);
    await reloads(1);
    vi.advanceTimersByTime(1);
    await reloads(2);
    vi.advanceTimersByTime(3_999);
    await reloads(2);
    free();
    vi.advanceTimersByTime(1);
    await reloads(3);
    expect(taskIds(board.cards())).toEqual(["missed"]);
    vi.advanceTimersByTime(60_000);
    back();
    await reloads(3);
  });

  it("is tried at once when the person returns", async () => {
    await refuse();
    free();
    back();
    await reloads(2);
    expect(taskIds(board.cards())).toEqual(["missed"]);
  });

  it("is tried again later when changes keep overtaking it", async () => {
    await refuse();
    reload.mockImplementation(async () => {
      const answer = serverCards;
      socket.receive(createTask(crypto.randomUUID()));
      return answer;
    });
    vi.advanceTimersByTime(2_000);
    await reloads(1 + 3);
    expect(taskIds(board.cards())).not.toContain("missed");
    free();
    vi.advanceTimersByTime(4_000);
    await reloads(1 + 3 + 1);
    expect(taskIds(board.cards())).toEqual(["missed"]);
  });

  it.each([
    ["was deleted", 404],
    ["is no longer theirs", 403],
  ])("isn't tried again when the board %s", async (_, status) => {
    await refuse({ init: { status } });
    vi.advanceTimersByTime(60_000);
    back();
    await reloads(1);
  });

  it("waits for the person to return while someone else is signed in", async () => {
    await refuse(new Response(null, { status: 302 }));
    vi.advanceTimersByTime(60_000);
    await reloads(1);
    back();
    await reloads(2);
  });

  it("is left to the socket's opening while that is closed", async () => {
    await refuse();
    socket.openedAt = undefined;
    vi.advanceTimersByTime(60_000);
    await reloads(1);
  });

  it("isn't tried again once the board is closed", async () => {
    await refuse();
    stop();
    vi.advanceTimersByTime(60_000);
    back();
    await reloads(1);
  });
});

describe("a socket opened ahead of the board", () => {
  const reopen = (fetchedAt?: number) => {
    stop();
    board = openBoard(me.id, "b1", loaded, reload, fetchedAt);
    stop = board.start();
  };
  const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

  it("misses nothing when it opened before the board was read", async () => {
    socket.openedAt = 100;
    socket.early = [createTask("t1")];
    reopen(200);
    await settle();
    expect(reload).not.toHaveBeenCalled();
    // What it brought before the board opened still shows.
    expect(taskIds(board.cards())).toEqual(["t1"]);
  });

  it("catches up when it opened after the board was read", async () => {
    socket.openedAt = 300;
    socket.early = [];
    reopen(200);
    await vi.waitFor(() => expect(reload).toHaveBeenCalledOnce());
  });

  it("catches up when the board came from the Offline copy", async () => {
    socket.openedAt = 100;
    socket.early = [];
    reopen(undefined);
    await vi.waitFor(() => expect(reload).toHaveBeenCalledOnce());
  });

  it("catches up when it wasn't opened early, so changes may have gone by", async () => {
    socket.openedAt = 100;
    reopen(200);
    await vi.waitFor(() => expect(reload).toHaveBeenCalledOnce());
  });

  it("still catches up each time it opens again", async () => {
    socket.openedAt = 100;
    socket.early = [];
    reopen(200);
    socket.open("b1");
    await vi.waitFor(() => expect(reload).toHaveBeenCalledOnce());
  });
});

describe("the Offline copy", () => {
  it("keeps what's on screen once the board closes", async () => {
    await saveBoard(me.id, {
      id: "b1",
      name: "Board",
      description: "",
      owner: me.id,
      members: [me],
      cards: loaded,
    });
    socket.receive(createTask("t1"));
    stop();

    await vi.waitFor(async () =>
      expect(taskIds((await loadBoard(me.id, "b1"))!.cards)).toEqual(["t1"]),
    );
  });
});

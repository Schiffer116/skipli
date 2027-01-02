import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import type { BoardChange } from "@/offline/changes";

// What the server says about the board when a socket drops.
let boardStatus = 200;
// Holds the server's answers back until it is called.
let answer: (() => void) | null = null;
const holdAnswers = () => {
  const held = new Promise<void>((resolve) => (answer = resolve));
  answers = held;
};
let answers: Promise<void> | null = null;
// Whom each request was made for.
const owners: unknown[] = [];
const requested: string[] = [];
// Who the server says has the board open.
let presenceBody: unknown[] = [];
vi.mock("@/utils/apiFetch", () => ({
  ANSWER_LIMIT: 15_000,
  apiFetch: async (
    url: string,
    { owner, answerWithin }: { owner: string | null; answerWithin?: number },
  ) => {
    owners.push(owner);
    requested.push(url);
    await Promise.race([
      answers,
      new Promise((_, reject) => {
        if (answers && answerWithin) setTimeout(reject, answerWithin);
      }),
    ]);
    return new Response(
      url.endsWith("/presence") ? JSON.stringify(presenceBody) : "",
      {
        status: boardStatus,
      },
    );
  },
}));

// The changes this app made, as its Pending changes know them.
vi.mock("@/offline/pending", () => ({
  isOwnChange: (id: string) => id === "mine",
}));

// A browser WebSocket the test plays the server for.
class FakeWebSocket {
  static OPEN = 1;
  static all: FakeWebSocket[] = [];
  readyState = 0;
  sent: unknown[] = [];
  onopen?: () => void;
  onmessage?: (e: { data: string }) => void;
  onclose?: () => void;

  url: string;

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.all.push(this);
  }
  send(data: string) {
    this.sent.push(JSON.parse(data));
  }
  close() {
    if (this.readyState === 3) return;
    this.readyState = 3;
    this.onclose?.();
  }
  // Server side:
  accept() {
    this.readyState = 1;
    this.onopen?.();
  }
  reply(message: unknown) {
    this.onmessage?.({ data: JSON.stringify(message) });
  }
}

vi.stubGlobal("WebSocket", FakeWebSocket);
vi.stubGlobal("location", { protocol: "https:", host: "skipli.test" });
const navigator = { onLine: true };
vi.stubGlobal("navigator", navigator);
vi.stubGlobal("window", new EventTarget());
const page = Object.assign(new EventTarget(), { visibilityState: "visible" });
vi.stubGlobal("document", page);
const show = (visibilityState: "visible" | "hidden") => {
  page.visibilityState = visibilityState;
  page.dispatchEvent(new Event("visibilitychange"));
};

const createTask: BoardChange = {
  type: "createTask",
  boardId: "b1",
  cardId: "c1",
  taskId: "t1",
  name: "Ship",
};

let socket: typeof import("./socket").socket;
const leaves: (() => void)[] = [];
const join = (boardId: string) => {
  const leave = socket.join(boardId, "alice");
  leaves.push(leave);
  return leave;
};
const last = () => FakeWebSocket.all.at(-1)!;
const flush = () => vi.advanceTimersByTimeAsync(0);

beforeEach(async () => {
  vi.useFakeTimers();
  vi.resetModules();
  FakeWebSocket.all = [];
  boardStatus = 200;
  answers = null;
  navigator.onLine = true;
  page.visibilityState = "visible";
  // Nothing taken off the waits.
  vi.spyOn(Math, "random").mockReturnValue(0);
  owners.length = 0;
  requested.length = 0;
  presenceBody = [];
  ({ socket } = await import("./socket"));
});

afterEach(() => {
  leaves.splice(0).forEach((leave) => leave());
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("a board's socket", () => {
  it("opens on its board", () => {
    join("b1");
    expect(last().url).toBe("wss://skipli.test/api/ws?boardId=b1&owner=alice");
  });

  it("passes on teammates' changes", () => {
    const received = vi.fn();
    socket.onChange(received);
    join("b1");
    last().accept();
    last().reply({ type: "change", id: "theirs", change: createTask });
    expect(received).toHaveBeenCalledWith(createTask);
  });

  it("ignores the broadcast of a change this app made", () => {
    const received = vi.fn();
    const updated = vi.fn();
    socket.onChange(received);
    socket.onUpdated(updated);
    join("b1");
    last().accept();

    const id = "mine";
    last().reply({ type: "change", id, change: createTask });
    last().reply({ type: "board", id, board: { name: "A", description: "" } });
    expect(received).not.toHaveBeenCalled();
    expect(updated).not.toHaveBeenCalled();
  });

  it("passes on renames and deletions of the board", () => {
    const updated = vi.fn();
    const deleted = vi.fn();
    socket.onUpdated(updated);
    socket.onDeleted(deleted);
    join("b1");
    last().accept();

    last().reply({
      type: "board",
      board: { name: "Plans", description: "Q4" },
    });
    expect(updated.mock.calls).toEqual([
      ["b1", { name: "Plans", description: "Q4" }],
    ]);
    last().reply({ type: "deleted" });
    expect(deleted).toHaveBeenCalledWith("b1", "alice");
  });

  it("tells this person's removal from someone else's", () => {
    const removed = vi.fn();
    const memberRemoved = vi.fn();
    socket.onRemoved(removed);
    socket.onMemberRemoved(memberRemoved);
    join("b1");
    last().accept();

    last().reply({ type: "memberRemoved", member: "bob" });
    expect(memberRemoved.mock.calls).toEqual([["b1", "bob"]]);
    expect(removed).not.toHaveBeenCalled();
    last().reply({ type: "memberRemoved", member: "alice" });
    expect(memberRemoved).toHaveBeenCalledOnce();
    expect(removed.mock.calls).toEqual([["b1", "alice"]]);
  });

  it("says that this person was removed when it finds out on reconnecting", async () => {
    const removed = vi.fn();
    socket.onRemoved(removed);
    join("b1");
    last().accept();
    boardStatus = 403;
    last().close();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(removed.mock.calls).toEqual([["b1", "alice"]]);
    expect(FakeWebSocket.all).toHaveLength(1);
  });

  it("pings every few minutes so API Gateway doesn't close it as idle", async () => {
    join("b1");
    last().accept();
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    expect(last().sent).toEqual([{ action: "ping" }, { action: "ping" }]);
  });

  it("reconnects after it drops, and says each time it opens", async () => {
    const opened = vi.fn();
    socket.onOpen(opened);
    join("b1");
    last().accept();
    last().close();

    await vi.advanceTimersByTimeAsync(3_000);
    expect(FakeWebSocket.all).toHaveLength(2);
    last().accept();
    expect(opened.mock.calls).toEqual([["b1"], ["b1"]]);
  });

  it("says the board was deleted when it's gone on reconnecting, and stops", async () => {
    const deleted = vi.fn();
    socket.onDeleted(deleted);
    join("b1");
    last().accept();
    boardStatus = 404;
    last().close();
    await vi.advanceTimersByTimeAsync(2_000);

    expect(deleted).toHaveBeenCalledWith("b1", "alice");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(FakeWebSocket.all).toHaveLength(1);
  });

  it("makes every request for the person whose board it is", async () => {
    join("b1");
    last().accept();
    last().close();
    await vi.advanceTimersByTimeAsync(3_000);
    expect(owners).toEqual(["alice", "alice"]);
    expect(FakeWebSocket.all.map(({ url }) => url)).toEqual(
      Array(2).fill("wss://skipli.test/api/ws?boardId=b1&owner=alice"),
    );
  });

  it("stops reconnecting once the person is no longer a member", async () => {
    join("b1");
    last().accept();
    boardStatus = 403;
    last().close();
    await vi.advanceTimersByTimeAsync(60_000);
    window.dispatchEvent(new Event("focus"));
    await flush();
    expect(FakeWebSocket.all).toHaveLength(1);
    expect(owners).toHaveLength(2);
  });

  it("is shared, and closes once nobody needs it", () => {
    const leaveA = join("b1");
    const leaveB = join("b1");
    expect(FakeWebSocket.all).toHaveLength(1);
    leaveA();
    expect(last().readyState).not.toBe(3);
    leaveB();
    expect(last().readyState).toBe(3);
  });
});

describe("a lost or refused socket", () => {
  // Refuses each try, and says how long after the one before it came.
  const waits = async (count: number) => {
    const waits: number[] = [];
    while (waits.length < count) {
      const opened = FakeWebSocket.all.length;
      const begun = Date.now();
      last().close();
      while (FakeWebSocket.all.length === opened) {
        await vi.advanceTimersByTimeAsync(100);
      }
      waits.push(Date.now() - begun);
    }
    return waits;
  };

  // Refused often enough that the next try is far away.
  const waitsRefused = async () => {
    last().close();
    await vi.advanceTimersByTimeAsync(2_000 + 4_000 + 8_000);
  };

  it("waits longer each time in a row, up to a limit", async () => {
    join("b1");
    expect(await waits(6)).toEqual([
      2_000, 4_000, 8_000, 16_000, 30_000, 30_000,
    ]);
  });

  it("takes up to half off each wait at random", async () => {
    vi.mocked(Math.random).mockReturnValue(1);
    join("b1");
    expect(await waits(5)).toEqual([1_000, 2_000, 4_000, 8_000, 15_000]);
  });

  it("starts again with a short wait once it was open for a while", async () => {
    join("b1");
    await waits(4);
    last().accept();
    await vi.advanceTimersByTimeAsync(30_000);
    expect(await waits(1)).toEqual([2_000]);
  });

  it("keeps waiting longer while each is lost right after opening", async () => {
    join("b1");
    await waits(2);
    last().accept();
    expect(await waits(1)).toEqual([8_000]);
  });

  it("never reads the whole board just to try", async () => {
    join("b1");
    await waits(3);
    expect(requested).toEqual(Array(3).fill("/api/boards/b1/presence"));
  });

  it("isn't opened while the server refuses the board", async () => {
    join("b1");
    boardStatus = 503;
    last().close();
    await vi.advanceTimersByTimeAsync(2_000 + 4_000 + 8_000);
    expect(owners).toHaveLength(3);
    expect(FakeWebSocket.all).toHaveLength(1);
    boardStatus = 200;
    await vi.advanceTimersByTimeAsync(16_000);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it.each([
    ["returns to the tab", () => show("visible")],
    ["returns to the window", () => window.dispatchEvent(new Event("focus"))],
    ["is online again", () => window.dispatchEvent(new Event("online"))],
  ])("is tried at once when the person %s", async (_, comeBack) => {
    join("b1");
    await waits(4);
    last().close();
    show("hidden");
    await flush();
    expect(FakeWebSocket.all).toHaveLength(5);
    comeBack();
    await flush();
    expect(FakeWebSocket.all).toHaveLength(6);
    // The wait it cut short is over, and an open socket is left alone.
    last().accept();
    comeBack();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(FakeWebSocket.all).toHaveLength(6);
  });

  it.each([
    ["someone else is signed in", 412],
    ["the server is busy", 503],
  ])(
    "is tried once more when the person returned during a try that says %s",
    async (_, status) => {
      join("b1");
      holdAnswers();
      last().close();
      await vi.advanceTimersByTimeAsync(2_000);
      expect(requested).toHaveLength(1);
      show("visible");
      show("visible");
      await flush();
      expect(requested).toHaveLength(1);

      boardStatus = status;
      answers = null;
      answer!();
      await flush();
      expect(requested).toHaveLength(2);
      await vi.advanceTimersByTimeAsync(1_900);
      expect(requested).toHaveLength(2);
    },
  );

  it("is tried once more when the person returned while it was being refused", async () => {
    join("b1");
    show("visible");
    last().close();
    await flush();
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("takes the events of one return for one", async () => {
    join("b1");
    boardStatus = 412;
    last().close();
    await vi.advanceTimersByTimeAsync(2_000);
    requested.length = 0;
    show("visible");
    window.dispatchEvent(new Event("focus"));
    await vi.advanceTimersByTimeAsync(10_000);
    expect(requested).toHaveLength(1);
  });

  it("remembers a return while the server was asked, if the socket is refused", async () => {
    join("b1");
    holdAnswers();
    last().close();
    await vi.advanceTimersByTimeAsync(2_000);
    show("visible");
    answers = null;
    answer!();
    await flush();
    expect(FakeWebSocket.all).toHaveLength(2);
    last().close();
    await flush();
    expect(FakeWebSocket.all).toHaveLength(3);
  });

  it("is tried again when the connection comes back right after the person", async () => {
    join("b1");
    boardStatus = 503;
    navigator.onLine = false;
    last().close();
    show("visible");
    await flush();
    expect(requested).toHaveLength(1);

    await vi.advanceTimersByTimeAsync(300);
    boardStatus = 200;
    navigator.onLine = true;
    window.dispatchEvent(new Event("online"));
    await vi.advanceTimersByTimeAsync(1_699);
    expect(requested).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(requested).toHaveLength(2);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("isn't tried for a return from before it opened", async () => {
    join("b1");
    show("visible");
    last().accept();
    await flush();
    requested.length = 0;
    last().close();
    await vi.advanceTimersByTimeAsync(1_900);
    expect(requested).toHaveLength(0);
  });

  it("is tried at most every 2 seconds however often the person returns", async () => {
    join("b1");
    boardStatus = 503;
    await waitsRefused();
    requested.length = 0;
    for (let n = 0; n < 39; n++) {
      show("hidden");
      show("visible");
      await vi.advanceTimersByTimeAsync(100);
    }
    expect(requested).toHaveLength(2);
    // The last return isn't forgotten.
    await vi.advanceTimersByTimeAsync(100);
    expect(requested).toHaveLength(3);
  });

  it("waits for the connection while offline", async () => {
    join("b1");
    navigator.onLine = false;
    last().close();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(owners).toHaveLength(0);
    navigator.onLine = true;
    window.dispatchEvent(new Event("online"));
    await flush();
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("waits for the person to come back while someone else is signed in", async () => {
    join("b1");
    boardStatus = 412;
    last().close();
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    expect(owners).toHaveLength(1);

    show("visible");
    await flush();
    expect(owners).toHaveLength(2);
    expect(FakeWebSocket.all).toHaveLength(1);

    boardStatus = 200;
    await vi.advanceTimersByTimeAsync(2_000);
    show("visible");
    await flush();
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("is left alone once its board is closed", async () => {
    const leave = join("b1");
    last().close();
    leave();
    window.dispatchEvent(new Event("focus"));
    await vi.advanceTimersByTimeAsync(60_000);
    expect(owners).toHaveLength(0);
    expect(FakeWebSocket.all).toHaveLength(1);
  });
});

describe("the heartbeat", () => {
  const pings = (ws: FakeWebSocket) => ws.sent.length;
  const pong = () => last().reply({ type: "pong" });
  const ann = { id: "u1", name: "Ann", email: "ann@example.com" };
  const minutes = (count: number) =>
    vi.advanceTimersByTimeAsync(count * 60_000);

  // Open, with a server that answers pings, and quiet for a minute.
  const openQuietly = async () => {
    presenceBody = [ann];
    join("b1");
    const ws = last();
    ws.accept();
    pong();
    await minutes(1);
    requested.length = 0;
    return ws;
  };
  // The person returns to a socket that has died without closing.
  const findSilent = async () => {
    const silent = await openQuietly();
    show("visible");
    expect(pings(silent)).toBe(2);
    await vi.advanceTimersByTimeAsync(3_000);
    return silent;
  };

  it("leaves a socket alone that answers when the person returns", async () => {
    const ws = await openQuietly();
    show("visible");
    window.dispatchEvent(new Event("focus"));
    expect(pings(ws)).toBe(2);
    await vi.advanceTimersByTimeAsync(2_900);
    pong();
    await minutes(1);
    expect(FakeWebSocket.all).toHaveLength(1);
    expect(requested).toEqual([]);
  });

  it("takes any message for an answer", async () => {
    const ws = await openQuietly();
    show("visible");
    ws.reply({ type: "change", id: "theirs", change: createTask });
    await minutes(1);
    expect(FakeWebSocket.all).toHaveLength(1);
  });

  it("doesn't ask when something came just before", async () => {
    const ws = await openQuietly();
    ws.reply({ type: "change", id: "theirs", change: createTask });
    await vi.advanceTimersByTimeAsync(9_000);
    show("visible");
    expect(pings(ws)).toBe(1);
  });

  it("replaces a silent socket once the next one is open", async () => {
    const opened = vi.fn();
    const heard = vi.fn();
    socket.onOpen(opened);
    const silent = await findSilent();
    socket.onPresence(heard);
    expect(requested).toEqual(["/api/boards/b1/presence"]);
    expect(FakeWebSocket.all).toHaveLength(2);
    expect(silent.readyState).toBe(1);

    last().accept();
    expect(silent.readyState).toBe(3);
    expect(opened).toHaveBeenCalledTimes(2);
    await flush();
    // Nobody disappears meanwhile.
    expect(heard.mock.calls).toEqual([["b1", [ann]]]);
    pong();
    await minutes(4);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("finds a silent socket by the regular ping too", async () => {
    await openQuietly();
    await minutes(4);
    await vi.advanceTimersByTimeAsync(3_000);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("applies a change both sockets bring only once", async () => {
    const received = vi.fn();
    socket.onChange(received);
    const silent = await findSilent();
    const message = { type: "change", id: "theirs", change: createTask };
    silent.reply(message);
    last().accept();
    last().reply(message);
    expect(received).toHaveBeenCalledOnce();
    last().reply({ ...message, id: "another" });
    expect(received).toHaveBeenCalledTimes(2);
  });

  it("applies a change that a teammate's app sent again", async () => {
    const received = vi.fn();
    socket.onChange(received);
    const silent = await findSilent();
    const message = { type: "change", id: "theirs", change: createTask };
    silent.reply(message);
    silent.reply(message);
    expect(received).toHaveBeenCalledTimes(2);
    last().accept();
    await minutes(1);
    last().reply(message);
    expect(received).toHaveBeenCalledTimes(3);
  });

  it("keeps the socket while the server refuses another, and takes it back once heard", async () => {
    const received = vi.fn();
    socket.onChange(received);
    boardStatus = 503;
    const slow = await findSilent();
    expect(FakeWebSocket.all).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(requested).toHaveLength(2);

    slow.reply({ type: "change", id: "theirs", change: createTask });
    expect(received).toHaveBeenCalledOnce();
    await minutes(1);
    expect(requested).toHaveLength(2);
    expect(FakeWebSocket.all).toHaveLength(1);
    expect(slow.readyState).toBe(1);
  });

  it("doesn't open another when the socket is heard while the server is asked", async () => {
    const slow = await openQuietly();
    holdAnswers();
    show("visible");
    await vi.advanceTimersByTimeAsync(3_000);
    slow.reply({ type: "pong" });
    answers = null;
    answer!();
    await minutes(1);
    expect(FakeWebSocket.all).toHaveLength(1);
  });

  it("tries again when the next socket is refused", async () => {
    const silent = await findSilent();
    last().close();
    expect(silent.readyState).toBe(1);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(FakeWebSocket.all).toHaveLength(3);
    last().accept();
    expect(silent.readyState).toBe(3);
  });

  it("goes on with one replacement when the silent socket closes meanwhile", async () => {
    const silent = await findSilent();
    silent.close();
    await vi.advanceTimersByTimeAsync(14_000);
    expect(FakeWebSocket.all).toHaveLength(2);
    last().close();
    await vi.advanceTimersByTimeAsync(2_000);
    expect(FakeWebSocket.all).toHaveLength(3);
  });

  it.each([
    ["the server closed the connection", (ws: FakeWebSocket) => ws.close()],
    ["the connection fell silent", () => show("visible")],
  ])(
    "opens no other for someone removed when %s, and says so",
    async (_, end) => {
      const removed = vi.fn(() => {
        // By then nothing of the board is left open.
        expect(ws.readyState).toBe(3);
        expect(socket.presentAt("b1")).toEqual([]);
      });
      socket.onRemoved(removed);
      const ws = await openQuietly();
      boardStatus = 403;
      end(ws);
      await minutes(10);
      show("visible");
      await minutes(10);
      expect(requested).toHaveLength(1);
      expect(FakeWebSocket.all).toHaveLength(1);
      expect(ws.readyState).toBe(3);
      expect(socket.presentAt("b1")).toEqual([]);
      expect(removed.mock.calls).toEqual([["b1", "alice"]]);
    },
  );

  it("never replaces a socket whose server answers no ping, as older ones", async () => {
    join("b1");
    last().accept();
    requested.length = 0;
    for (let n = 0; n < 6; n++) {
      await minutes(5);
      show("visible");
    }
    await minutes(1);
    // Only the regular pings.
    expect(pings(last())).toBe(1 + 6);
    expect(FakeWebSocket.all).toHaveLength(1);
    expect(requested.length).toBeLessThanOrEqual(1);
  });

  it("replaces a socket at most once after a change to an older server", async () => {
    await findSilent();
    last().accept();
    for (let n = 0; n < 6; n++) {
      await minutes(5);
      show("visible");
    }
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("asks again when the device slept while it waited", async () => {
    const ws = await openQuietly();
    show("visible");
    vi.setSystemTime(Date.now() + 60 * 60_000);
    await vi.advanceTimersByTimeAsync(3_000);
    expect(pings(ws)).toBe(3);
    expect(FakeWebSocket.all).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(3_000);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("ends with the board", async () => {
    const silent = await findSilent();
    leaves.splice(0).forEach((leave) => leave());
    expect(silent.readyState).toBe(3);
    expect(last().readyState).toBe(3);
    await minutes(10);
    show("visible");
    expect(pings(silent)).toBe(2);
    expect(FakeWebSocket.all).toHaveLength(2);
  });
});

describe("a question without an answer", () => {
  const seconds = (count: number) => vi.advanceTimersByTimeAsync(count * 1000);
  const answerNow = async () => {
    answers = null;
    answer!();
    await flush();
  };

  // Lost, and asked about over a connection that has died.
  const loseIt = async () => {
    join("b1");
    last().accept();
    await flush();
    requested.length = 0;
    holdAnswers();
    last().close();
    await seconds(2);
    expect(requested).toHaveLength(1);
  };
  // Silent, and asked about the same way.
  const fallSilent = async () => {
    join("b1");
    const silent = last();
    silent.accept();
    silent.reply({ type: "pong" });
    await seconds(60);
    requested.length = 0;
    holdAnswers();
    show("visible");
    await seconds(3);
    expect(requested).toHaveLength(1);
    return silent;
  };

  it.each([
    ["lost", loseIt],
    ["silent", fallSilent],
  ])("doesn't hold up the next socket of a %s one", async (_, lose) => {
    await lose();
    await seconds(2.9);
    expect(FakeWebSocket.all).toHaveLength(1);
    await seconds(0.1);
    expect(FakeWebSocket.all).toHaveLength(2);
    last().accept();
    await answerNow();
    await seconds(60);
    expect(FakeWebSocket.all).toHaveLength(2);
    expect(last().readyState).toBe(1);
  });

  it("opens one socket when the answer takes as long as a Lambda's start", async () => {
    await loseIt();
    await seconds(1.5);
    await answerNow();
    await seconds(10);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("opens no second one when the answer comes while it opens", async () => {
    await loseIt();
    await seconds(3);
    await answerNow();
    await seconds(3);
    expect(FakeWebSocket.all).toHaveLength(2);
    // Refused after all: the usual wait, then asked again.
    requested.length = 0;
    last().close();
    await seconds(5);
    expect(requested).toHaveLength(1);
  });

  it.each([
    ["lost", loseIt],
    ["silent", fallSilent],
  ])(
    "leaves it to the answer when the next socket of a %s one is refused",
    async (_, lose) => {
      const removed = vi.fn();
      socket.onRemoved(removed);
      await lose();
      await seconds(3);
      last().close();
      await seconds(5);
      // Nothing is tried meanwhile.
      expect(FakeWebSocket.all).toHaveLength(2);
      expect(requested).toHaveLength(1);
      boardStatus = 403;
      await answerNow();
      expect(removed).toHaveBeenCalledOnce();
      await seconds(60);
      expect(FakeWebSocket.all).toHaveLength(2);
      expect(FakeWebSocket.all.every((ws) => ws.readyState === 3)).toBe(true);
    },
  );

  it("closes the socket still opening when the answer is that the person was removed", async () => {
    const silent = await fallSilent();
    await seconds(3);
    boardStatus = 403;
    await answerNow();
    expect(silent.readyState).toBe(3);
    expect(last().readyState).toBe(3);
    await seconds(60);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  // Counts the sockets neither closed nor refused.
  const left = () => FakeWebSocket.all.filter((ws) => ws.readyState !== 3);

  it("gives up a socket that doesn't open, and tries again after the usual wait", async () => {
    join("b1");
    await seconds(14.9);
    expect(last().readyState).toBe(0);
    await seconds(0.1);
    expect(last().readyState).toBe(3);
    expect(requested).toHaveLength(0);
    await seconds(2);
    expect(requested).toHaveLength(1);
    expect(left()).toHaveLength(1);
    last().accept();
    await seconds(60);
    expect(last().readyState).toBe(1);
  });

  it("gives up one that doesn't open beside an open one just the same", async () => {
    const silent = await fallSilent();
    await answerNow();
    holdAnswers();
    await seconds(15);
    expect(FakeWebSocket.all[1].readyState).toBe(3);
    expect(silent.readyState).toBe(1);
    await seconds(5);
    expect(FakeWebSocket.all).toHaveLength(3);
  });

  it.each([
    ["lost", loseIt],
    ["silent", fallSilent],
  ])(
    "opens another instead of one opening for long once a %s one may be replaced",
    async (_, lose) => {
      await lose();
      await seconds(3);
      const stuck = last();
      await seconds(5);
      await answerNow();
      expect(stuck.readyState).toBe(3);
      expect(FakeWebSocket.all).toHaveLength(3);
      last().accept();
      await seconds(60);
      expect(left()).toEqual([last()]);
      expect(FakeWebSocket.all).toHaveLength(3);
    },
  );

  it.each([
    ["lost", loseIt],
    ["silent", fallSilent],
  ])(
    "opens another instead of one opening for long once the question about a %s one is given up",
    async (_, lose) => {
      await lose();
      await seconds(3);
      const stuck = last();
      await seconds(11.9);
      expect(FakeWebSocket.all).toHaveLength(2);
      await seconds(0.1);
      expect(stuck.readyState).toBe(3);
      expect(FakeWebSocket.all).toHaveLength(3);
      last().accept();
      await seconds(60);
      expect(left()).toEqual([last()]);
      expect(FakeWebSocket.all).toHaveLength(3);
      expect(requested.filter((url) => url.endsWith("/presence"))).toHaveLength(
        2,
      );
    },
  );

  it("asks again after the usual wait when that one doesn't open either", async () => {
    await loseIt();
    await seconds(15);
    expect(requested).toHaveLength(1);
    await seconds(4);
    expect(requested).toHaveLength(2);
    await seconds(3);
    expect(FakeWebSocket.all).toHaveLength(4);
    expect(left()).toEqual([last()]);
  });

  it.each([0.5, 5])(
    "keeps the one heard %s s after that, and leaves none behind",
    async (after) => {
      const slow = await fallSilent();
      await seconds(15);
      expect(FakeWebSocket.all).toHaveLength(3);
      await seconds(after);
      const opened = FakeWebSocket.all.length;
      slow.reply({ type: "pong" });
      await seconds(60);
      expect(FakeWebSocket.all).toHaveLength(opened);
      expect(left()).toEqual([slow]);
      leaves.splice(0).forEach((leave) => leave());
      expect(left()).toHaveLength(0);
    },
  );

  it("leaves one that began opening just before a few seconds more", async () => {
    await loseIt();
    await seconds(3);
    const opening = last();
    await seconds(1);
    await answerNow();
    await seconds(3.9);
    expect(opening.readyState).toBe(0);
    await seconds(0.1);
    expect(opening.readyState).toBe(3);
    expect(FakeWebSocket.all).toHaveLength(3);
    last().accept();
    await seconds(60);
    expect(left()).toEqual([last()]);
  });

  it.each([1, 5])(
    "keeps the one heard meanwhile when the answer comes %i s after another began opening",
    async (age) => {
      const slow = await fallSilent();
      await seconds(3);
      slow.reply({ type: "pong" });
      await seconds(age);
      await answerNow();
      await seconds(60);
      expect(FakeWebSocket.all).toHaveLength(2);
      expect(left()).toEqual([slow]);
      slow.reply({ type: "pong" });
      leaves.splice(0).forEach((leave) => leave());
      expect(left()).toHaveLength(0);
    },
  );

  it("leaves no socket behind when someone else is signed in", async () => {
    await loseIt();
    await seconds(3);
    boardStatus = 412;
    await answerNow();
    expect(left()).toHaveLength(0);
    boardStatus = 200;
    holdAnswers();
    show("visible");
    await seconds(3);
    last().accept();
    await answerNow();
    expect(left()).toHaveLength(1);
    leaves.splice(0).forEach((leave) => leave());
    expect(left()).toHaveLength(0);
  });

  it("is given up, and asked again", async () => {
    await loseIt();
    await seconds(3);
    last().close();
    await seconds(12);
    expect(requested).toHaveLength(1);
    await seconds(4);
    expect(requested).toHaveLength(2);
  });

  it("keeps the socket that is heard meanwhile, and asks no more", async () => {
    const slow = await fallSilent();
    slow.reply({ type: "pong" });
    await seconds(60);
    expect(FakeWebSocket.all).toHaveLength(1);
    expect(requested).toHaveLength(1);
  });

  it("opens nothing once the board is closed", async () => {
    await loseIt();
    leaves.splice(0).forEach((leave) => leave());
    await seconds(60);
    expect(FakeWebSocket.all).toHaveLength(1);
  });
});

describe("a socket opened ahead of its board", () => {
  it("keeps what it brings until the board takes it", () => {
    leaves.push(socket.joinEarly("b1", "alice"));
    last().accept();
    last().reply({ type: "change", id: "theirs", change: createTask });

    expect(socket.takeEarly("b1")).toEqual([createTask]);
    expect(socket.takeEarly("b1")).toBeNull();
  });

  it.each([
    { type: "board", board: { name: "Renamed" } },
    { type: "memberRemoved", member: "bob" },
  ])("lets the board load again after a $type it missed", (message) => {
    leaves.push(socket.joinEarly("b1", "alice"));
    last().accept();
    last().reply(message);
    last().reply({ type: "change", change: createTask });
    expect(socket.takeEarly("b1")).toBeNull();
  });

  it("says when it opened, while it's open", () => {
    const now = vi.spyOn(performance, "now").mockReturnValue(42);
    leaves.push(socket.joinEarly("b1", "alice"));
    expect(socket.openedAt("b1")).toBeUndefined();
    last().accept();
    expect(socket.openedAt("b1")).toBe(42);
    last().close();
    expect(socket.openedAt("b1")).toBeUndefined();
    now.mockRestore();
  });

  it("stays open once its board joins", async () => {
    socket.joinEarly("b1", "alice");
    join("b1");
    last().accept();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(last().readyState).toBe(FakeWebSocket.OPEN);
  });

  it("closes after a while when no board joins", async () => {
    socket.joinEarly("b1", "alice");
    last().accept();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(last().readyState).toBe(3);
    expect(socket.takeEarly("b1")).toBeNull();
  });

  it("closes at once when the board doesn't load", () => {
    const leave = socket.joinEarly("b1", "alice");
    last().accept();
    leave();
    expect(last().readyState).toBe(3);
  });
});

describe("Presence", () => {
  const ann = { id: "u1", name: "Ann", email: "ann@example.com" };
  const bo = { id: "u2", name: "Bo", email: "bo@example.com" };

  it("reads who is here when the socket opens", async () => {
    const heard = vi.fn();
    socket.onPresence(heard);
    presenceBody = [ann];
    join("b1");
    last().accept();
    await flush();
    expect(heard).toHaveBeenCalledExactlyOnceWith("b1", [ann]);
  });

  it("follows the people coming and going", () => {
    const heard = vi.fn();
    socket.onPresence(heard);
    join("b1");
    last().accept();
    last().reply({ type: "presence", people: [ann, bo] });
    last().reply({ type: "presence" });
    expect(heard).toHaveBeenNthCalledWith(1, "b1", [ann, bo]);
    expect(heard).toHaveBeenNthCalledWith(2, "b1", []);
  });

  it("drops a list read that a push overtook", async () => {
    const heard = vi.fn();
    socket.onPresence(heard);
    presenceBody = [ann];
    join("b1");
    last().accept();
    last().reply({ type: "presence", people: [ann, bo] });
    await flush();
    expect(heard).toHaveBeenCalledExactlyOnceWith("b1", [ann, bo]);
  });

  it("keeps the latest list for a listener that comes late", async () => {
    presenceBody = [ann];
    join("b1");
    last().accept();
    await flush();
    expect(socket.presentAt("b1")).toEqual([ann]);
    last().close();
    expect(socket.presentAt("b1")).toEqual([]);
  });

  it("shows nobody while the socket is down", () => {
    const heard = vi.fn();
    join("b1");
    last().accept();
    socket.onPresence(heard);
    last().close();
    expect(heard).toHaveBeenCalledExactlyOnceWith("b1", []);
  });
});

// A server of our own names the board in each message, and lets an open
// WebSocket have more of them. API Gateway does neither: everything above.
describe("one WebSocket for the tab's boards", () => {
  const people = (boardId: string) => ({
    type: "presence",
    boardId,
    people: [{ id: "alice", name: "Alice", email: "a@b.c" }],
  });
  const sent = (ws: FakeWebSocket, action: string) =>
    ws.sent.filter((m) => (m as { action: string }).action === action) as {
      action: string;
      boardId: string;
      id: string;
    }[];
  const answerJoin = (ws: FakeWebSocket, type = "joined") => {
    const { boardId, id } = sent(ws, "join").at(-1)!;
    ws.reply({ type, boardId, id });
  };
  // b1 is open, on such a server.
  const openFirst = () => {
    const leave = join("b1");
    const ws = last();
    ws.accept();
    ws.reply(people("b1"));
    ws.reply({ type: "pong" });
    requested.length = 0;
    return { ws, leave };
  };

  it("joins the next board on it, and asks nothing over HTTP", async () => {
    const { ws } = openFirst();
    const opened = vi.fn();
    onTestFinished(socket.onOpen(opened));
    join("b2");
    expect(sent(ws, "join")).toMatchObject([{ boardId: "b2" }]);
    expect(opened).not.toHaveBeenCalled();
    expect(socket.openedAt("b2")).toBeUndefined();

    answerJoin(ws);
    ws.reply(people("b2"));
    await vi.advanceTimersByTimeAsync(5_000);
    expect(opened.mock.calls).toEqual([["b2"]]);
    expect(socket.openedAt("b2")).toBeDefined();
    expect(socket.presentAt("b2")).toHaveLength(1);
    expect(FakeWebSocket.all).toHaveLength(1);
    expect(requested).toEqual([]);
  });

  it("gives each board its own messages only", () => {
    const { ws } = openFirst();
    join("b2");
    answerJoin(ws);
    const updated = vi.fn();
    onTestFinished(socket.onUpdated(updated));
    ws.reply({ type: "board", boardId: "b2", board: { name: "Two" } });
    ws.reply({ type: "board", boardId: "b3", board: { name: "Three" } });
    expect(updated.mock.calls).toEqual([["b2", { name: "Two" }]]);
  });

  it("leaves a board that is closed, and stays for the next one a while", async () => {
    const { ws, leave } = openFirst();
    leave();
    expect(sent(ws, "leave")).toMatchObject([{ boardId: "b1" }]);
    await vi.advanceTimersByTimeAsync(59_000);
    const leaveAgain = join("b1");
    answerJoin(ws);
    await vi.advanceTimersByTimeAsync(120_000);
    expect(ws.readyState).toBe(1);

    leaveAgain();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(ws.readyState).toBe(3);
    expect(FakeWebSocket.all).toHaveLength(1);
  });

  it("takes nothing for a board before the answer, as it may be from a visit before", () => {
    const { ws, leave } = openFirst();
    leave();
    join("b1");
    const changed = vi.fn();
    onTestFinished(socket.onChange(changed));
    ws.reply({ type: "change", boardId: "b1", change: createTask });
    ws.reply(people("b1"));
    expect(changed).not.toHaveBeenCalled();
    expect(socket.openedAt("b1")).toBeUndefined();
    answerJoin(ws);
    ws.reply({ type: "change", boardId: "b1", change: createTask });
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it("goes by the answer to its own question, not to one from before", () => {
    const { ws } = openFirst();
    join("b2")();
    join("b2");
    const [before, own] = sent(ws, "join");
    ws.reply({ type: "refused", boardId: "b2", id: before.id });
    ws.reply({ type: "joined", boardId: "b2", id: before.id });
    expect(socket.openedAt("b2")).toBeUndefined();
    ws.reply({ type: "joined", boardId: "b2", id: own.id });
    expect(socket.openedAt("b2")).toBeDefined();
    expect(FakeWebSocket.all).toHaveLength(1);
  });

  it("is known to answer pings, so a joined board sends none at first but finds it silent", async () => {
    const { ws, leave } = openFirst();
    expect(sent(ws, "ping")).toHaveLength(1);
    join("b2");
    answerJoin(ws);
    leave();
    expect(sent(ws, "ping")).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    expect(sent(ws, "ping")).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(3_000);
    expect(FakeWebSocket.all).toHaveLength(2);
  });

  it("opens another when the server refuses the board, which says why", async () => {
    const { ws } = openFirst();
    const removed = vi.fn();
    onTestFinished(socket.onRemoved(removed));
    join("b2");
    answerJoin(ws, "refused");
    expect(FakeWebSocket.all).toHaveLength(2);
    expect(last().url).toContain("boardId=b2");
    boardStatus = 403;
    last().close();
    await vi.advanceTimersByTimeAsync(2_000);
    expect(removed.mock.calls).toEqual([["b2", "alice"]]);
    expect(socket.openedAt("b1")).toBeDefined();
  });

  it("opens another when there is no answer, and the next board joins that", async () => {
    const { ws, leave } = openFirst();
    join("b2");
    await vi.advanceTimersByTimeAsync(3_000);
    expect(FakeWebSocket.all).toHaveLength(2);
    const next = last();
    next.accept();
    next.reply(people("b2"));
    join("b3");
    expect(sent(next, "join")).toMatchObject([{ boardId: "b3" }]);
    // The first is only kept for its own board.
    leave();
    expect(ws.readyState).toBe(3);
  });

  it("opens another when it closes before the answer", () => {
    const { ws } = openFirst();
    join("b2");
    ws.close();
    expect(FakeWebSocket.all).toHaveLength(2);
    expect(last().url).toContain("boardId=b2");
  });

  it("is connected again for every board once it is lost", async () => {
    const { ws } = openFirst();
    join("b2");
    answerJoin(ws);
    ws.close();
    expect(socket.openedAt("b1")).toBeUndefined();
    expect(socket.openedAt("b2")).toBeUndefined();
    await vi.advanceTimersByTimeAsync(2_000);
    const urls = FakeWebSocket.all.slice(1).map(({ url }) => url);
    expect(urls).toHaveLength(2);
    expect(urls.join()).toMatch(/b1.*b2/);
  });

  it("is not joined while it seems dead", async () => {
    const { ws } = openFirst();
    await vi.advanceTimersByTimeAsync(10_000);
    show("visible");
    await vi.advanceTimersByTimeAsync(3_000);
    // Its board has another, which is opening.
    expect(FakeWebSocket.all).toHaveLength(2);
    join("b2");
    expect(sent(ws, "join")).toEqual([]);
    expect(FakeWebSocket.all).toHaveLength(3);
    FakeWebSocket.all[1].accept();
    expect(ws.readyState).toBe(3);
  });

  it("goes on for the others when the person is removed from one board", async () => {
    const { ws } = openFirst();
    join("b2");
    answerJoin(ws);
    const removed = vi.fn();
    onTestFinished(socket.onRemoved(removed));
    ws.reply({ type: "memberRemoved", boardId: "b2", member: "alice" });
    expect(removed.mock.calls).toEqual([["b2", "alice"]]);
    expect(socket.openedAt("b2")).toBeUndefined();
    expect(socket.openedAt("b1")).toBeDefined();
    boardStatus = 403;
    await vi.advanceTimersByTimeAsync(2_000);
    expect(FakeWebSocket.all).toHaveLength(1);
    expect(ws.readyState).toBe(1);
  });

  it("isn't shared with someone else's boards", () => {
    openFirst();
    leaves.push(socket.join("b2", "bob"));
    expect(FakeWebSocket.all).toHaveLength(2);
    expect(last().url).toContain("owner=bob");
  });

  it("ends with the session, at once without a board and else with its last", async () => {
    const { endSession } = await import("@/offline/session");
    const first = openFirst();
    first.leave();
    endSession();
    expect(first.ws.readyState).toBe(3);

    const second = openFirst();
    endSession();
    expect(second.ws.readyState).toBe(1);
    join("b2");
    expect(sent(second.ws, "join")).toEqual([]);
    second.leave();
    expect(second.ws.readyState).toBe(3);
  });

  it("asks who is present after all when the next server doesn't tell", async () => {
    const { ws } = openFirst();
    ws.close();
    await vi.advanceTimersByTimeAsync(2_000);
    requested.length = 0;
    last().accept();
    await vi.advanceTimersByTimeAsync(999);
    expect(requested).toEqual([]);
    await vi.advanceTimersByTimeAsync(1);
    expect(requested).toEqual(["/api/boards/b1/presence"]);
  });
});

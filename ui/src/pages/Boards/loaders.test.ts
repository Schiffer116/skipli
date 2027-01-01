import "fake-indexeddb/auto";

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LoaderFunctionArgs } from "react-router";

import type { Change } from "@/offline/changes";

import { loaderArguments } from "./loaderArguments";

const me = { id: "u1", email: "me@example.com", name: "Me" };

const card = (id: string, ...taskIds: string[]) => ({
  id,
  name: id,
  description: "",
  tasks: taskIds.map((taskId) => ({
    id: taskId,
    cardId: id,
    name: taskId,
    description: "",
    status: "pending",
  })),
});

const onServer = {
  id: "b1",
  name: "Board",
  description: "",
  owner: me.id,
  members: [me],
  cards: [card("c1", "t1"), card("c2")],
};

const fetched: string[] = [];
// Every request, with its method and body.
const requests: { method: string; url: string; body?: unknown }[] = [];
// False: no request gets an answer, as with no connection.
let reachable = true;
let answer: (url: string) => Response = () => Response.json(onServer);
// What a request waits for before it's answered.
let hold: (url: string) => Promise<void> | undefined = () => undefined;

vi.mock("@/utils/apiFetch", async (original) => ({
  ...(await original()),
  apiFetch: async (url: string, init?: RequestInit) => {
    fetched.push(url);
    requests.push({
      method: init?.method ?? "GET",
      url,
      body: init?.body ? JSON.parse(init.body as string) : undefined,
    });
    if (!reachable) throw new TypeError("Failed to fetch");
    if (url === "/api/me") return Response.json(me);
    await hold(url);
    return answer(url);
  },
}));

// With someone signed in here, opening a board joins its socket early.
vi.mock("@/utils/socket", () => ({
  socket: { joinEarly: () => () => {} },
}));

const network = { onLine: true };
vi.stubGlobal("navigator", network);
vi.stubGlobal("window", new EventTarget());
const stored = new Map<string, string>();
vi.stubGlobal("localStorage", {
  getItem: (key: string) => stored.get(key) ?? null,
  setItem: (key: string, value: string) => stored.set(key, value),
  removeItem: (key: string) => stored.delete(key),
});

const {
  createCopy,
  deleteCopy,
  loadBoard,
  loadPending,
  pendingStore,
  saveBoard,
  saveList,
  saveMe,
} = await import("@/offline/copy");
const { stopPending } = await import("@/offline/pending");
const addPending = (change: Change) =>
  pendingStore(me).queue(change, `change-${change.type}`);
const { setActiveUser, setGuestState, guestState } =
  await import("@/offline/session");
const { GUEST } = await import("@/offline/guest");
const { make, pending } = await import("@/offline/pending");
const { boardListLoader, boardsLoader, boardViewLoader, forgetMe } =
  await import("./loaders");
const { arriveAt } = await import("../boardAfterSignIn");
const { fetchBoard } = await import("@/board/fetch");
const { refreshFailure } = await import("@/utils/apiFetch");

const load = () =>
  boardViewLoader({
    params: { boardId: "b1" },
  } as unknown as LoaderFunctionArgs);

const saved = { ...onServer, name: "Old name", cards: [card("c1")] };

const boardReads = () => fetched.filter((url) => url.startsWith("/api/boards"));

beforeEach(() => {
  fetched.length = 0;
  requests.length = 0;
  network.onLine = true;
  reachable = true;
  answer = () => Response.json(onServer);
  hold = () => undefined;
});

afterEach(async () => {
  stopPending();
  forgetMe();
  setActiveUser(null);
  setGuestState(null);
  await deleteCopy(me.id);
  await deleteCopy(GUEST.id);
});

describe("opening a board", () => {
  it("with no Offline copy, shows it from one request", async () => {
    const board = await load();
    expect(board.name).toBe("Board");
    expect(board.cards).toEqual(onServer.cards);
    expect(boardReads()).toEqual(["/api/boards/b1"]);
    expect((await loadBoard(me.id, "b1"))?.cards).toEqual(onServer.cards);
  });

  it("left by someone else, opens the boards of who signed in there", async () => {
    answer = () => new Response(null, { status: 403 });
    const status = () =>
      load().then(
        () => 200,
        (error) => error.headers?.get("Location") ?? error.init.status,
      );
    arriveAt("b1", "someone-else");
    expect(await status()).toBe("/boards");
    // Only then: a board they ask for themselves says why it doesn't open.
    expect(await status()).toBe(403);
    arriveAt("b1", me.id);
    expect(await status()).toBe(403);
    arriveAt("b1", null);
    expect(await status()).toBe(403);
    // And one they were invited to opens.
    answer = () => Response.json(onServer);
    arriveAt("b1", "someone-else");
    expect(await status()).toBe(200);
  });

  it("with an Offline copy, shows it without asking the server", async () => {
    await createCopy(me.id);
    await saveBoard(me.id, saved);

    const board = await load();
    expect(board.name).toBe("Old name");
    expect(board.cards).toEqual(saved.cards);
    expect(boardReads()).toEqual([]);
  });

  // As an earlier version could leave it.
  describe("with an Offline copy that lacks its cards", () => {
    const list = {
      boards: ["b1", "b2"].map((id) => ({
        id,
        name: id,
        description: "",
        owner: me.id,
        favorite: true,
        taskCount: 0,
        doneCount: 0,
      })),
      teamBoards: [],
    };
    beforeEach(async () => {
      await createCopy(me.id);
      await saveMe(me);
      setActiveUser(me.id);
      await saveList(me.id, list);
      await saveBoard(me.id, { ...saved, id: "b2" });
      await saveBoard(me.id, { ...saved, cards: undefined as never });
      await addPending({
        type: "createTask",
        boardId: "b1",
        cardId: "c2",
        taskId: "t2",
        name: "Waiting",
      });
    });

    it("loads it from the server, with what waits, and saves it", async () => {
      answer = (url) =>
        url.endsWith("/changes")
          ? new Response(null, { status: 503 })
          : Response.json(onServer);
      const board = await load();
      expect(board.cards[1].tasks).toMatchObject([{ id: "t2" }]);
      expect((await loadBoard(me.id, "b1"))?.cards).toEqual(board.cards);
      expect(await loadPending(me.id)).toHaveLength(1);
    });

    it("says offline that it isn't available, lists the others, and keeps what waits", async () => {
      network.onLine = false;
      await expect(load()).rejects.toMatchObject({ data: "board offline" });
      const shown = await boardListLoader(loaderArguments());
      expect(shown.boards.map(({ id }) => id)).toEqual(["b2"]);
      expect(shown.offline?.missing).toBe(true);
      const { favorites } = await boardsLoader(loaderArguments());
      expect(favorites.map(({ id }) => id)).toEqual(["b2"]);
      expect(await loadPending(me.id)).toHaveLength(1);
    });
  });

  it("lays Pending changes on top of the server's board", async () => {
    await createCopy(me.id);
    await addPending({
      type: "createTask",
      boardId: "b1",
      cardId: "c2",
      taskId: "t2",
      name: "t2",
    });
    await addPending({
      type: "updateBoard",
      boardId: "b1",
      name: "Renamed offline",
      description: "",
    });
    // The server can't take them yet.
    answer = (url) =>
      url === "/api/boards/b1"
        ? Response.json(onServer)
        : new Response(null, { status: 503 });

    expect(await load()).toMatchObject({
      name: "Renamed offline",
      cards: [card("c1", "t1"), card("c2", "t2")],
    });
  });

  it.each([403, 404])(
    "forgets a board the server answers %i for",
    async (status) => {
      await createCopy(me.id);
      // As when a copy's board loads again once its socket opens.
      await saveBoard(me.id, saved);
      answer = () => new Response(null, { status });

      await expect(fetchBoard(me.id, "b1")).rejects.toBeDefined();
      expect(await loadBoard(me.id, "b1")).toBeUndefined();
    },
  );
});

// Phones often say they're online with no connection to speak of.
describe("online with no answer from the server", () => {
  beforeEach(async () => {
    setActiveUser(me.id);
    await createCopy(me.id);
    await saveMe(me);
    reachable = false;
  });

  it("opens a board from the Offline copy", async () => {
    await saveBoard(me.id, saved);
    expect(await load()).toMatchObject({ name: "Old name" });
  });

  it("says a board not on this device isn't available offline", async () => {
    await expect(load()).rejects.toMatchObject({
      init: { status: 503 },
      data: "board offline",
    });
  });

  it("lists the boards on this device", async () => {
    await saveBoard(me.id, saved);
    expect((await boardsLoader(loaderArguments())).me).toEqual(me);
    expect(await boardListLoader(loaderArguments())).toMatchObject({
      offline: { missing: false },
    });
  });
});

describe("a board list the server answers with an error", () => {
  const listed = {
    boards: [
      { id: "b1", name: "Board", owner: me.id, favorite: true, taskCount: 9 },
      { id: "b2", name: "Never opened", owner: me.id, taskCount: 4 },
    ],
    teamBoards: [],
  };

  it.each([403, 429, 500, 503])(
    "%i is that error, not sign-in, with no list on this device",
    async (status) => {
      answer = () => new Response(null, { status });
      for (const loader of [boardsLoader, boardListLoader]) {
        await expect(loader(loaderArguments())).rejects.toMatchObject({
          data: "other",
          init: { status },
        });
      }
    },
  );

  it("shows the list last seen on this device, as failed", async () => {
    answer = () => Response.json(listed);
    await boardListLoader(loaderArguments());
    await saveBoard(me.id, saved);

    answer = () => new Response(null, { status: 500 });
    expect((await boardsLoader(loaderArguments())).favorites).toMatchObject([
      { id: "b1" },
    ]);
    const list = await boardListLoader(loaderArguments());
    // As the server last listed them: an opened board's own copy may be older.
    expect(list).toEqual({ ...listed, failed: "other" });
    expect(list.offline).toBeUndefined();

    answer = () => Response.json(listed);
    expect((await boardListLoader(loaderArguments())).failed).toBeUndefined();
  });

  it("asks once for both, and shows both the saved list", async () => {
    answer = () => Response.json(listed);
    await boardListLoader(loaderArguments());
    fetched.length = 0;
    answer = () => new Response(null, { status: 500 });
    const page = loaderArguments();
    const [layout, list] = await Promise.all([
      boardsLoader(page),
      boardListLoader(page),
    ]);
    expect(boardReads()).toEqual(["/api/boards"]);
    expect(layout.favorites).toMatchObject([{ id: "b1" }]);
    expect(list.failed).toBe("other");
  });

  it("shows the favorites last seen beside an open board", async () => {
    answer = () => Response.json(listed);
    await boardListLoader(loaderArguments());
    answer = () => new Response(null, { status: 500 });
    const layout = await boardsLoader(loaderArguments("/boards/b1"));
    expect(layout.favorites).toMatchObject([{ id: "b1" }]);
  });

  it("says when it was refreshing the session that failed", async () => {
    answer = () => Response.json(listed);
    await boardListLoader(loaderArguments());
    answer = () => refreshFailure(new Response(null, { status: 500 }));
    expect((await boardListLoader(loaderArguments())).failed).toBe("session");
  });

  it("leads to sign-in for a 401, and back to the board asked for", async () => {
    answer = () => new Response(null, { status: 401 });
    const boardId = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69";
    for (const [id, location] of [
      [boardId, `/login?board=${boardId}`],
      ["//evil.example", "/login"],
    ]) {
      const args = {
        ...loaderArguments(`/boards/${id}`),
        params: { boardId: id },
      };
      for (const loader of [boardsLoader, boardViewLoader]) {
        const thrown = await loader(args).catch((error: unknown) => error);
        expect((thrown as Response).headers.get("Location")).toBe(location);
      }
    }
  });

  it("leads to sign-in for a 401, with or without a list", async () => {
    const signIn = async () => {
      for (const loader of [boardsLoader, boardListLoader]) {
        const thrown = await loader(loaderArguments()).catch(
          (error: unknown) => error,
        );
        expect((thrown as Response).headers.get("Location")).toBe("/login");
      }
    };
    answer = () => new Response(null, { status: 401 });
    await signIn();
    answer = () => Response.json(listed);
    await boardListLoader(loaderArguments());
    answer = () => new Response(null, { status: 401 });
    await signIn();
  });
});

describe("the boards page", () => {
  const listed = (name: string) => ({
    boards: [{ id: "b1", name, owner: me.id, favorite: true }],
    teamBoards: [],
  });
  const open = (page = loaderArguments()) =>
    Promise.all([boardsLoader(page), boardListLoader(page)]);

  it("asks for the list once, for the layout and the list", async () => {
    answer = () => Response.json(listed("Board"));
    const [layout, list] = await open();
    expect(boardReads()).toEqual(["/api/boards"]);
    expect(layout.favorites).toMatchObject([{ id: "b1", name: "Board" }]);
    expect(list.boards).toMatchObject([{ id: "b1", name: "Board" }]);
  });

  it("asks again on each reload, even while still loading", async () => {
    answer = () => Response.json(listed("Old"));
    const first = open();
    await vi.waitFor(() => expect(boardReads()).toHaveLength(1));
    answer = () => Response.json(listed("New"));
    const [layout, list] = await open();
    await first;
    expect(boardReads()).toHaveLength(2);
    expect(layout.favorites).toMatchObject([{ name: "New" }]);
    expect(list.boards).toMatchObject([{ name: "New" }]);
  });

  it("sends waiting changes before it asks", async () => {
    await createCopy(me.id);
    await addPending({ type: "favoriteBoard", boardId: "b1", favorite: true });
    answer = (url) =>
      url === "/api/boards"
        ? Response.json(listed("Board"))
        : new Response(null, { status: 204 });
    await open();
    expect(boardReads()).toEqual(["/api/boards/b1/favorite", "/api/boards"]);
  });

  it("shows the Offline copy in both when the server doesn't answer", async () => {
    answer = () => Response.json(listed("Board"));
    await open();
    await saveBoard(me.id, saved);
    reachable = false;
    const [layout, list] = await open();
    expect(layout.favorites).toMatchObject([{ id: "b1" }]);
    expect(list).toMatchObject({
      boards: [{ id: "b1" }],
      offline: { missing: false },
    });
    reachable = true;
    expect((await open())[1].offline).toBeUndefined();
  });

  it("leads to sign-in when the session is over", async () => {
    answer = () => new Response(null, { status: 401 });
    const page = loaderArguments();
    for (const loader of [boardsLoader, boardListLoader]) {
      const thrown = await loader(page).catch((error: Response) => error);
      expect((thrown as Response).headers.get("Location")).toBe("/login");
    }
  });
});

it("an open board's layout asks without waiting for changes to be sent", async () => {
  await createCopy(me.id);
  await addPending({ type: "favoriteBoard", boardId: "b1", favorite: true });
  let send = () => {};
  const sending = new Promise<void>((resolve) => (send = resolve));
  hold = (url) => (url.endsWith("/favorite") ? sending : undefined);
  answer = () => Response.json({ boards: [], teamBoards: [] });
  await boardsLoader(loaderArguments("/boards/b1"));
  expect(boardReads()).toContain("/api/boards");
  send();
});

describe("favoritesOf", () => {
  const board = (id: string, rest = {}) => ({
    id,
    name: id,
    description: "",
    owner: me.id,
    favorite: true,
    taskCount: 0,
    doneCount: 0,
    ...rest,
  });

  it("sorts by favorite order, across owned and team boards", async () => {
    const { favoritesOf } = await import("./loaders");
    const favorites = favoritesOf({
      boards: [
        board("a", { favoriteOrder: 3 }),
        board("b", { favoriteOrder: 1 }),
        board("x", { favorite: false }),
      ],
      teamBoards: [board("t", { favoriteOrder: 2 })],
    });
    expect(favorites.map((f) => f.id)).toEqual(["b", "t", "a"]);
  });

  it("keeps board list order for favorites with no order, ahead of ordered ones", async () => {
    const { favoritesOf } = await import("./loaders");
    const favorites = favoritesOf({
      boards: [board("a", { favoriteOrder: 5 }), board("b"), board("c")],
      teamBoards: [board("t")],
    });
    expect(favorites.map((f) => f.id)).toEqual(["b", "c", "t", "a"]);
  });
});

describe("a guest", () => {
  const createBoard = {
    type: "createBoard",
    boardId: "g1",
    name: "Guest board",
    description: "",
  } as const;
  const createCard = {
    type: "createCard",
    boardId: "g1",
    cardId: "gc1",
    name: "To do",
    createdAt: "",
  } as const;

  // Uses the app as a guest: makes a board with a card in it.
  async function makeGuestBoard() {
    setGuestState("active");
    await boardsLoader(loaderArguments());
    expect(await make(createBoard)).toBe("waiting");
    expect(await make(createCard)).toBe("waiting");
    await pending().settled();
  }

  it("works from the Offline copy and never asks the server", async () => {
    await makeGuestBoard();

    const list = await boardListLoader(loaderArguments());
    expect(list.boards).toMatchObject([{ id: "g1", owner: GUEST.id }]);
    expect(list.offline).toBeUndefined();
    const board = await boardViewLoader({
      params: { boardId: "g1" },
    } as unknown as LoaderFunctionArgs);
    expect(board.cards.map((card) => card.id)).toEqual(["gc1"]);

    expect(requests).toEqual([]);
  });

  it("is told a board that isn't theirs isn't found", async () => {
    await makeGuestBoard();
    await expect(load()).rejects.toMatchObject({ init: { status: 404 } });

    // One that someone invited them to, by the link in the mail.
    const boardId = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69";
    const invited = await boardViewLoader({
      ...loaderArguments(),
      params: { boardId },
    }).catch((error: unknown) => error);
    expect((invited as Response).headers.get("Location")).toBe(
      `/login?board=${boardId}`,
    );
    expect(requests).toEqual([]);
  });

  it("signing in, sends their changes to the account, then forgets them", async () => {
    await makeGuestBoard();
    stopPending();
    forgetMe();
    // Verify, on signing in.
    setGuestState("moving");
    answer = (url) =>
      url === "/api/boards"
        ? Response.json({
            boards: [{ ...createBoard, id: "g1", owner: me.id }],
            teamBoards: [],
          })
        : new Response(null, { status: 201 });

    const list = await boardListLoader(loaderArguments());

    const sent = requests.filter(({ method }) => method === "POST");
    expect(sent).toEqual([
      {
        method: "POST",
        url: "/api/boards",
        body: { id: "g1", name: "Guest board", description: "" },
      },
      { method: "POST", url: "/api/boards/g1/changes", body: createCard },
    ]);
    expect(list.boards).toMatchObject([{ id: "g1", owner: me.id }]);
    expect(await loadBoard(me.id, "g1")).toMatchObject({ owner: me.id });
    expect(guestState()).toBeNull();
    expect(await loadBoard(GUEST.id, "g1")).toBeUndefined();
  });

  it("signing in, loads the account only once their changes are in it", async () => {
    await makeGuestBoard();
    await make({ type: "favoriteBoard", boardId: "g1", favorite: true });
    await pending().settled();
    stopPending();
    forgetMe();
    setGuestState("moving");
    // The server lists the board as a favorite once it has been told so.
    answer = (url) =>
      url === "/api/boards"
        ? Response.json({
            boards: [
              {
                id: "g1",
                name: "Guest board",
                description: "",
                owner: me.id,
                favorite: requests.some(({ url }) => url.endsWith("/favorite")),
              },
            ],
            teamBoards: [],
          })
        : new Response(null, { status: 201 });

    const { favorites } = await boardsLoader(loaderArguments());
    expect(favorites).toEqual([
      { id: "g1", name: "Guest board", owner: me.id },
    ]);
  });
});

import type { BoardChange } from "@/offline/changes";
import { isOwnChange } from "@/offline/pending";

import { ANSWER_LIMIT, apiFetch } from "./apiFetch";
import { type BoardSocket, openBoardSocket } from "./boardSocket";
import { createHeartbeat } from "./heartbeat";
import { createRetry, LAST_RETRY, onReturn } from "./retry";

// A person with a board open, as the server names them.
export type Person = { id: string; name: string; email: string };

// How many of the latest messages are remembered, and how long one that the
// replaced socket brought is skipped when the next one brings it too.
const REMEMBERED = 100;
const OVERLAP = 10_000;
// How long a new socket waits for the answer whether it can be opened. A Lambda
// that has to start first takes about 1.3 seconds.
const QUESTION_TIME = 3_000;
// How long a server that says by itself who is present may take for it.
const TELLING_TIME = 1_000;
// How long a socket may take to open: its connection may have begun while the
// network was dead, and never get an answer.
const OPENING_LIMIT = 15_000;
// Once the answer is that it can be opened, the network works. A socket opening
// for this long then gives way to another at once, and a younger one only after
// a while, as on a slow server it takes about as long as the answer did.
const SLOW_OPENING = 3_000;
const OPENING_GRACE = 4_000;
// How long a socket opened ahead of its board (joinEarly) stays open for the
// board to take it over.
const EARLY_HOLD = 10_000;

// One board's socket, shared by everyone that needs it open.
type Room = {
  boardId: string;
  // Whose session it is opened with (see apiFetch).
  owner: string;
  ws: BoardSocket | null;
  // While the socket has gone silent it's replaced, but stays until the next
  // one is open, as it may still work.
  replacing: boolean;
  next: BoardSocket | null;
  // The question whether another can be opened, while its answer matters.
  question?: symbol;
  // When the latest socket began to open (performance.now()).
  openingSince: number;
  heartbeat?: ReturnType<typeof createHeartbeat>;
  stopListening: () => void;
  // Which socket brought the latest messages, by id, and when: for a moment
  // two bring the same. On one socket an id can rightly come again, as a change
  // sent again after its answer was lost keeps it, and is saved again.
  received: Map<string, { ws: BoardSocket; at: number }>;
  holders: number;
  // When the socket last opened (performance.now()), while it's open.
  openedAt?: number;
  // Teammates' changes received while opened ahead of its board, for the
  // board to take once it opens.
  early: BoardChange[] | null;
  retry: ReturnType<typeof createRetry>;
  // Counts the Presence updates pushed, so a list read over HTTP that was
  // overtaken by a push is dropped.
  presenceSeen: number;
  // The latest list, for whoever starts listening after it came.
  people: Person[];
};

const rooms = new Map<string, Room>();
const changeHandlers = new Set<(change: BoardChange) => void>();
// What of a board's header changed.
export type BoardDetail = { name?: string; description?: string };

const updatedHandlers = new Set<
  (boardId: string, changed: BoardDetail) => void
>();
const deletedHandlers = new Set<(boardId: string, owner: string) => void>();
const removedHandlers = new Set<(boardId: string, owner: string) => void>();
const memberRemovedHandlers = new Set<
  (boardId: string, memberId: string) => void
>();
const openHandlers = new Set<(boardId: string) => void>();
const presenceHandlers = new Set<(boardId: string, people: Person[]) => void>();

function setPeople(room: Room, people: Person[]) {
  room.people = people;
  presenceHandlers.forEach((handler) => handler(room.boardId, people));
}

const fetchPresence = (
  { boardId, owner }: Room,
  options: { answerWithin?: number } = {},
) =>
  apiFetch(`/api/boards/${encodeURIComponent(boardId)}/presence`, {
    owner,
    ...options,
  });

// Everyone with the board open, now (yourself included) and after each
// change to it. On API Gateway the socket only pushes changes, so the first list
// is read over HTTP each time the socket opens. A server of our own pushes that,
// too.
async function readPresence(room: Room, ws: BoardSocket) {
  const seen = room.presenceSeen;
  try {
    const res = await fetchPresence(room);
    if (!res.ok) return;
    const people: Person[] = await res.json();
    if (room.ws === ws && room.presenceSeen === seen) {
      setPeople(room, people);
    }
  } catch {
    // The next push or reconnect brings it.
  }
}

// The socket that is still opening, if any.
const openingOf = (room: Room) =>
  room.next ?? (room.openedAt === undefined ? room.ws : null);

// Lets go of the socket that is still opening, if any.
function stopOpening(room: Room) {
  const ws = openingOf(room);
  if (!ws) return;
  if (room.next === ws) room.next = null;
  else room.ws = null;
  ws.close();
}

// Opens a socket, instead of one still opening.
function open(room: Room) {
  stopOpening(room);
  const ws = openBoardSocket(room.boardId, room.owner);
  if (room.replacing) room.next = ws;
  else room.ws = ws;
  room.openingSince = performance.now();
  const limit = setTimeout(() => {
    ws.close();
    // The browser may take its time to say so.
    closed();
  }, OPENING_LIMIT);

  ws.onopen = () => {
    clearTimeout(limit);
    if (room.next === ws) {
      release(room, { except: ws });
      room.ws = ws;
    }
    room.openedAt = performance.now();
    room.question = undefined;
    room.retry.settled();
    room.heartbeat = createHeartbeat(ws, () => replace(room), {
      answers: ws.joined(),
    });
    openHandlers.forEach((handler) => handler(room.boardId));
    if (!ws.tellsPresence()) {
      void readPresence(room, ws);
      return;
    }
    // Unless it has gone back to one that doesn't.
    const seen = room.presenceSeen;
    setTimeout(() => {
      if (room.ws === ws && room.presenceSeen === seen) {
        void readPresence(room, ws);
      }
    }, TELLING_TIME);
  };

  ws.onmessage = (message) => {
    if (room.ws !== ws) return;
    room.heartbeat?.heard(message.type);
    if (room.replacing) {
      // It was only slow. One that is opening already takes over all the same,
      // but no other is opened.
      room.replacing = false;
      room.question = undefined;
      room.retry.settled();
    }
    // The server broadcasts every write it accepts to everyone on the
    // board, the sender included, and what this app already shows mustn't
    // be applied again.
    if (message.id) {
      if (isOwnChange(message.id)) return;
      const before = room.received.get(message.id);
      if (before && before.ws !== ws && Date.now() - before.at < OVERLAP) {
        return;
      }
      room.received.set(message.id, { ws, at: Date.now() });
      if (room.received.size > REMEMBERED) {
        room.received.delete(room.received.keys().next().value!);
      }
    }
    if (message.type === "change") {
      room.early?.push(message.change);
      changeHandlers.forEach((handler) => handler(message.change));
    } else if (message.type === "board") {
      missEarly(room);
      updatedHandlers.forEach((handler) =>
        handler(room.boardId, message.board),
      );
    } else if (message.type === "presence") {
      room.presenceSeen++;
      setPeople(room, message.people ?? []);
    } else if (message.type === "deleted") {
      deletedHandlers.forEach((handler) => handler(room.boardId, room.owner));
    } else if (message.type === "memberRemoved") {
      if (message.member === room.owner) {
        removedHandlers.forEach((handler) => handler(room.boardId, room.owner));
      } else {
        missEarly(room);
        memberRemovedHandlers.forEach((handler) =>
          handler(room.boardId, message.member),
        );
      }
    }
  };

  const closed = () => {
    clearTimeout(limit);
    if (room.next === ws) {
      room.next = null;
      // Refused. The silent one may have been heard, or closed, meanwhile.
      if (room.ws && !room.replacing) {
        room.question = undefined;
        room.retry.settled();
      } else if (!room.question) room.retry.later();
      return;
    }
    if (room.ws !== ws) return;
    room.heartbeat?.stop();
    room.heartbeat = undefined;
    room.ws = null;
    // One lost again soon after it opened counts as another in a row.
    if (
      room.openedAt !== undefined &&
      performance.now() - room.openedAt >= LAST_RETRY
    ) {
      room.retry.afresh();
    }
    room.openedAt = undefined;
    // Nobody can be seen on a board while its socket is down.
    setPeople(room, []);
    // Otherwise another is on its way, or the answer decides.
    if (!room.replacing && !room.next && !room.question) room.retry.later();
  };
  ws.onclose = closed;
}

// The server didn't answer: open another socket, if it can be.
function replace(room: Room) {
  if (room.replacing || room.next) return;
  room.replacing = true;
  room.ws?.avoid();
  room.retry.afresh();
  void reconnect(room);
}

// Lets go of the board's sockets without opening another.
function release(room: Room, { except }: { except?: BoardSocket } = {}) {
  const { ws, next } = room;
  room.heartbeat?.stop();
  room.heartbeat = undefined;
  room.ws = null;
  room.next = null;
  room.question = undefined;
  room.replacing = false;
  room.openedAt = undefined;
  if (ws !== except) ws?.close();
  if (next !== except) next?.close();
}

// Opens a closed socket again, unless the board itself is the problem.
async function reconnect(room: Room) {
  room.retry.began();
  // Asking first refreshes the session if it expired while disconnected, and
  // says whether the board can still be opened. Who is present is the cheapest
  // to ask: with the whole board, a busy server would spend its time on answers
  // that are thrown away when it then refuses the socket.
  const question = Symbol();
  room.question = question;
  // The question may wait on a connection that died without closing. A socket
  // has one of its own, so it is opened all the same after a while. If it is
  // refused, the answer says why.
  const late = setTimeout(() => {
    if (room.question === question) open(room);
  }, QUESTION_TIME);
  let status = 0;
  try {
    ({ status } = await fetchPresence(room, { answerWithin: ANSWER_LIMIT }));
  } catch {
    // Still unreachable.
  }
  clearTimeout(late);
  // A socket opened, or was heard, meanwhile, or the board was closed.
  if (room.question !== question) return;
  room.question = undefined;
  const opening = openingOf(room);
  const age = performance.now() - room.openingSince;
  if (status === 200) {
    const openNext = () => {
      // Unless the silent one was heard meanwhile.
      if (!room.ws || room.ws === opening || room.replacing) open(room);
    };
    if (!opening || age >= SLOW_OPENING) openNext();
    else {
      setTimeout(() => {
        if (openingOf(room) === opening) openNext();
      }, OPENING_GRACE);
    }
  } else if (status === 404) {
    room.retry.settled();
    release(room);
    // Deleted while this socket was down, so nobody could say so.
    deletedHandlers.forEach((handler) => handler(room.boardId, room.owner));
  } else if (status === 412) {
    // Someone else is signed in. This person signs in again in another tab, so
    // there's nothing to try until they come back to this one.
    stopOpening(room);
    room.retry.onceBack();
  } else if (status === 403) {
    room.retry.settled();
    release(room);
    setPeople(room, []);
    // Removed while this socket was down.
    removedHandlers.forEach((handler) => handler(room.boardId, room.owner));
  } else if (!opening) {
    room.retry.later();
  } else if (status === 0 && age >= SLOW_OPENING) {
    // Neither was answered, but the network may be back since they began.
    open(room);
    room.retry.later();
  }
}

function join(boardId: string, owner: string) {
  let room = rooms.get(boardId);
  if (!room) {
    const opened: Room = {
      boardId,
      owner,
      ws: null,
      replacing: false,
      next: null,
      openingSince: 0,
      stopListening: onReturn(() => opened.heartbeat?.check()),
      received: new Map(),
      holders: 0,
      early: null,
      retry: createRetry(() => void reconnect(opened)),
      presenceSeen: 0,
      people: [],
    };
    room = opened;
    rooms.set(boardId, room);
    room.retry.began();
    open(room);
  }
  room.holders++;

  const joined = room;
  let left = false;
  return () => {
    if (left) return;
    left = true;
    if (--joined.holders > 0) return;
    rooms.delete(boardId);
    joined.retry.settled();
    joined.stopListening();
    release(joined);
  };
}

// Opens a board's socket ahead of the board, as its page starts loading, and
// keeps the changes it brings until the board takes them (takeEarly). It
// closes after a while unless the board has joined it by then, or at once
// when the returned function is called.
function joinEarly(boardId: string, owner: string) {
  const leave = join(boardId, owner);
  const room = rooms.get(boardId)!;
  room.early ??= [];
  const timer = setTimeout(done, EARLY_HOLD);
  function done() {
    clearTimeout(timer);
    room.early = null;
    leave();
  }
  return done;
}

// The early changes are those to cards. Anything else that arrives before the
// board is open would be missed: without them, it loads again once it is.
function missEarly(room: Room) {
  room.early = null;
}

const on =
  <A extends unknown[]>(handlers: Set<(...args: A) => void>) =>
  (handler: (...args: A) => void) => {
    handlers.add(handler);
    return () => void handlers.delete(handler);
  };

// A board's socket carries news out only: what teammates saved. Changes are
// made over HTTP.
export const socket = {
  // Keeps a board's socket open, reconnecting as needed, until the
  // returned function is called.
  join,

  joinEarly,

  // The changes received since the socket was opened early, once; null
  // when it wasn't, or they were already taken.
  takeEarly(boardId: string): BoardChange[] | null {
    const room = rooms.get(boardId);
    const early = room?.early ?? null;
    if (room) room.early = null;
    return early;
  },

  // When the board's socket opened (performance.now()), if it's open: it
  // has carried every change saved since.
  openedAt: (boardId: string) => rooms.get(boardId)?.openedAt,

  // Calls back with each change a teammate made to a board whose socket
  // is open.
  onChange: on(changeHandlers),

  // Calls back when a teammate renames the board or changes its
  // description, with what changed.
  onUpdated: on(updatedHandlers),

  // Calls back when the board was deleted, with whose session it was open in.
  onDeleted: on(deletedHandlers),

  // Calls back when the person whose session a board is open in is no longer a
  // member of it, with who that is.
  onRemoved: on(removedHandlers),

  // Calls back when someone else is no longer a member of the board.
  onMemberRemoved: on(memberRemovedHandlers),

  // Calls back whenever a board's socket opens, the first time or after a
  // drop. Whatever was saved while it wasn't open was never sent, so this
  // is when to load the board again.
  onOpen: on(openHandlers),

  // Everyone who has the board open, as last heard.
  presentAt: (boardId: string) => rooms.get(boardId)?.people ?? [],

  // Calls back with everyone who has the board open, each time that
  // changes; empty while the socket is down.
  onPresence: on(presenceHandlers),
};

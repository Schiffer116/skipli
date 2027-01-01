import type { BoardChange } from "@/offline/changes";
import { isOwnChange } from "@/offline/pending";

import { apiFetch } from "./apiFetch";
import { createRetry, LAST_RETRY } from "./retry";

// A person with a board open, as the server names them.
export type Person = { id: string; name: string; email: string };

// API Gateway closes a connection that's been quiet for 10 minutes.
const KEEPALIVE = 5 * 60_000;
// How long a socket opened ahead of its board (joinEarly) stays open for the
// board to take it over.
const EARLY_HOLD = 10_000;

// One board's socket, shared by everyone that needs it open.
type Room = {
  boardId: string;
  // Whose session it is opened with (see apiFetch).
  owner: string;
  ws: WebSocket | null;
  holders: number;
  // When the socket last opened (performance.now()), while it's open.
  openedAt?: number;
  // Teammates' changes received while opened ahead of its board, for the
  // board to take once it opens.
  early: BoardChange[] | null;
  retry: ReturnType<typeof createRetry>;
  keepalive?: ReturnType<typeof setInterval>;
  // Counts the Presence updates pushed, so a list read over HTTP that was
  // overtaken by a push is dropped.
  presenceSeen: number;
  // The latest list, for whoever starts listening after it came.
  people: Person[];
};

const rooms = new Map<string, Room>();
const changeHandlers = new Set<(change: BoardChange) => void>();
const updatedHandlers = new Set<() => void>();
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

const fetchPresence = ({ boardId, owner }: Room) =>
  apiFetch(`/api/boards/${encodeURIComponent(boardId)}/presence`, { owner });

// Everyone with the board open, now (yourself included) and after each
// change to it. The socket only pushes changes, so the first list is read
// over HTTP each time the socket opens.
async function readPresence(room: Room, ws: WebSocket) {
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

function open(room: Room) {
  const protocol = location.protocol === "https:" ? "wss" : "ws";
  const ws = new WebSocket(
    `${protocol}://${location.host}/api/ws?boardId=${encodeURIComponent(room.boardId)}&owner=${encodeURIComponent(room.owner)}`,
  );
  room.ws = ws;

  ws.onopen = () => {
    room.openedAt = performance.now();
    room.retry.settled();
    room.keepalive = setInterval(
      () => ws.send(JSON.stringify({ action: "ping" })),
      KEEPALIVE,
    );
    openHandlers.forEach((handler) => handler(room.boardId));
    void readPresence(room, ws);
  };

  ws.onmessage = (e) => {
    const message = JSON.parse(e.data);
    // The server broadcasts every write it accepts to everyone on the
    // board, the sender included, and what this app already shows mustn't
    // be applied again.
    if (message.id && isOwnChange(message.id)) return;
    if (message.type === "change") {
      room.early?.push(message.change);
      changeHandlers.forEach((handler) => handler(message.change));
    } else if (message.type === "board") {
      updatedHandlers.forEach((handler) => handler());
    } else if (message.type === "presence") {
      room.presenceSeen++;
      setPeople(room, message.people ?? []);
    } else if (message.type === "deleted") {
      deletedHandlers.forEach((handler) => handler(room.boardId, room.owner));
    } else if (message.type === "memberRemoved") {
      if (message.member === room.owner) {
        removedHandlers.forEach((handler) => handler(room.boardId, room.owner));
      } else {
        memberRemovedHandlers.forEach((handler) =>
          handler(room.boardId, message.member),
        );
      }
    }
  };

  ws.onclose = () => {
    clearInterval(room.keepalive);
    if (room.ws !== ws) return;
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
    room.retry.later();
  };
}

// Opens a closed socket again, unless the board itself is the problem.
async function reconnect(room: Room) {
  room.retry.began();
  // Asking first refreshes the session if it expired while disconnected, and
  // says whether the board can still be opened. Who is present is the cheapest
  // to ask: with the whole board, a busy server would spend its time on answers
  // that are thrown away when it then refuses the socket.
  let status = 0;
  try {
    ({ status } = await fetchPresence(room));
  } catch {
    // Still unreachable.
  }
  if (rooms.get(room.boardId) !== room) return;
  if (status === 200) {
    open(room);
  } else if (status === 404) {
    room.retry.settled();
    // Deleted while this socket was down, so nobody could say so.
    deletedHandlers.forEach((handler) => handler(room.boardId, room.owner));
  } else if (status === 412) {
    // Someone else is signed in. This person signs in again in another tab, so
    // there's nothing to try until they come back to this one.
    room.retry.onceBack();
  } else if (status === 403) {
    room.retry.settled();
    // Removed while this socket was down.
    removedHandlers.forEach((handler) => handler(room.boardId, room.owner));
  } else {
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
    clearInterval(joined.keepalive);
    const ws = joined.ws;
    joined.ws = null;
    ws?.close();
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
  // description.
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

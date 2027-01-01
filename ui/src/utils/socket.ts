import type { BoardChange } from "@/offline/changes";
import { isOwnChange } from "@/offline/pending";

import { apiFetch } from "./apiFetch";

// A person with a board open, as the server names them.
export type Person = { id: string; name: string; email: string };

// API Gateway closes a connection that's been quiet for 10 minutes.
const KEEPALIVE = 5 * 60_000;
// The longest wait before a lost or refused socket is opened again: the first
// time, and doubled for each further one in a row, up to the last. Up to half
// of it is taken off at random, so that the people a busy server lost or
// refused together don't all come back together.
const FIRST_RETRY = 2_000;
const LAST_RETRY = 30_000;
// The shortest time between two tries made because the person returned.
const RETURN_GAP = 2_000;
// One return to the tab is told by two events, this close together at most.
const SAME_RETURN = 500;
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
  // Whether it waits to open the socket again, and how often in a row it has.
  waiting: boolean;
  retries: number;
  // Whether the person returned since the last try began, and when the last
  // one made for that did (performance.now()).
  returned: boolean;
  returnTriedAt: number;
  retry?: ReturnType<typeof setTimeout>;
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
    room.returned = false;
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
      room.retries = 0;
    }
    room.openedAt = undefined;
    // Nobody can be seen on a board while its socket is down.
    setPeople(room, []);
    retryLater(room);
  };
}

function retryLater(room: Room) {
  room.waiting = true;
  if (room.returned) return retryForReturn(room);
  // Offline there's nothing to reach until the browser says the connection is
  // back.
  if (!navigator.onLine) return;
  const longest = Math.min(FIRST_RETRY * 2 ** room.retries++, LAST_RETRY);
  room.retry = setTimeout(
    () => void reconnect(room),
    longest * (1 - Math.random() / 2),
  );
}

// The connection is back, or the person is back at this tab: they shouldn't
// have to wait. A return during a try counts once that try has failed.
function comeBack(room: Room) {
  if (room.openedAt !== undefined) return;
  room.returned = true;
  if (room.waiting) retryForReturn(room);
}
const whenOnline = () => rooms.forEach(comeBack);
// A try made for the other event of this return counts for both. Not so for the
// connection: a try just made may have failed for want of it.
const whenFocused = () =>
  rooms.forEach((room) => {
    if (performance.now() - room.returnTriedAt >= SAME_RETURN) comeBack(room);
  });
const whenVisible = () => {
  if (document.visibilityState === "visible") whenFocused();
};

function retryForReturn(room: Room) {
  clearTimeout(room.retry);
  const wait = room.returnTriedAt + RETURN_GAP - performance.now();
  if (wait > 0) {
    room.retry = setTimeout(() => retryForReturn(room), wait);
    return;
  }
  room.returnTriedAt = performance.now();
  void reconnect(room);
}

function listenForReturn(change: "addEventListener" | "removeEventListener") {
  window[change]("online", whenOnline);
  // Another window beside this one doesn't hide it.
  window[change]("focus", whenFocused);
  document[change]("visibilitychange", whenVisible);
}

// Opens a closed socket again, unless the board itself is the problem.
async function reconnect(room: Room) {
  room.waiting = false;
  room.returned = false;
  clearTimeout(room.retry);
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
    // Deleted while this socket was down, so nobody could say so.
    deletedHandlers.forEach((handler) => handler(room.boardId, room.owner));
  } else if (status === 412) {
    // Someone else is signed in. This person signs in again in another tab, so
    // there's nothing to try until they come back to this one.
    room.waiting = true;
    if (room.returned) retryForReturn(room);
  } else if (status === 403) {
    // Removed while this socket was down.
    removedHandlers.forEach((handler) => handler(room.boardId, room.owner));
  } else {
    retryLater(room);
  }
}

function join(boardId: string, owner: string) {
  let room = rooms.get(boardId);
  if (!room) {
    room = {
      boardId,
      owner,
      ws: null,
      holders: 0,
      early: null,
      waiting: false,
      retries: 0,
      returned: false,
      returnTriedAt: -Infinity,
      presenceSeen: 0,
      people: [],
    };
    if (rooms.size === 0) listenForReturn("addEventListener");
    rooms.set(boardId, room);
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
    if (rooms.size === 0) listenForReturn("removeEventListener");
    clearTimeout(joined.retry);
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

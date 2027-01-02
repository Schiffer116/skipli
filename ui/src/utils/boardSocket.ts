import { sessionSignal } from "@/offline/session";

// How long a server may take to let an open WebSocket have another board.
const JOIN_TIME = 3_000;
// How long a WebSocket without a board stays open for the next one.
const IDLE_TIME = 60_000;

// What the server sends. The rest depends on the type (see socket.ts).
export type Message = { type: string; boardId?: string; id?: string } & Record<
  string,
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  any
>;

// A board's own socket, as far as the board can tell. It may share its WebSocket
// with the tab's other boards.
export type BoardSocket = {
  send: (data: string) => void;
  // Nothing is called back afterwards.
  close: () => void;
  // It seems dead: other boards shouldn't join its WebSocket.
  avoid: () => void;
  // Whether the server says by itself who is present.
  tellsPresence: () => boolean;
  // Whether the WebSocket has just been seen to work.
  joined: () => boolean;
  onopen?: () => void;
  onmessage?: (message: Message) => void;
  onclose?: () => void;
};

// A WebSocket and the boards it is open for.
type Line = {
  ws: WebSocket;
  owner: string;
  boards: Map<string, Member>;
  // No other board may join it.
  retired: boolean;
  // Closes it once it had no board for a while.
  idle?: ReturnType<typeof setTimeout>;
};

// A board on a line: opened with it, or joined later.
type Member = {
  receive: (message: Message) => void;
  closed: () => void;
};

// The open WebSocket that the next board joins. Only a server of our own lets it.
// API Gateway has one board for each WebSocket and doesn't understand the
// question, so there this stays null, and every board opens its own.
let current: Line | null = null;
// Whether a server of our own has answered since the page was loaded.
let ownServer = false;
let questions = 0;

function endLine(line: Line) {
  clearTimeout(line.idle);
  if (current === line) current = null;
  line.ws.close();
}

// Lets no other board join, and ends the line once it has none.
function retire(line: Line) {
  line.retired = true;
  if (current === line) current = null;
  if (line.boards.size === 0) endLine(line);
}

function leave(line: Line, boardId: string) {
  line.boards.delete(boardId);
  if (line.boards.size === 0) {
    if (line !== current) return endLine(line);
    line.idle = setTimeout(() => endLine(line), IDLE_TIME);
  }
  if (line.ws.readyState === WebSocket.OPEN) {
    line.ws.send(JSON.stringify({ action: "leave", boardId }));
  }
}

function openLine(
  boardId: string,
  owner: string,
  first: Member,
  open: () => void,
) {
  const protocol = location.protocol === "https:" ? "wss" : "ws";
  const ws = new WebSocket(
    `${protocol}://${location.host}/api/ws?boardId=${encodeURIComponent(boardId)}&owner=${encodeURIComponent(owner)}`,
  );
  const line: Line = {
    ws,
    owner,
    boards: new Map([[boardId, first]]),
    retired: false,
  };
  const session = sessionSignal();
  const end = () => retire(line);
  session.addEventListener("abort", end, { once: true });
  ws.onopen = open;
  ws.onmessage = (e) => {
    const message: Message = JSON.parse(e.data);
    if (message.boardId === undefined) {
      [...line.boards.values()].forEach((member) => member.receive(message));
      return;
    }
    ownServer = true;
    if (!current && !line.retired) current = line;
    line.boards.get(message.boardId)?.receive(message);
  };
  ws.onclose = () => {
    clearTimeout(line.idle);
    session.removeEventListener("abort", end);
    if (current === line) current = null;
    const members = [...line.boards.values()];
    line.boards.clear();
    members.forEach((member) => member.closed());
  };
  return line;
}

// Opens a board's socket: on the tab's open WebSocket if the server lets it, or
// else on a new one.
export function openBoardSocket(boardId: string, owner: string): BoardSocket {
  let line: Line;
  let joined = false;
  let over = false;
  let stopJoining = () => {};

  const member: Member = {
    receive(message) {
      socket.onmessage?.(message);
      // The server has taken the board off. It closes the WebSocket too, unless
      // that has others, so this doesn't wait for it.
      if (
        message.type === "memberRemoved" &&
        message.member === owner &&
        message.boardId !== undefined &&
        !over
      ) {
        line.boards.delete(boardId);
        if (line.boards.size === 0) endLine(line);
        member.closed();
      }
    },
    closed() {
      if (over) return;
      over = true;
      socket.onclose?.();
    },
  };

  const openOwn = () => {
    joined = false;
    line = openLine(boardId, owner, member, () => socket.onopen?.());
  };

  const join = (shared: Line) => {
    line = shared;
    clearTimeout(line.idle);
    const id = `join-${++questions}`;
    const settle = () => {
      clearTimeout(timer);
      shared.boards.delete(boardId);
    };
    // Refused, or not answered: a WebSocket of its own says why, or works.
    const giveUp = () => {
      settle();
      retire(shared);
      openOwn();
    };
    const timer = setTimeout(() => {
      shared.ws.send(JSON.stringify({ action: "leave", boardId }));
      giveUp();
    }, JOIN_TIME);
    shared.boards.set(boardId, {
      // What comes before the answer may be from an earlier visit to the board.
      receive(message) {
        if (message.id !== id) return;
        if (message.type === "refused") return giveUp();
        if (message.type !== "joined") return;
        settle();
        shared.boards.set(boardId, member);
        joined = true;
        socket.onopen?.();
      },
      closed: giveUp,
    });
    stopJoining = settle;
    shared.ws.send(JSON.stringify({ action: "join", boardId, id }));
  };
  const socket: BoardSocket = {
    send: (data) => line.ws.send(data),
    close() {
      if (over) return;
      over = true;
      stopJoining();
      leave(line, boardId);
    },
    avoid: () => retire(line),
    tellsPresence: () => ownServer,
    joined: () => joined,
  };

  if (
    current?.owner === owner &&
    current.ws.readyState === WebSocket.OPEN &&
    !current.boards.has(boardId)
  ) {
    join(current);
  } else {
    openOwn();
  }
  return socket;
}

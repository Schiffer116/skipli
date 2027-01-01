// Route loaders for /boards, kept out of the route component files so those
// only export components and stay hot-reloadable.
//
// Online they load from the server and keep what they load in the Offline
// copy; offline (the browser says so), or when the server doesn't answer at
// all, they read the Offline copy instead. If it answers the board list with
// an error, the list in the Offline copy shows, marked as failed. A guest is
// always offline: they only ever read their Offline copy, and never ask the
// server anything.
import {
  data,
  redirect,
  type LoaderFunctionArgs,
  type ShouldRevalidateFunction,
} from "react-router";

import { throwIfNotOk } from "@/utils/throwIfNotOk";
import { isUnreachable } from "@/utils/unreachable";

import { SIGN_IN, signInAddress, takeArrival } from "../boardAfterSignIn";
import type { Board } from "./BoardList/BoardList";
import {
  apiFetch,
  isRefreshFailure,
  isSessionOf,
  isSomeoneElsesSession,
} from "@/utils/apiFetch";
import { fetchBoard, type FetchedBoard } from "@/board/fetch";
import { applyToList, type BoardList } from "@/offline/changes";
import {
  createCopy,
  deleteCopy,
  loadBoard,
  loadBoards,
  loadList,
  loadMe,
  loadPending,
  openCopy,
  saveList,
  saveMe,
} from "@/offline/copy";
import {
  activeUser,
  copyNumber,
  guestState,
  isGuest,
  sessionSignal,
  setActiveUser,
  signOutPending,
  signOuts,
} from "@/offline/session";
import { GUEST, moveGuestInto, startGuestCopy } from "@/offline/guest";
import { socket } from "@/utils/socket";
import { finishSignOut } from "@/offline/signOut";
import { isOffline } from "@/offline/network";
import { pending, resumePending, startPending } from "@/offline/pending";

export type Favorite = Pick<Board, "id" | "name" | "owner">;

export type Me = {
  id: string;
  email: string;
  name: string;
};

export type Member = Me;

// Thrown when offline and the Offline copy doesn't have what was asked
// for: nobody has signed in on this device yet, or this board was never
// opened here. Told from a 503 of the server by its data.
export type NotOffline = "signed-out offline" | "board offline";

function notAvailableOffline(what: NotOffline): never {
  throw data(what, {
    status: 503,
    statusText: "Not available offline",
  });
}

// In the bar's own order; favorites without one keep their board list order
// (the sort is stable) ahead of those placed since.
export const favoritesOf = ({ boards, teamBoards }: BoardList): Favorite[] =>
  [...boards, ...teamBoards]
    .filter((board) => board.favorite)
    .sort((a, b) => (a.favoriteOrder ?? 0) - (b.favoriteOrder ?? 0))
    .map(({ id, name, owner }) => ({ id, name, owner }));

// Reads the board list the server answered with, lays any Pending changes on
// top, so boards made offline and not sent yet still show, and keeps the
// result in the Offline copy.
async function readBoardList(userId: string, res: Response) {
  const answered: BoardList = await res.json();
  const pending = await loadPending(userId);
  const list = pending.reduce(
    (list, { change }) => applyToList(list, change, userId),
    answered,
  );
  await saveList(userId, list);
  return list;
}

// Asks the server for the board list. If it answers with an error, the list
// this device last saw is better than nothing, so that is returned instead,
// with what failed: refreshing the session, or anything else. Without one, the
// error is thrown as loaders throw it. Only a 401 means that nobody is signed
// in.
type LoadedList = BoardList & { failed?: "session" | "other" };

async function fetchBoardList(userId: string): Promise<LoadedList> {
  const res = await apiFetch("/api/boards", { owner: userId });
  if (!res.ok && res.status !== 401 && !isSomeoneElsesSession(res)) {
    const list = await loadList(userId);
    if (list) {
      const { boards, teamBoards } = list;
      const failed = isRefreshFailure(res) ? "session" : "other";
      return { boards, teamBoards, failed };
    }
  }
  throwIfNotOk(res);
  const list = await readBoardList(userId, res);
  if (isSessionOf(res, userId)) resumePending(userId);
  return list;
}

// The board list for the page that shows it: asked for once the changes made
// before are sent, so that it has them.
async function requestBoardList(userId: string) {
  await pending().send();
  return fetchBoardList(userId);
}

const requested = new WeakMap<Request, Promise<LoadedList>>();

// The layout and the list on that page both need it. The router gives the
// loaders of one navigation the same Request, and each reload a new one, so
// they share one answer and a reload never gets an old one.
function sharedBoardList(navigation: Request, userId: string) {
  const list = requested.get(navigation) ?? requestBoardList(userId);
  requested.set(navigation, list);
  return list;
}

const showsBoardList = (navigation: Request) =>
  /^\/boards\/?$/.test(new URL(navigation.url).pathname);

// Loads from the server, or from the Offline copy when offline or when the
// server doesn't answer at all: phones often say they're online with no
// connection to speak of (a weak signal, a Wi-Fi without internet). A
// server that answers with an error is still an error.
async function serverOrCopy<T>(
  server: () => Promise<T>,
  copy: () => Promise<T>,
): Promise<T> {
  if (isOffline() || isGuest()) return copy();
  try {
    return await server();
  } catch (error) {
    if (isUnreachable(error)) return copy();
    throw error;
  }
}

// A loader's data is only for the session it started in: once that has
// ended, whatever came of it, the page to show is sign-in. Where nobody is
// signed in to begin with, signing in then opens the board asked for.
const whileSignedIn =
  <T>(load: (args: LoaderFunctionArgs) => Promise<T>) =>
  async (args: LoaderFunctionArgs): Promise<T> => {
    const session = sessionSignal();
    try {
      const loaded = await load(args);
      if (!session.aborted) return loaded;
    } catch (error) {
      if (!session.aborted) {
        throw isSignIn(error)
          ? redirect(signInAddress(args.params.boardId))
          : error;
      }
    }
    throw redirect("/login");
  };

const isSignIn = (error: unknown) =>
  error instanceof Response && error.headers.get("Location") === SIGN_IN;

type SignedIn = { me: Promise<Me>; session: AbortSignal; userId?: string };

let signedIn: SignedIn | null = null;

// Who is signed in, asked once and shared by every loader: the router runs
// parent and child loaders at the same time, so none can rely on another
// having found out first. Online it asks the server and starts syncing
// that person's Pending changes; without an answer it trusts the Offline
// copy. Asked again once that session has ended.
function getMe(): Promise<Me> {
  const session = sessionSignal();
  if (signedIn?.session === session) return signedIn.me;
  const asked: SignedIn = {
    session,
    me: findMe().then(
      (me) => {
        asked.userId = me.id;
        return me;
      },
      (error) => {
        if (signedIn === asked) signedIn = null;
        throw error;
      },
    ),
  };
  signedIn = asked;
  return asked.me;
}

// Forgets who was signed in, for signing in.
export function forgetMe() {
  signedIn = null;
}

const findMe = () =>
  isGuest() ? guest() : serverOrCopy(meFromServer, meFromCopy);

async function guest(): Promise<Me> {
  await startGuestCopy();
  startPending(GUEST, { sends: false });
  return GUEST;
}

async function meFromCopy(): Promise<Me> {
  const userId = activeUser();
  if (userId) await openCopy(userId);
  const me = userId && (await loadMe(userId));
  if (!me) notAvailableOffline("signed-out offline");
  startPending(me);
  return me;
}

async function meFromServer(): Promise<Me> {
  // Signed out on this device, but maybe not on the server yet, which would
  // still answer as if signed in.
  if (signOutPending()) {
    await finishSignOut();
    throw redirect("/login");
  }

  const before = signOuts();
  const res = await apiFetch("/api/me", { owner: null });
  throwIfNotOk(res);

  const me: Me = await res.json();
  // Another tab may sign out at any point here. It counts that before it
  // deletes the copy, so one made too late to be deleted is noticed.
  if (signOuts() !== before) throw redirect("/login");
  setActiveUser(me.id);
  const number = copyNumber(me.id);
  await createCopy(me.id);
  if (signOuts() !== before) {
    // A copy named since then belongs to a later session.
    if (copyNumber(me.id) !== number) throw redirect("/login");
    if (activeUser() === me.id) setActiveUser(null);
    await deleteCopy(me.id);
    throw redirect("/login");
  }
  await saveMe(me);
  // Signed in from guest mode: the guest's boards move into this account
  // before any of its Pending changes are sent, and every loader waits for
  // them to be sent (or held), so none reads the account without them.
  const moving = guestState() === "moving";
  if (moving) await moveGuestInto(me);
  const pending = startPending(me);
  if (moving) await pending.send();
  return me;
}

// Whether boardsLoader last read the Offline copy rather than the server.
let boardsLoadedOffline: boolean | null = null;

// The layout's data (favorites, mostly) differs offline, where only boards
// on this device can be opened, so it loads again on the next navigation
// after the connection comes or goes, not only when React Router would.
export const boardsShouldRevalidate: ShouldRevalidateFunction = ({
  defaultShouldRevalidate,
}) => defaultShouldRevalidate || boardsLoadedOffline !== isOffline();

async function loadBoardsLayout({ request }: LoaderFunctionArgs) {
  const me = await getMe();
  return serverOrCopy(
    async () => {
      // The favorites beside an open board don't wait for changes to be sent.
      const list = showsBoardList(request)
        ? await sharedBoardList(request, me.id)
        : await fetchBoardList(me.id);
      boardsLoadedOffline = false;
      return { me, favorites: favoritesOf(list) };
    },
    async () => {
      // Only boards on this device can be opened offline.
      const [list, saved] = await Promise.all([
        loadList(me.id),
        loadBoards(me.id),
      ]);
      const onDevice = new Set(saved.map((board) => board.id));
      const favorites = list ? favoritesOf(list) : [];
      boardsLoadedOffline = true;
      return {
        me,
        favorites: favorites.filter((favorite) => onDevice.has(favorite.id)),
      };
    },
  );
}
export const boardsLoader = whileSignedIn(loadBoardsLayout);

export type BoardListData = LoadedList & {
  // Offline only: when each board was last saved on this device, and
  // whether some boards in the list aren't on this device at all.
  offline?: {
    savedAt: Record<string, number>;
    missing: boolean;
  };
};

async function loadBoardList({
  request,
}: LoaderFunctionArgs): Promise<BoardListData> {
  const me = await getMe();
  if (me.id === GUEST.id) return guestBoardList();
  return serverOrCopy(
    () => sharedBoardList(request, me.id),
    () => offlineBoardList(me.id),
  );
}
export const boardListLoader = whileSignedIn(loadBoardList);

async function offlineBoardList(userId: string): Promise<BoardListData> {
  const [list, saved] = await Promise.all([
    loadList(userId),
    loadBoards(userId),
  ]);
  const byId = new Map(saved.map((board) => [board.id, board]));

  // Only boards opened on this device are here; their task counts come from
  // the saved cards, which may be newer than the list.
  const available = (boards: Board[]) =>
    boards.flatMap((board) => {
      const copy = byId.get(board.id);
      if (!copy) return [];
      const tasks = copy.cards.flatMap((card) => card.tasks);
      return [
        {
          ...board,
          name: copy.name,
          description: copy.description,
          taskCount: tasks.length,
          doneCount: tasks.filter((task) => task.status === "done").length,
        },
      ];
    });

  const boards = available(list?.boards ?? []);
  const teamBoards = available(list?.teamBoards ?? []);
  const listed = (list?.boards.length ?? 0) + (list?.teamBoards.length ?? 0);

  return {
    boards,
    teamBoards,
    offline: {
      savedAt: Object.fromEntries(saved.map((b) => [b.id, b.savedAt])),
      missing: listed > boards.length + teamBoards.length,
    },
  };
}

// A guest's boards are all on this device, so the list says nothing of
// when they were saved or what's missing.
async function guestBoardList(): Promise<BoardListData> {
  const { boards, teamBoards } = await offlineBoardList(GUEST.id);
  return { boards, teamBoards };
}

export type BoardViewData = FetchedBoard & {
  // When this was saved on the device, if it comes from the Offline copy.
  savedAt?: number;
  // When this was read from the server (performance.now()), if it was.
  fetchedAt?: number;
};

async function loadBoardView({
  params,
}: LoaderFunctionArgs): Promise<BoardViewData> {
  const boardId = params.boardId!;
  const before = takeArrival(boardId);
  // The board's socket opens alongside loading it (someone was signed in
  // here, so it likely will), so it may already be carrying changes when
  // the board is read, and nothing saved meanwhile can be missed.
  const expected = signedIn?.userId ?? activeUser();
  const leaveEarly =
    !isOffline() && !isGuest() && expected
      ? socket.joinEarly(boardId, expected)
      : () => {};
  try {
    const userId = (await getMe()).id;
    // It was opened for someone else, so the board opens its own.
    if (userId !== expected) leaveEarly();
    const saved = await loadBoard(userId, boardId);

    // The board this device last saw shows at once, rather than waiting on
    // the server: online, the board loads again once its socket opens
    // (useOpenBoard). One a dropped change left out of date waits for the
    // server, unless offline.
    if (saved && (!saved.outOfDate || isOffline())) return saved;
    // A guest's own boards are all on this device, so this may be one that they
    // were invited to.
    if (userId === GUEST.id) {
      const signIn = signInAddress(boardId);
      if (signIn !== SIGN_IN) throw redirect(signIn);
      throw data(null, { status: 404, statusText: "Not Found" });
    }

    return await serverOrCopy<BoardViewData>(
      async () => {
        // Changes made offline go first, so the server has as many of them
        // as it can take; those it can't yet are laid on top of what it
        // answers.
        await pending().send();
        const fetchedAt = performance.now();
        return { ...(await fetchBoard(userId, boardId)), fetchedAt };
      },
      async () => saved ?? notAvailableOffline("board offline"),
    );
  } catch (error) {
    leaveEarly();
    // Someone else's session ended on their board, and this person signed in
    // there. One they were invited to has opened.
    const isSomeoneElses = before !== null && before !== signedIn?.userId;
    if (isSomeoneElses && isForbidden(error)) throw redirect("/boards");
    throw error;
  }
}

const isForbidden = (error: unknown) =>
  (error as { init?: ResponseInit } | null)?.init?.status === 403;

export const boardViewLoader = whileSignedIn(loadBoardView);

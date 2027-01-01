// The board someone wanted to open when they had to sign in first, such as from
// an invitation mail. Only its id is carried along, so what is opened after
// signing in is always a board of this app.
export const SIGN_IN = "/login";
const PARAMETER = "board";
const BOARD_ID = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/;

const valid = (boardId: string | null | undefined) =>
  boardId && BOARD_ID.test(boardId) ? boardId : null;

// The sign-in page, which opens the board afterwards if it is given one.
export const signInAddress = (boardId?: string | null) =>
  valid(boardId) ? `${SIGN_IN}?${PARAMETER}=${boardId}` : SIGN_IN;

export const boardInAddress = (address: URLSearchParams) =>
  valid(address.get(PARAMETER));

// Kept in this tab from asking for a code until one is accepted, like the
// address it was sent to.
export function keepBoard(boardId: string | null) {
  if (boardId) sessionStorage.setItem(PARAMETER, boardId);
  else sessionStorage.removeItem(PARAMETER);
}

export const keptBoard = () => valid(sessionStorage.getItem(PARAMETER));

// The board opened by signing in, and who was signed in here before.
let arrival: { boardId: string; before: string | null } | null = null;

export function arriveAt(boardId: string, before: string | null) {
  arrival = { boardId, before };
}

// Whose board this tab may have been left on, for the first time it loads.
export function takeArrival(boardId: string) {
  const before = arrival?.boardId === boardId ? arrival.before : null;
  arrival = null;
  return before;
}

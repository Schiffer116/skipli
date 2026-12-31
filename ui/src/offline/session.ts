// Who the offline copy on this device belongs to: the last person signed in
// here. Offline, nothing can ask the server, so this is how the app knows
// whose boards to show.
const USER_KEY = "skipli:offlineUser";

// Set by signing out offline: the server hasn't cleared the session cookie
// yet, so the app does that first thing once it's back online.
const SIGN_OUT_KEY = "skipli:signOutPending";

function read(key: string) {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function write(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // Storage blocked: offline access just won't know who was signed in.
  }
}

export const activeUser = () => read(USER_KEY);
export const setActiveUser = (id: string | null) => write(USER_KEY, id);

export const signOutPending = () => read(SIGN_OUT_KEY) === "true";
export const setSignOutPending = (pending: boolean) =>
  write(SIGN_OUT_KEY, pending ? "true" : null);

// Counts the sign-outs on this browser, in any tab, so an answer to "who is
// signed in?" can be told to be from before one.
const SIGN_OUTS_KEY = "skipli:signOuts";

export const signOuts = () => Number(read(SIGN_OUTS_KEY) ?? 0);
export const countSignOut = () => write(SIGN_OUTS_KEY, String(signOuts() + 1));

// The number in the name of each person's Offline copy, which changes when an
// old copy can't be deleted yet.
const copyKey = (userId: string) => `skipli:copyNumber:${userId}`;

export const copyNumber = (userId: string) =>
  Number(read(copyKey(userId)) ?? 0);
export const renameCopy = (userId: string) =>
  write(copyKey(userId), String(copyNumber(userId) + 1));

// Copies still to be deleted, by name, with whose they were (null once
// deleted). Each has its own key, so tabs don't overwrite each other's.
const OLD_COPY_PREFIX = "skipli:oldCopy:";

export const setOldCopy = (name: string, userId: string | null) =>
  write(OLD_COPY_PREFIX + name, userId);

export function oldCopies() {
  try {
    return Object.keys(localStorage)
      .filter((key) => key.startsWith(OLD_COPY_PREFIX))
      .map((key) => ({
        name: key.slice(OLD_COPY_PREFIX.length),
        userId: read(key) ?? "",
      }));
  } catch {
    return [];
  }
}

let session = new AbortController();

// Aborted when the session this tab is in ends, and with it every request
// made during it (apiFetch): none of their answers may reach the next one.
export const sessionSignal = () => session.signal;

export function endSession() {
  session.abort();
  session = new AbortController();
}

// Guest mode, on this browser: "active" while someone uses Skipli without an
// account (their boards are an Offline copy that is never sent), "moving"
// once they've signed in and their boards are still to move into the
// account. Absent otherwise.
const GUEST_KEY = "skipli:guest";

export type GuestState = "active" | "moving";

export const guestState = (): GuestState | null => {
  const value = read(GUEST_KEY);
  return value === "active" || value === "moving" ? value : null;
};
export const setGuestState = (state: GuestState | null) =>
  write(GUEST_KEY, state);

export const isGuest = () => guestState() === "active";

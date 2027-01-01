import { deleteCopy } from "./copy";
import {
  activeUser,
  countSignOut,
  endSession,
  setActiveUser,
  setSignOutPending,
  signOutPending,
} from "./session";
import { isOffline } from "./network";
import { stopPending } from "./pending";
import { requestSessionCookies } from "@/utils/sessionCookies";

// Signs out on this device: deletes this person's Offline copy, including
// Pending changes (the caller confirms that first), and ends
// the session. Offline the server can't clear the session cookie, so that
// is left to finishSignOut once the device is back online.
//
// The session is over on this device before the copy is deleted, so nothing
// still under way, here or in another tab, starts it again.
//
// If someone else has signed in since, in another tab, only this person's copy
// goes: the session, and the device's own record of it, are the other's.
export async function signOut(userId: string) {
  const active = activeUser();
  if (active && active !== userId) {
    stopPending();
    endSession();
    await deleteCopy(userId);
    return;
  }
  setSignOutPending(true);
  countSignOut();
  setActiveUser(null);
  stopPending();
  endSession();
  try {
    await deleteCopy(userId);
  } finally {
    await finishSignOut();
  }
}

// Ends a session on the server that was signed out on this device, unless
// that has been done, or replaced by signing in, while this waited its turn.
export async function finishSignOut() {
  if (!signOutPending() || isOffline()) return;
  try {
    await requestSessionCookies(async (signal) => {
      if (!signOutPending()) return;
      const res = await fetch("/api/auth/signout", { method: "POST", signal });
      if (res.ok) setSignOutPending(false);
    });
  } catch {
    // Still pending, for the next time the app asks.
  }
}

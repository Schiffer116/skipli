import { useEffect, useState } from "react";
import { Users } from "lucide-react";

import UserAvatar from "@/components/UserAvatar";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { fetchBoard } from "@/board/fetch";
import { isJustInvited, removeMember } from "@/board/membership";
import { updateBoard } from "@/offline/copy";
import { useOffline } from "@/offline/network";
import { apiFetch } from "@/utils/apiFetch";
import { socket } from "@/utils/socket";

import { useMe } from "../favorites";
import type { Member } from "../loaders";
import { LeaveBoardButton, RemoveMemberButton } from "./MembershipButtons";

// Who may do what, in one place for roles to slot into later: today every
// member can invite, and only the owner can edit or delete the board, or remove
// someone else. Everyone but the owner can leave.
const canInvite = () => true;

type Invited = { address: string; news: "sent" | "not sent" | "member" };

function newsOf({ address, news }: Invited) {
  switch (news) {
    case "member":
      return `${address} already has access to this board.`;
    case "sent":
      return `We emailed ${address}. They'll see this board when they sign in with that address.`;
    case "not sent":
      return `${address} has access, but no email was sent. Let them know: they'll see this board when they sign in with that address.`;
  }
}

export default function ShareDialog({
  boardId,
  name,
  owner,
  members: loaded,
}: {
  boardId: string;
  name: string;
  owner: string;
  members: Member[];
}) {
  const me = useMe();
  // Inviting needs the server, which finds or creates the person's account.
  const offline = useOffline();
  const [members, setMembers] = useState(loaded);
  // The server's members, once they come, replace the ones loaded first.
  const [shown, setShown] = useState(loaded);
  if (loaded !== shown) {
    setShown(loaded);
    setMembers(loaded);
  }
  // Whose removal isn't finished, and their id once it is known. They stay listed
  // until it is, as the server may have removed them without closing their
  // WebSockets: only removing them again does that.
  const [removals, setRemovals] = useState<{ member: Member; id?: string }[]>(
    [],
  );
  const [email, setEmail] = useState("");
  const [failed, setFailed] = useState(false);
  const [inviting, setInviting] = useState(false);
  // Whom was invited last and how they get to know, while the dialog is open.
  const [invited, setInvited] = useState<Invited | null>(null);

  // Who left or was removed, here or elsewhere.
  useEffect(
    () =>
      socket.onMemberRemoved(async (from, memberId) => {
        if (from !== boardId) return;
        let listed = members;
        if (members.some(isJustInvited)) {
          const board = await fetchBoard(me.id, boardId).catch(() => null);
          listed = board?.members ?? members;
        }
        const left = listed.filter((member) => member.id !== memberId);
        setMembers(left);
        // Shown in the Offline copy too.
        void updateBoard(me.id, boardId, { members: left });
      }),
    [boardId, me.id, members],
  );

  // Not once they have been removed again.
  const newlyInvited =
    invited &&
    members.some(
      ({ email }) => email.toLowerCase() === invited.address.toLowerCase(),
    );

  const isSame = (a: Member, b: Member) =>
    a.email.toLowerCase() === b.email.toLowerCase();
  const listed = [
    ...members,
    ...removals
      .map(({ member }) => member)
      .filter((member) => !members.some((other) => isSame(other, member))),
  ];

  const remove = async (member: Member) => {
    const others = removals.filter((removal) => !isSame(removal.member, member));
    let id: string | undefined = removals.find((removal) =>
      isSame(removal.member, member),
    )?.id;
    if (!isJustInvited(member)) id = member.id;
    else if (!id) {
      const address = member.email.toLowerCase();
      try {
        const board = await fetchBoard(me.id, boardId);
        id = board.members.find(({ email }) => email === address)?.id;
      } catch {
        return false;
      }
    }
    setRemovals([...others, { member, id }]);
    // Without an id they have left already.
    if (id && !(await removeMember(me.id, boardId, id))) return false;
    const without = (members: Member[]) =>
      members.filter((other) => other.id !== member.id && other.id !== id);
    setRemovals(others);
    setMembers(without);
    void updateBoard(me.id, boardId, { members: without(members) });
    return true;
  };

  const invite = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const address = email.trim();
    if (!address || offline || inviting) return;
    const isMember = members.some(
      (member) => member.email.toLowerCase() === address.toLowerCase(),
    );
    setInviting(true);
    setFailed(false);
    setInvited(null);
    try {
      const res = await apiFetch(`/api/boards/${boardId}/invite`, {
        owner: me.id,
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email: address }),
      });
      if (!res.ok) {
        setFailed(true);
        return;
      }
      // An API from before invitation mails answers nothing.
      const answer: { emailSent?: boolean } = await res
        .json()
        .catch(() => ({}));
      setInvited({
        address,
        news: answer.emailSent ? "sent" : isMember ? "member" : "not sent",
      });
    } catch {
      setFailed(true);
      return;
    } finally {
      setInviting(false);
    }

    const shared = isMember
      ? members
      : [
          ...members,
          { id: address, email: address, name: address.split("@")[0] },
        ];
    setMembers(shared);
    setEmail("");
    // Shown in the Offline copy too.
    void updateBoard(me.id, boardId, { members: shared });
  };

  return (
    <Dialog onOpenChange={() => setInvited(null)}>
      <DialogTrigger asChild>
        <Button aria-label="Share" title="Share">
          <Users />
          <span className="max-md:hidden">Share</span>
        </Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Share "{name}"</DialogTitle>
          <DialogDescription className="sr-only">
            Invite people to this board and see who has access.
          </DialogDescription>
        </DialogHeader>
        {canInvite() && (
          <form onSubmit={invite} className="flex flex-col gap-2">
            <div className="flex gap-2">
              <Input
                type="email"
                required
                name="email"
                aria-label="Email address"
                placeholder="Add people by email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
              />
              <Button type="submit" disabled={offline || inviting}>
                Invite
              </Button>
            </div>
            {offline && (
              <p className="text-xs text-muted-foreground">
                Inviting needs a connection
              </p>
            )}
            {newlyInvited && (
              <p role="status" className="text-xs break-words">
                {newsOf(invited)}
              </p>
            )}
            {failed && (
              <p role="alert" className="text-xs text-destructive">
                Couldn't invite that address. Check it and try again.
              </p>
            )}
          </form>
        )}
        {/* A long address is cut off rather than making the dialog wider. */}
        <section aria-label="People with access" className="min-w-0">
          <h3 className="mb-2 text-sm font-semibold">People with access</h3>
          <ul className="flex max-h-64 flex-col gap-1 overflow-y-auto">
            {listed.map((member) => (
              <li key={member.id} className="flex items-center gap-3 py-1">
                <UserAvatar
                  email={member.email}
                  name={member.name}
                  className="size-8 shrink-0 ring-1 ring-border"
                />
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm">
                    {member.name}
                    {member.id === me.id && (
                      <span className="text-muted-foreground"> (you)</span>
                    )}
                  </p>
                  <p className="truncate text-xs text-muted-foreground">
                    {member.email}
                  </p>
                </div>
                {member.id === owner && (
                  <span className="shrink-0 text-xs text-muted-foreground">
                    Owner
                  </span>
                )}
                {me.id === owner && member.id !== owner && (
                  <RemoveMemberButton
                    member={member}
                    boardName={name}
                    onRemove={() => remove(member)}
                  />
                )}
                {member.id === me.id && member.id !== owner && (
                  <LeaveBoardButton boardId={boardId} boardName={name} />
                )}
              </li>
            ))}
          </ul>
          {offline && (me.id !== owner || members.length > 1) && (
            <p className="mt-1 text-xs text-muted-foreground">
              {me.id === owner ? "Removing people" : "Leaving the board"} needs
              a connection
            </p>
          )}
        </section>
      </DialogContent>
    </Dialog>
  );
}

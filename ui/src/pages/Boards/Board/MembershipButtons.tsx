import { useRef, useState, type ReactNode } from "react";
import { useNavigate, useRevalidator } from "react-router";
import { Loader2, UserMinus } from "lucide-react";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { leaveBoard } from "@/board/membership";
import { useOffline } from "@/offline/network";

import { useMe } from "../favorites";
import type { Member } from "../loaders";

// For the owner, beside another member.
export function RemoveMemberButton({
  member,
  boardName,
  onRemove,
}: {
  member: Member;
  boardName: string;
  // Resolves to whether they were removed.
  onRemove: () => Promise<boolean>;
}) {
  const label = `Remove ${member.name}`;
  return (
    <ConfirmedAction
      trigger={
        <Button variant="ghost" size="icon" aria-label={label} title={label}>
          <UserMinus />
        </Button>
      }
      title={`Remove ${member.name}?`}
      description={`${member.email} loses access to "${boardName}" at once. The cards and tasks they made stay. You can invite them again.`}
      action="Remove"
      failure="Couldn't remove them. Try again."
      onConfirm={onRemove}
    />
  );
}

// For a member who isn't the owner, beside themselves.
export function LeaveBoardButton({
  boardId,
  boardName,
}: {
  boardId: string;
  boardName: string;
}) {
  const me = useMe();
  const navigate = useNavigate();
  const { revalidate } = useRevalidator();
  const leavePage = async () => {
    await navigate("/boards");
    // The favorites aren't loaded again just for going there.
    void revalidate();
  };
  return (
    <ConfirmedAction
      trigger={
        <Button variant="outline" size="sm">
          Leave board
        </Button>
      }
      title={`Leave "${boardName}"?`}
      description="You lose access at once, and need a new invitation to come back. The cards and tasks you made stay."
      action="Leave board"
      failure="Couldn't leave the board. Try again."
      onConfirm={() => leaveBoard(me.id, boardId, leavePage)}
    />
  );
}

// A button that asks first, and stays open until what it does is done. It needs
// the server.
function ConfirmedAction({
  trigger,
  title,
  description,
  action,
  failure,
  onConfirm,
}: {
  trigger: ReactNode;
  title: string;
  description: string;
  action: string;
  failure: string;
  onConfirm: () => Promise<boolean>;
}) {
  const offline = useOffline();
  const [open, setOpen] = useState(false);
  const [working, setWorking] = useState(false);
  const [failed, setFailed] = useState(false);
  // The dialog this button is in. It takes the focus if the button is gone.
  const button = useRef<HTMLButtonElement>(null);
  const around = useRef<HTMLElement>(null);

  const confirm = async () => {
    setWorking(true);
    setFailed(false);
    const done = await onConfirm();
    setWorking(false);
    if (done) setOpen(false);
    else setFailed(true);
  };

  return (
    <AlertDialog
      open={open}
      onOpenChange={(open) => {
        if (working) return;
        around.current = button.current?.closest("[role=dialog]") ?? null;
        setOpen(open);
        setFailed(false);
      }}
    >
      <AlertDialogTrigger asChild ref={button} disabled={offline}>
        {trigger}
      </AlertDialogTrigger>
      <AlertDialogContent
        onCloseAutoFocus={(e) => {
          if (button.current) return;
          e.preventDefault();
          around.current?.focus();
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle className="break-words min-w-0">
            {title}
          </AlertDialogTitle>
          <AlertDialogDescription className="break-words min-w-0">
            {description}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {failed && (
          <p role="alert" className="text-sm text-destructive">
            {failure}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={working}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            disabled={offline || working}
            onClick={(e) => {
              // Stays open to show that it's working, and whether it failed.
              e.preventDefault();
              void confirm();
            }}
          >
            {working && <Loader2 className="animate-spin" />}
            {action}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

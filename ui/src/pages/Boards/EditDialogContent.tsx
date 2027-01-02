import { useState } from "react";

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
import {
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { submitOnModEnter } from "@/lib/submitOnModEnter";
import { changedFields } from "@/offline/changes";

type EditDialogContentProps = {
  kind: "board" | "card" | "task";
  name: string;
  description: string;
  // What deleting it deletes, to end the warning's sentence.
  deleted: string;
  autoComplete?: "off";
  close: () => void;
  // Called with the fields that changed, if any did.
  onSave: (changed: { name?: string; description?: string }) => void;
  onDelete: () => void;
};

// The edit dialog of a board, a card or a task.
export default function EditDialogContent(props: EditDialogContentProps) {
  return (
    <DialogContent
      className="sm:max-w-[425px]"
      onClick={(e) => e.stopPropagation()}
    >
      <EditForm {...props} />
    </DialogContent>
  );
}

// Mounted each time the dialog opens. A teammate may change the name or the
// description while it is open: what counts as changed here is what differs from
// what this person was shown, or saving would undo the teammate's change.
function EditForm({
  kind,
  name,
  description,
  deleted,
  autoComplete,
  close,
  onSave,
  onDelete,
}: EditDialogContentProps) {
  const [opened] = useState({ name, description });

  const handleSubmit = (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();

    const formData = new FormData(e.currentTarget);
    const entered = {
      name: formData.get("name") as string,
      description: formData.get("description") as string,
    };
    if (!entered.name) return;

    close();
    const changed = changedFields(opened, entered);
    if (Object.keys(changed).length > 0) onSave(changed);
  };

  return (
    <form onSubmit={handleSubmit} autoComplete={autoComplete}>
      <DialogHeader>
        <DialogTitle>Edit {kind}</DialogTitle>
      </DialogHeader>
      <DialogDescription></DialogDescription>

      <div className="grid gap-4 mt-4">
        <div className="grid gap-3">
          <Label htmlFor={`${kind}-name`}>Name</Label>
          <Input id={`${kind}-name`} name="name" defaultValue={opened.name} />
        </div>
        <div className="grid gap-3">
          <Label htmlFor={`${kind}-description`}>Description</Label>
          <Textarea
            id={`${kind}-description`}
            name="description"
            defaultValue={opened.description}
            onKeyDown={submitOnModEnter}
          />
        </div>
      </div>
      <DialogFooter className="mt-4 flex-row justify-end">
        <AlertDialog>
          <AlertDialogTrigger asChild>
            <Button type="button" variant="destructive" className="mr-auto">
              Delete
            </Button>
          </AlertDialogTrigger>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>Are you absolutely sure?</AlertDialogTitle>
              <AlertDialogDescription>
                This action cannot be undone. This will permanently delete{" "}
                {deleted}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              <AlertDialogAction asChild>
                <DialogClose onClick={onDelete}>Delete</DialogClose>
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        <DialogClose asChild>
          <Button type="button" variant="outline">
            Cancel
          </Button>
        </DialogClose>
        {/* Not a DialogClose: closing unmounts the form before the
            browser submits it, and the edit is lost. */}
        <Button type="submit">Save</Button>
      </DialogFooter>
    </form>
  );
}

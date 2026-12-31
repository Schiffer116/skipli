import { useState } from "react";
import { Edit } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Dialog, DialogTrigger } from "@/components/ui/dialog";
import { make } from "@/offline/pending";

import EditDialogContent from "./EditDialogContent";

type EditBoardDialogProps = {
  id: string;
  name: string;
  description: string;
  // Called once the change is accepted or waits to be sent, to show it.
  onSaved: (name: string, description: string) => void;
  onDeleted: () => void;
};

export default function EditBoardDialog({
  id,
  name,
  description,
  onSaved,
  onDeleted,
}: EditBoardDialogProps) {
  const [open, setOpen] = useState(false);

  const save = async (changed: { name?: string; description?: string }) => {
    const outcome = await make({
      type: "updateBoard",
      boardId: id,
      ...changed,
    });
    if (outcome === "dropped") return;
    onSaved(changed.name ?? name, changed.description ?? description);
  };

  const deleteBoard = async () => {
    const outcome = await make({ type: "deleteBoard", boardId: id });
    if (outcome !== "dropped") onDeleted();
  };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Edit board"
          onClick={(e) => e.stopPropagation()}
        >
          <Edit />
        </Button>
      </DialogTrigger>
      <EditDialogContent
        kind="board"
        name={name}
        description={description}
        deleted="your board and remove your data from our servers."
        close={() => setOpen(false)}
        onSave={save}
        onDelete={deleteBoard}
      />
    </Dialog>
  );
}

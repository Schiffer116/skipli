import { useContext, useState } from "react";
import { Edit } from "lucide-react";
import { useParams } from "react-router";

import { Button } from "@/components/ui/button";
import { Dialog, DialogTrigger } from "@/components/ui/dialog";

import { BoardContext } from "../BoardContext";
import EditDialogContent from "../../EditDialogContent";
import type { CardType } from "./Card";

export default function EditCardDialog({
  id,
  name,
  description,
}: Omit<CardType, "tasks">) {
  const boardId = useParams().boardId!;
  const { make, setCreateTaskFormId, setShowCreateCardForm } =
    useContext(BoardContext)!;
  const [open, setOpen] = useState(false);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Edit card"
          onClick={(e) => {
            e.stopPropagation();
            setCreateTaskFormId(null);
            setShowCreateCardForm(false);
          }}
        >
          <Edit />
        </Button>
      </DialogTrigger>
      {open && (
        <EditDialogContent
          kind="card"
          name={name}
          description={description}
          deleted="your card and all its tasks"
          close={() => setOpen(false)}
          onSave={(changed) =>
            void make({ type: "updateCard", boardId, cardId: id, ...changed })
          }
          onDelete={() =>
            void make({ type: "deleteCard", boardId, cardId: id })
          }
        />
      )}
    </Dialog>
  );
}

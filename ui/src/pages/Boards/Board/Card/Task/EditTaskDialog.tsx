import { useContext, useState } from "react";
import { Edit } from "lucide-react";
import { useParams } from "react-router";

import { Button } from "@/components/ui/button";
import { Dialog, DialogTrigger } from "@/components/ui/dialog";

import { BoardContext } from "../../BoardContext";
import EditDialogContent from "../../../EditDialogContent";
import type { TaskType } from "./Task";

export default function EditTaskDialog({
  id,
  cardId,
  name,
  description,
}: Omit<TaskType, "status">) {
  const boardId = useParams().boardId!;
  const { make, setCreateTaskFormId, setShowCreateCardForm } =
    useContext(BoardContext)!;
  const [open, setOpen] = useState(false);
  const task = { boardId, cardId, taskId: id };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          className="opacity-0 group-hover:opacity-100 focus-visible:opacity-100 pointer-coarse:opacity-100 transition-colors"
          aria-label="Edit task"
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
          kind="task"
          name={name}
          description={description}
          deleted="your task"
          autoComplete="off"
          close={() => setOpen(false)}
          onSave={(changed) =>
            void make({ type: "updateTask", ...task, ...changed })
          }
          onDelete={() => void make({ type: "deleteTask", ...task })}
        />
      )}
    </Dialog>
  );
}

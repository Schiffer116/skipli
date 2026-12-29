import { forwardRef, useState } from "react";
import { useNavigate } from "react-router";

import {
  closestCenter,
  DndContext,
  DragOverlay,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import {
  arrayMove,
  rectSortingStrategy,
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";

import { Card, CardHeader, CardTitle } from "@/components/ui/card";
import UnsentMark from "@/components/UnsentMark";
import { make, usePending } from "@/offline/pending";
import { ago } from "@/offline/time";
import { useListItemOpacity } from "@/utils/dropPreview";
import { OwnKeyboardSensor } from "@/utils/keyboardSensor";
import { OwnMouseSensor, OwnTouchSensor } from "@/utils/pointerSensors";

import type { Board } from "./BoardList";
import EditBoardDialog from "../EditBoardDialog";
import FavoriteButton from "../FavoriteButton";
import { useMe } from "../favorites";
import type { BoardListData } from "../loaders";

type SortableBoardsProps = {
  boards: Board[];
  setBoards: React.Dispatch<React.SetStateAction<Board[]>>;
  offline?: BoardListData["offline"];
  editable?: boolean;
  children?: React.ReactNode;
};

export default function SortableBoards({
  boards,
  setBoards,
  offline,
  editable = false,
  children,
}: SortableBoardsProps) {
  const [activeId, setActiveId] = useState<string | null>(null);
  const activeBoard = boards.find((board) => board.id === activeId);

  const sensors = useSensors(
    useSensor(OwnMouseSensor, {
      activationConstraint: { distance: 5 },
    }),
    useSensor(OwnTouchSensor, {
      activationConstraint: { delay: 250, tolerance: 5 },
    }),
    useSensor(OwnKeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );

  const onDragEnd = async ({ active, over }: DragEndEvent) => {
    setActiveId(null);
    if (!over || active.id === over.id) return;

    const oldBoards = boards;
    const newBoards = arrayMove(
      boards,
      boards.findIndex((board) => board.id === active.id),
      boards.findIndex((board) => board.id === over.id),
    );
    setBoards(newBoards);

    const outcome = await make({
      type: "orderBoards",
      boardIds: newBoards.map((board) => board.id),
    });
    if (outcome === "dropped") setBoards(oldBoards);
  };

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={closestCenter}
      onDragStart={({ active }) => setActiveId(String(active.id))}
      onDragCancel={() => setActiveId(null)}
      onDragEnd={onDragEnd}
    >
      <SortableContext items={boards} strategy={rectSortingStrategy}>
        <div className="flex flex-wrap items-start gap-8">
          {boards.map((board) => (
            <SortableBoardTile
              key={board.id}
              board={board}
              setBoards={setBoards}
              editable={editable}
              savedAt={offline?.savedAt[board.id]}
            />
          ))}
          {children}
        </div>
      </SortableContext>
      <DragOverlay className="rounded-lg shadow-xl dark:shadow-black/60">
        {activeBoard && (
          <BoardTile
            board={activeBoard}
            setBoards={setBoards}
            editable={editable}
            savedAt={offline?.savedAt[activeBoard.id]}
          />
        )}
      </DragOverlay>
    </DndContext>
  );
}

type BoardTileProps = {
  board: Board;
  setBoards: React.Dispatch<React.SetStateAction<Board[]>>;
  editable: boolean;
  savedAt?: number;
};

function SortableBoardTile(props: BoardTileProps) {
  const {
    attributes,
    listeners,
    transform,
    transition,
    isDragging,
    setNodeRef,
  } = useSortable({
    id: props.board.id,
  });

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
    opacity: useListItemOpacity(isDragging),
  };

  return (
    <BoardTile
      ref={setNodeRef}
      style={style}
      {...props}
      {...attributes}
      {...listeners}
    />
  );
}

const BoardTile = forwardRef<
  HTMLDivElement,
  BoardTileProps & React.HTMLAttributes<HTMLDivElement>
>(({ board, setBoards, editable, savedAt, ...rest }, ref) => {
  const navigate = useNavigate();
  const me = useMe();
  const unsent = usePending().waitingIds.has(board.id);

  return (
    <Card
      ref={ref}
      {...rest}
      className={`group relative w-full max-w-xs aspect-video cursor-pointer p-4 gap-2 border-t-4 hover:bg-accent/40 ${board.owner === me.id ? "border-t-primary" : "border-t-link"}`}
      // A click outside the edit dialog bubbles here too, through React.
      onClick={(e) => {
        if (e.currentTarget.contains(e.target as Node)) {
          navigate(`/boards/${board.id}`);
        }
      }}
    >
      <CardHeader className="flex justify-between items-center p-0">
        <CardTitle className="text-link group-hover:underline">
          {board.name}
        </CardTitle>
        <div className="flex items-center">
          {unsent && <UnsentMark />}
          <FavoriteButton board={board} />
          {editable && (
            <EditBoardDialog
              {...board}
              onSaved={(name, description) =>
                setBoards((boards) =>
                  boards.map((b) =>
                    b.id === board.id ? { ...b, name, description } : b,
                  ),
                )
              }
              onDeleted={() =>
                setBoards((boards) => boards.filter((b) => b.id !== board.id))
              }
            />
          )}
        </div>
      </CardHeader>
      {board.description && (
        <p className="text-sm text-muted-foreground line-clamp-2 break-words whitespace-pre-wrap">
          {board.description}
        </p>
      )}
      <p className="mt-auto flex justify-between gap-2 text-xs text-muted-foreground tabular-nums">
        {savedAt !== undefined && <span>Updated {ago(savedAt)}</span>}
        <span className="ml-auto">
          {board.doneCount} / {board.taskCount} done
        </span>
      </p>
    </Card>
  );
});

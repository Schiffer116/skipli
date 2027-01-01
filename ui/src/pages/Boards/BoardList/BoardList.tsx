import { CircleAlert, Plus } from "lucide-react";
import { useEffect, useState } from "react";
import { Link, useLoaderData, useRevalidator } from "react-router";

import { Button } from "@/components/ui/button";
import { useOffline } from "@/offline/network";

import { revisionOf } from "@/utils/revision";

import CreateBoardForm from "./CreateBoardForm";
import SortableBoards from "./SortableBoards";
import type { BoardListData } from "../loaders";
import { useGuest } from "../favorites";

export type Board = {
  id: string;
  name: string;
  owner: string;
  description: string;
  favorite: boolean;
  // Where the favorites bar puts it; none (or 0) for a favorite from before
  // the bar had its own order.
  favoriteOrder?: number;
  taskCount: number;
  doneCount: number;
};

// Keyed by the loader's data, so reloading it starts the list afresh.
export default function BoardListRoute() {
  const loaderData = useLoaderData<BoardListData>();
  useReloadOnConnectionChange(loaderData);
  return <BoardList key={revisionOf(loaderData)} loaderData={loaderData} />;
}

// Which boards are listed and which can be changed differ offline, so the
// list loads again when the connection comes or goes. Changes made from the
// list are already in the Offline copy, so nothing on screen is lost. A
// guest's list is the same either way.
function useReloadOnConnectionChange(loaderData: BoardListData) {
  const guest = useGuest();
  const offline = useOffline() && !guest;
  const { revalidate, state } = useRevalidator();
  const loadedOffline = loaderData.offline !== undefined;

  useEffect(() => {
    if (offline !== loadedOffline && state === "idle") void revalidate();
  }, [offline, loadedOffline, state, revalidate]);
}

function BoardList({ loaderData }: { loaderData: BoardListData }) {
  const offline = loaderData.offline;
  const [boards, setBoards] = useState(loaderData.boards);
  const [teamBoards, setTeamBoards] = useState(loaderData.teamBoards);
  const [showCreateBoardForm, setShowCreateBoardForm] = useState(false);

  return (
    <div className="flex flex-col gap-10 px-10 py-8">
      {loaderData.failed && (
        <LoadingFailed signIn={loaderData.failed === "session"} />
      )}
      <div className="flex flex-col gap-4">
        <h1 className="text-2xl font-bold">Your boards</h1>
        <SortableBoards
          boards={boards}
          setBoards={setBoards}
          offline={offline}
          editable
        >
          {showCreateBoardForm ? (
            <CreateBoardForm
              setBoards={setBoards}
              setShowCreateBoardForm={setShowCreateBoardForm}
            />
          ) : (
            <Button
              variant="ghost"
              className="max-w-xs h-full aspect-video w-full rounded-lg border-2 border-dashed border-border bg-card/60 hover:border-link hover:bg-accent text-muted-foreground hover:text-link"
              onClick={() => setShowCreateBoardForm(true)}
            >
              <Plus className="h-5 w-5" />
              Create new board
            </Button>
          )}
        </SortableBoards>
      </div>

      {teamBoards.length > 0 && (
        <div className="flex flex-col gap-4">
          <h2 className="text-xl font-bold">Your teams</h2>
          <SortableBoards
            boards={teamBoards}
            setBoards={setTeamBoards}
            offline={offline}
          />
        </div>
      )}

      {offline?.missing && (
        <p className="text-sm text-muted-foreground">
          Some boards aren't available offline. Boards you open while online are
          kept on this device.
        </p>
      )}
    </div>
  );
}

// signIn: whether signing in again may help.
function LoadingFailed({ signIn }: { signIn: boolean }) {
  const { revalidate, state } = useRevalidator();
  return (
    <div
      role="alert"
      className="flex flex-wrap items-center gap-3 rounded-md border border-destructive/30 bg-destructive/10 px-4 py-2 text-sm"
    >
      <CircleAlert className="size-4 shrink-0 text-destructive" aria-hidden />
      <p className="min-w-0">
        Your boards couldn't be loaded. This is how they were when last seen on
        this device.
      </p>
      <Button
        variant="outline"
        size="sm"
        disabled={state !== "idle"}
        onClick={() => void revalidate()}
      >
        Try again
      </Button>
      {signIn && (
        <Button asChild variant="outline" size="sm">
          <Link to="/login">Sign in again</Link>
        </Button>
      )}
    </div>
  );
}

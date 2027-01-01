import { createRoot } from "react-dom/client";
import "./index.css";
import { createBrowserRouter, data, Navigate } from "react-router";
import { RouterProvider } from "react-router/dom";

import Boards from "@/pages/Boards/Boards";
import BoardList from "@/pages/Boards/BoardList/BoardList";
import Login from "@/pages/Login";
import Verify from "@/pages/Verify";
import AcceptInvite from "@/pages/AcceptInvite";
import ErrorPage from "@/pages/ErrorPage";
import BoardView from "@/pages/Boards/BoardView";
import {
  boardListLoader,
  boardsLoader,
  boardsShouldRevalidate,
  boardViewLoader,
} from "@/pages/Boards/loaders";
import UpdatePrompt from "@/components/UpdatePrompt";
import { Toaster } from "@/components/ui/sonner";
import {
  deleteOldCopies,
  forgetBoard,
  onDeletedElsewhere,
} from "@/offline/copy";
import { isLeaving } from "@/board/membership";
import { stopPending } from "@/offline/pending";
import { endSession } from "@/offline/session";
import { socket } from "@/utils/socket";
import { toast } from "sonner";
import { keepFocusVisible } from "@/utils/keepFocusVisible";
import { watchTheme } from "@/utils/theme";

keepFocusVisible();
watchTheme();

const router = createBrowserRouter([
  {
    // Pathless root so any error not handled deeper, including ones thrown
    // while rendering pages outside /boards, still gets a real error page.
    errorElement: <ErrorPage fullPage />,
    children: [
      {
        path: "/",
        Component: () => <Navigate to="/boards" replace />,
      },
      {
        path: "/boards",
        Component: Boards,
        loader: boardsLoader,
        shouldRevalidate: boardsShouldRevalidate,
        children: [
          {
            // Errors here render inside the Boards layout, keeping the nav.
            errorElement: <ErrorPage />,
            children: [
              {
                index: true,
                Component: BoardList,
                loader: boardListLoader,
              },
              {
                path: ":boardId",
                Component: BoardView,
                loader: boardViewLoader,
              },
            ],
          },
        ],
      },
      {
        path: "/login",
        Component: Login,
      },
      {
        path: "/verify",
        Component: Verify,
      },
      {
        path: "/boards/:boardId/invite/accept",
        Component: AcceptInvite,
      },
      {
        path: "*",
        loader: () => {
          throw data(null, { status: 404, statusText: "Not Found" });
        },
      },
    ],
  },
]);
// A teammate renamed the open board: load its data again.
socket.onUpdated(() => void router.revalidate());

// A teammate deleted the open board: leave it, and forget the device's copy.
socket.onDeleted((boardId, userId) => {
  void forgetBoard(userId, boardId);
  toast("This board was deleted");
  void router.navigate("/boards");
});

// This person is no longer a member of the open board: forget the device's copy,
// and load the page again, which says so and leads to their boards.
socket.onRemoved((boardId, userId) => {
  if (isLeaving(boardId)) return;
  void forgetBoard(userId, boardId)
    .catch(() => {})
    .then(() => router.revalidate());
});

// Another tab signed out, or moved a guest's boards into an account: the
// session is over here too. Loading the boards again finds out who is signed
// in now, if anyone.
onDeletedElsewhere(() => {
  stopPending();
  endSession();
  if (router.state.location.pathname.startsWith("/boards")) {
    void router.navigate("/boards");
  }
});

void deleteOldCopies();

createRoot(document.getElementById("root")!).render(
  <>
    <RouterProvider router={router} />
    <UpdatePrompt />
    <Toaster />
  </>,
);

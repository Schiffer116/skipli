import type { ContextType, ReactNode } from "react";
import { render } from "@testing-library/react";
import { createMemoryRouter, RouterProvider } from "react-router";

import { BoardContext } from "./BoardContext";

// For tests: renders part of a board as it is on the page of board b1.
export function renderInBoard(
  element: ReactNode,
  context: Partial<NonNullable<ContextType<typeof BoardContext>>>,
) {
  const router = createMemoryRouter(
    [
      {
        path: "/boards/:boardId",
        element: (
          <BoardContext.Provider
            value={{
              make: async () => {},
              setShowCreateCardForm: () => {},
              createTaskFormId: null,
              setCreateTaskFormId: () => {},
              ...context,
            }}
          >
            {element}
          </BoardContext.Provider>
        ),
      },
    ],
    { initialEntries: ["/boards/b1"] },
  );
  render(<RouterProvider router={router} />);
}

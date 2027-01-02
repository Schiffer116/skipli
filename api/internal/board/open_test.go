package board

import (
	"context"
	"encoding/json"
	"net/http"
)

// read opens a board as the route does, and decodes the answer.
func (h *Handler) read(ctx context.Context, boardID, userID string) (whole Whole, status int, err error) {
	answer, status, err := h.boards.Open(ctx, boardID, userID, h.names)
	if err == nil && status == http.StatusOK {
		err = json.Unmarshal(answer.Text(), &whole)
	}
	return whole, status, err
}

package server

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
)

// registerPresence serves who has a board open. The app reads it each time
// the board's socket opens, since the socket only tells of later changes.
// mayOpen answers as access.Check does.
func registerPresence(router *http.ServeMux, mayOpen func(ctx context.Context, boardID, userID string) (int, error), tokens *auth.TokenVerifier, roster broadcast.Roster) {
	router.HandleFunc("GET /boards/{id}/presence", board.RequireAccess(mayOpen, tokens, "id", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(roster.Present(req.Context(), req.PathValue("id")))
	}))
}

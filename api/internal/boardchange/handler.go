package boardchange

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// maxBody is far more than any Board change needs.
const maxBody = 128 << 10

// Handler takes Board changes over HTTP, and broadcasts the ones it accepts
// to the board's open connections before it answers.
type Handler struct {
	db          *dynamodb.Client
	table       string
	tokens      *auth.TokenVerifier
	store       *Store
	memory      Memory
	broadcaster broadcast.Broadcaster
}

// Memory is boards kept in front of the table: boardmemory.Memory.
type Memory interface {
	// Access answers whether someone may change a board, as access.Check does.
	Access(ctx context.Context, boardID, userID string) (int, error)
	// Change saves a change as Store.Apply does, if userID is a member at that
	// moment, and refuses it with 403 otherwise. It runs saved after a change that
	// was saved, for those of one board in the order of saving.
	Change(ctx context.Context, userID string, c Change, saved func()) error
}

// KeepIn has the handler make its changes through memory.
func (h *Handler) KeepIn(memory Memory) *Handler {
	h.memory = memory
	return h
}

func NewHandler(db *dynamodb.Client, table string, tokens *auth.TokenVerifier, broadcaster broadcast.Broadcaster) *Handler {
	return &Handler{db: db, table: table, tokens: tokens, store: NewStore(db, table), broadcaster: broadcaster}
}

func (h *Handler) RegisterRoutes(router *http.ServeMux) {
	post := board.RequireMember(h.db, h.table, h.tokens, "boardId", h.post)
	if h.memory != nil {
		post = board.RequireAccess(h.memory.Access, h.tokens, "boardId", h.post)
	}
	router.HandleFunc("POST /boards/{boardId}/changes", post)
}

// apply saves a change, even if the browser has gone meanwhile, and then runs saved.
func (h *Handler) apply(ctx context.Context, c Change, saved func()) error {
	if h.memory == nil {
		saving, cancel := board.Saving(ctx)
		defer cancel()
		if err := h.store.Apply(saving, c); err != nil {
			return err
		}
		saved()
		return nil
	}
	user, _ := auth.UserFromContext(ctx)
	return h.memory.Change(ctx, user.ID, c, saved)
}

// post applies the change in the body. A refusal answers with its status (see
// Refusal) so the app can tell a change the board can't take from a failure.
func (h *Handler) post(w http.ResponseWriter, req *http.Request) {
	var change Change
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxBody)).Decode(&change); err != nil {
		http.Error(w, "not a change", http.StatusBadRequest)
		return
	}
	if change.BoardID != req.PathValue("boardId") {
		http.Error(w, "change is for another board", http.StatusBadRequest)
		return
	}

	err := h.apply(req.Context(), change, func() {
		h.broadcaster.Broadcast(context.WithoutCancel(req.Context()), change.BoardID, broadcast.Message{
			Type:   broadcast.Change,
			ID:     req.Header.Get(broadcast.ChangeIDHeader),
			Change: change,
		})
	})
	if err != nil {
		status := Status(err)
		if status == http.StatusInternalServerError {
			requestlog.Error(req.Context(), "failed to apply change", err, slog.String("type", change.Type))
			http.Error(w, "failed to apply change", status)
			return
		}
		http.Error(w, err.Error(), status)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

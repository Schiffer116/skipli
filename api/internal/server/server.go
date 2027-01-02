package server

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardchange"
	"github.com/Schiffer116/skipli/api/internal/boardmemory"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/config"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/invitation"
	"github.com/Schiffer116/skipli/api/internal/profile"
	"github.com/Schiffer116/skipli/api/internal/realtime"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// NewRouter serves the HTTP API: page loads, every change, sign-in, invites
// and profiles. What it saves on a board is passed to broadcaster.
func NewRouter(c config.Config, rt interface {
	broadcast.Broadcaster
	broadcast.Roster
	memoryUser
}) http.Handler {
	idp := cognitoidentityprovider.NewFromConfig(c.AWS, func(o *cognitoidentityprovider.Options) {
		o.Region = c.PoolRegion
	})
	copies := boardCopies{check: c.BoardMemory.Check}
	if c.BoardMemory.Limit > 0 {
		copies.store = copystore.NewMap(c.BoardMemory.Limit, (*boardmemory.Copy).Size)
	}
	return newRouter(c.DB, idp, c.Tokens, c.PoolID, c.ClientID, c.Table, auth.CanReceiveMail, rt, rt, c.BoardDecoder, copies, c.InvitationMailer)
}

// boardCopies is where boards are kept in front of the table, if store is set, and
// whether they are only checked.
type boardCopies struct {
	store copystore.Store[*boardmemory.Copy]
	check bool
}

// memoryUser opens WebSockets by what is in memory.
type memoryUser interface {
	KeepIn(realtime.Memory, *profile.Store)
}

// newRouter wires the routes onto already-built clients, so tests can run the
// real router against fakes. canReceiveMail stands in for the invite
// address's DNS check.
func newRouter(db *dynamodb.Client, idp *cognitoidentityprovider.Client, tokens *auth.TokenVerifier, poolID, clientID, tableName string, canReceiveMail func(context.Context, string) bool, broadcaster broadcast.Broadcaster, roster broadcast.Roster, decoder board.Decoder, copies boardCopies, invitations *invitation.Mailer) http.Handler {
	router := http.NewServeMux()

	users := auth.NewDirectory(idp, poolID)

	profiles := profile.NewStore(db, tableName)
	mayOpen := func(ctx context.Context, boardID, userID string) (int, error) {
		return access.Check(ctx, db, tableName, boardID, userID)
	}
	profile.NewHandler(profiles, tokens).RegisterRoutes(router)
	boards := board.NewHandler(db, tableName, tokens, users, profiles, canReceiveMail, broadcaster, decoder, invitations)
	changes := boardchange.NewHandler(db, tableName, tokens, broadcaster)
	if copies.store != nil {
		memory := boardmemory.New(db, tableName, board.NewReader(db, tableName, decoder), copies.store)
		if copies.check {
			memory = boardmemory.NewCheck(memory)
		} else {
			profiles.Remember()
			mayOpen = memory.Access
			boards.RememberLists(memory)
			if sockets, ok := broadcaster.(memoryUser); ok {
				sockets.KeepIn(memory, profiles)
			}
		}
		boards.KeepIn(memory)
		changes.KeepIn(memory)
	}
	boards.RegisterRoutes(router)
	changes.RegisterRoutes(router)
	auth.NewHandler(idp, clientID, users, tokens, auth.NewCooldown(db, tableName, "SEND_COOLDOWN", auth.SendCooldown), canReceiveMail).RegisterRoutes(router)
	registerPresence(router, mayOpen, tokens, roster)

	api := http.NewServeMux()
	api.Handle("/api/", http.StripPrefix("/api", requestlog.Requests(router)))
	return withCORS(withCompression(api))
}

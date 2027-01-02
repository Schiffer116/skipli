package server

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardchange"
	"github.com/Schiffer116/skipli/api/internal/boardmemory"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/config"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/invitation"
	"github.com/Schiffer116/skipli/api/internal/profile"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// NewRouter serves the HTTP API: page loads, every change, sign-in, invites
// and profiles. What it saves on a board is passed to broadcaster.
func NewRouter(c config.Config, rt interface {
	broadcast.Broadcaster
	broadcast.Roster
}) http.Handler {
	idp := cognitoidentityprovider.NewFromConfig(c.AWS, func(o *cognitoidentityprovider.Options) {
		o.Region = c.PoolRegion
	})
	var copies copystore.Store[*boardmemory.Copy]
	if c.BoardMemoryLimit > 0 {
		copies = copystore.NewMap(c.BoardMemoryLimit, (*boardmemory.Copy).Size)
	}
	return newRouter(c.DB, idp, c.Tokens, c.PoolID, c.ClientID, c.Table, auth.CanReceiveMail, rt, rt, c.BoardDecoder, copies, c.InvitationMailer)
}

// newRouter wires the routes onto already-built clients, so tests can run the
// real router against fakes. canReceiveMail stands in for the invite
// address's DNS check. copies is where boards are kept in front of the table, or
// nil.
func newRouter(db *dynamodb.Client, idp *cognitoidentityprovider.Client, tokens *auth.TokenVerifier, poolID, clientID, tableName string, canReceiveMail func(context.Context, string) bool, broadcaster broadcast.Broadcaster, roster broadcast.Roster, decoder board.Decoder, copies copystore.Store[*boardmemory.Copy], invitations *invitation.Mailer) http.Handler {
	router := http.NewServeMux()

	users := auth.NewDirectory(idp, poolID)

	profiles := profile.NewStore(db, tableName)
	profile.NewHandler(profiles, tokens).RegisterRoutes(router)
	boards := board.NewHandler(db, tableName, tokens, users, profiles, canReceiveMail, broadcaster, decoder, invitations)
	changes := boardchange.NewHandler(db, tableName, tokens, broadcaster)
	if copies != nil {
		memory := boardmemory.New(db, tableName, board.NewReader(db, tableName, decoder), copies)
		boards.KeepIn(memory)
		changes.KeepIn(memory)
	}
	boards.RegisterRoutes(router)
	changes.RegisterRoutes(router)
	auth.NewHandler(idp, clientID, users, tokens, auth.NewCooldown(db, tableName, "SEND_COOLDOWN", auth.SendCooldown), canReceiveMail).RegisterRoutes(router)
	registerPresence(router, db, tableName, tokens, roster)

	api := http.NewServeMux()
	api.Handle("/api/", http.StripPrefix("/api", requestlog.Requests(router)))
	return withCORS(withCompression(api))
}

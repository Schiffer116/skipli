package server

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardchange"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/config"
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
	return newRouter(c.DB, idp, c.Tokens, c.PoolID, c.ClientID, c.Table, auth.CanReceiveMail, rt, rt, c.BoardDecoder, c.InvitationMailer)
}

// newRouter wires the routes onto already-built clients, so tests can run the
// real router against fakes. canReceiveMail stands in for the invite
// address's DNS check.
func newRouter(db *dynamodb.Client, idp *cognitoidentityprovider.Client, tokens *auth.TokenVerifier, poolID, clientID, tableName string, canReceiveMail func(context.Context, string) bool, broadcaster broadcast.Broadcaster, roster broadcast.Roster, decoder board.Decoder, invitations *invitation.Mailer) http.Handler {
	router := http.NewServeMux()

	users := auth.NewDirectory(idp, poolID)

	profiles := profile.NewStore(db, tableName)
	profile.NewHandler(profiles, tokens).RegisterRoutes(router)
	board.NewHandler(db, tableName, tokens, users, profiles, canReceiveMail, broadcaster, decoder, invitations).RegisterRoutes(router)
	auth.NewHandler(idp, clientID, users, tokens, auth.NewCooldown(db, tableName, "SEND_COOLDOWN", auth.SendCooldown), canReceiveMail).RegisterRoutes(router)
	boardchange.NewHandler(db, tableName, tokens, broadcaster).RegisterRoutes(router)
	registerPresence(router, db, tableName, tokens, roster)

	api := http.NewServeMux()
	api.Handle("/api/", http.StripPrefix("/api", requestlog.Requests(router)))
	return withCORS(withCompression(api))
}

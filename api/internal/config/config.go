// Package config builds what both the HTTP and the realtime API start from:
// AWS clients, the table, and the user pool's token verifier.
package config

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardmemory"
	"github.com/Schiffer116/skipli/api/internal/invitation"
)

type Config struct {
	AWS      aws.Config
	DB       *dynamodb.Client
	Table    string
	PoolID   string
	ClientID string
	// PoolRegion is where the user pool lives, which may differ from the
	// API's own region.
	PoolRegion string
	Tokens     *auth.TokenVerifier
	// BoardDecoder decodes a board when it is opened.
	BoardDecoder board.Decoder
	// BoardMemory is how a server keeps boards in memory.
	BoardMemory boardmemory.Setting
	// InvitationMailer is nil where EMAIL_FROM and APP_URL aren't both set, as
	// on a Server Deployment: invitations then work without a mail.
	InvitationMailer *invitation.Mailer
}

func Load() Config {
	ctx := context.Background()

	poolID := os.Getenv("USER_POOL_ID")
	clientID := os.Getenv("USER_POOL_CLIENT_ID")
	table := os.Getenv("TABLE_NAME")
	if poolID == "" || clientID == "" {
		log.Fatal("USER_POOL_ID and USER_POOL_CLIENT_ID must be set")
	}
	if table == "" {
		table = "Skipli"
	}

	decoder, err := board.ParseDecoder(os.Getenv("BOARD_DECODER"))
	if err != nil {
		log.Fatalf("BOARD_DECODER: %v", err)
	}
	log.Printf("board decoder: %s", decoder)

	memory, err := boardmemory.ParseSetting(os.Getenv("BOARD_MEMORY"), os.Getenv("BOARD_MEMORY_LIMIT"), os.Getenv("AWS_LAMBDA_RUNTIME_API") != "")
	if err != nil {
		log.Fatalf("BOARD_MEMORY: %v", err)
	}
	switch {
	case memory.Check:
		log.Printf("board memory: check, up to %d MiB; what others write to the table %s is logged as a difference", memory.Limit>>20, table)
	case memory.Limit > 0:
		log.Printf("board memory: on, up to %d MiB; nothing else may write to the table %s, or people are shown old boards", memory.Limit>>20, table)
	}

	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithHTTPClient(newHTTPClient()))
	if err != nil {
		log.Fatalf("unable to load SDK config: %v", err)
	}

	poolRegion, _, _ := strings.Cut(poolID, "_")
	tokens, err := auth.NewTokenVerifier(ctx, poolRegion, poolID, clientID)
	if err != nil {
		log.Fatalf("unable to load user pool keys: %v", err)
	}

	db := dynamodb.NewFromConfig(cfg)
	// The sender's identity is in the user pool's region, which mails from it too.
	ses := sesv2.NewFromConfig(cfg, func(o *sesv2.Options) { o.Region = poolRegion })

	return Config{
		AWS:              cfg,
		DB:               db,
		Table:            table,
		PoolID:           poolID,
		ClientID:         clientID,
		PoolRegion:       poolRegion,
		Tokens:           tokens,
		BoardDecoder:     decoder,
		BoardMemory:      memory,
		InvitationMailer: invitation.NewMailer(ses, db, table, os.Getenv("EMAIL_FROM"), os.Getenv("APP_URL")),
	}
}

// maxIdleConnections is how many connections to one AWS service stay open for
// reuse. The SDK keeps 10: with more requests at once than that, most calls
// open an encrypted connection of their own, which costs a busy server the
// processor time it needs to catch up.
const maxIdleConnections = 512

// All calls to Cognito share one HTTP/2 connection. If the network stops
// delivering on it without closing it, every call waits on it, for everyone,
// which can last many minutes. So a connection that has been silent for
// silenceLimit is asked for a sign of life, and replaced if none comes within
// pingLimit. The SDK then sends the calls again.
//
// Not on a Lambda: its process is frozen between requests, so pingLimit has
// often passed when it wakes, and healthy connections would be replaced.
const (
	silenceLimit = 3 * time.Second
	pingLimit    = 3 * time.Second
)

func newHTTPClient() *awshttp.BuildableClient {
	return awshttp.NewBuildableClient().WithTransportOptions(func(transport *http.Transport) {
		transport.MaxIdleConns = maxIdleConnections
		transport.MaxIdleConnsPerHost = maxIdleConnections
		if os.Getenv("AWS_LAMBDA_RUNTIME_API") == "" {
			transport.HTTP2 = &http.HTTP2Config{SendPingTimeout: silenceLimit, PingTimeout: pingLimit}
		}
	})
}

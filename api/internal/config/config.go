// Package config builds what both the HTTP and the realtime API start from:
// AWS clients, the table, and the user pool's token verifier.
package config

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/Schiffer116/skipli/api/internal/auth"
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

	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithHTTPClient(newHTTPClient()))
	if err != nil {
		log.Fatalf("unable to load SDK config: %v", err)
	}

	poolRegion, _, _ := strings.Cut(poolID, "_")
	tokens, err := auth.NewTokenVerifier(ctx, poolRegion, poolID, clientID)
	if err != nil {
		log.Fatalf("unable to load user pool keys: %v", err)
	}

	return Config{
		AWS:        cfg,
		DB:         dynamodb.NewFromConfig(cfg),
		Table:      table,
		PoolID:     poolID,
		ClientID:   clientID,
		PoolRegion: poolRegion,
		Tokens:     tokens,
	}
}

// maxIdleConnections is how many connections to one AWS service stay open for
// reuse. The SDK keeps 10: with more requests at once than that, most calls
// open an encrypted connection of their own, which costs a busy server the
// processor time it needs to catch up.
const maxIdleConnections = 512

func newHTTPClient() *awshttp.BuildableClient {
	return awshttp.NewBuildableClient().WithTransportOptions(func(transport *http.Transport) {
		transport.MaxIdleConns = maxIdleConnections
		transport.MaxIdleConnsPerHost = maxIdleConnections
	})
}

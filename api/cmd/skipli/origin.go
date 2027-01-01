package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// originSecretHeader carries the secret that CloudFront adds to what it sends
// to the API of a private environment (infra/private_access.tf).
const originSecretHeader = "X-Origin-Secret"

type handler = func(context.Context, json.RawMessage) (any, error)

// requireOrigin refuses what reached a Gateway address without passing
// CloudFront. With no secret, as in Production, everything is admitted.
//
// Of a WebSocket only $connect carries headers; the later events belong to a
// connection that was admitted then. The refusal is a 503 because the app
// discards waiting changes and saved boards on a 403 or 404.
func requireOrigin(secret string, next handler) handler {
	if secret == "" {
		return next
	}
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var event struct {
			Headers        map[string]string `json:"headers"`
			RequestContext struct {
				ConnectionID string `json:"connectionId"`
				RouteKey     string `json:"routeKey"`
			} `json:"requestContext"`
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return nil, err
		}
		socket := event.RequestContext.ConnectionID != ""
		if socket && event.RequestContext.RouteKey != "$connect" {
			return next(ctx, raw)
		}
		for name, value := range event.Headers {
			if strings.EqualFold(name, originSecretHeader) && subtle.ConstantTimeCompare([]byte(value), []byte(secret)) == 1 {
				return next(ctx, raw)
			}
		}
		slog.InfoContext(ctx, "refused, as it did not come through CloudFront", "socket", socket, "status", http.StatusServiceUnavailable)
		if socket {
			return events.APIGatewayProxyResponse{StatusCode: http.StatusServiceUnavailable}, nil
		}
		return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusServiceUnavailable}, nil
	}
}

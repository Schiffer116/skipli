package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

func TestRequireOrigin(t *testing.T) {
	for _, test := range []struct {
		name, secret, event string
		admitted            bool
	}{
		{"public environment", "", `{"requestContext":{"http":{"method":"GET"}}}`, true},
		{"HTTP with the secret", "s", `{"headers":{"x-origin-secret":"s"},"requestContext":{"http":{"method":"GET"}}}`, true},
		{"HTTP without", "s", `{"requestContext":{"http":{"method":"GET"}}}`, false},
		{"HTTP with another", "s", `{"headers":{"x-origin-secret":"t"},"requestContext":{"http":{"method":"GET"}}}`, false},
		{"HTTP with the secret twice", "s", `{"headers":{"x-origin-secret":"s,s"},"requestContext":{"http":{"method":"GET"}}}`, false},
		{"socket opens with the secret", "s", `{"headers":{"X-Origin-Secret":"s"},"requestContext":{"connectionId":"c","routeKey":"$connect"}}`, true},
		{"socket opens without", "s", `{"requestContext":{"connectionId":"c","routeKey":"$connect"}}`, false},
		{"socket opens with another", "s", `{"headers":{"X-Origin-Secret":"t"},"requestContext":{"connectionId":"c","routeKey":"$connect"}}`, false},
		{"ping of an open socket", "s", `{"requestContext":{"connectionId":"c","routeKey":"$default"}}`, true},
		{"socket closes", "s", `{"requestContext":{"connectionId":"c","routeKey":"$disconnect"}}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			admitted := false
			out, err := requireOrigin(test.secret, func(context.Context, json.RawMessage) (any, error) {
				admitted = true
				return nil, nil
			})(context.Background(), json.RawMessage(test.event))
			if err != nil || admitted != test.admitted {
				t.Fatalf("admitted = %v, error = %v, want admitted = %v", admitted, err, test.admitted)
			}
			if test.admitted {
				return
			}
			// On a 403 or 404 the app would discard what it keeps.
			status := 0
			switch res := out.(type) {
			case events.APIGatewayV2HTTPResponse:
				status = res.StatusCode
			case events.APIGatewayProxyResponse:
				status = res.StatusCode
			}
			if status != http.StatusServiceUnavailable {
				t.Errorf("refused with %+v, want a 503", out)
			}
		})
	}
}

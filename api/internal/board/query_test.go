package board

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/profile"
)

// Errors must stay the SDK's own, which it decides by whether to retry.
func TestReadRetriesAThrottledQuery(t *testing.T) {
	queries, throttled := 0, 1
	answers := httptest.NewServer(awsfake.Handler(func(op string, _ map[string]any) (int, any) {
		if op != "Query" {
			return 200, map[string]any{}
		}
		queries++
		if queries <= throttled {
			return 400, map[string]any{"__type": "com.amazonaws.dynamodb.v20120810#ProvisionedThroughputExceededException", "message": "slow down"}
		}
		return 200, map[string]any{"Items": []any{
			item("MEMBER#u1", map[string]any{"Member": s("u1"), "Email": s("ann@example.com")}),
			item("META", map[string]any{"ID": s("b1"), "Owner": s("u1"), "Name": s("Zoë \"quoted\" 🎉"), "Description": s("")}),
		}}
	}))
	defer answers.Close()
	db := dynamodb.New(dynamodb.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(answers.URL),
		Credentials:  aws.AnonymousCredentials{},
		Retryer: retry.NewStandard(func(o *retry.StandardOptions) {
			o.MaxAttempts = 2
			o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
		}),
	})
	h := NewHandler(db, "Skipli", nil, nil, profile.NewStore(db, "Skipli"), nil, nil, testDecoder, nil)

	whole, status, err := h.read(context.Background(), "b1", "u1")
	if err != nil || status != http.StatusOK || whole.Name != `Zoë "quoted" 🎉` {
		t.Errorf("got %q, %d, %v", whole.Name, status, err)
	}
	if queries != 2 {
		t.Errorf("made %d Query calls, want 2", queries)
	}

	queries, throttled = 0, 2
	_, _, err = h.read(context.Background(), "b1", "u1")
	var exceeded *types.ProvisionedThroughputExceededException
	if !errors.As(err, &exceeded) {
		t.Errorf("got error %v, want the SDK's for a throttled call", err)
	}
}

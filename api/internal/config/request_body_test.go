package config

import (
	"io"
	"strings"
	"testing"

	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// The SDK closes a request's body once the answer begins to arrive, while
// net/http may still be checking that nothing of the body is left. Before
// smithy-go 1.31.2 that check failed, and net/http closed the connection under
// the answer. The call then failed, or was sent a second time.
func TestClosedRequestBodyReadsAsFinished(t *testing.T) {
	request, err := smithyhttp.NewStackRequest().(*smithyhttp.Request).SetStream(strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	body := request.Build(t.Context()).Body
	if sent, err := io.Copy(io.Discard, body); sent != 2 || err != nil {
		t.Fatalf("sent %d bytes, %v, want 2", sent, err)
	}
	body.Close()
	if left, err := io.Copy(io.Discard, body); left != 0 || err != nil {
		t.Errorf("a closed body has %d bytes left, %v, want 0 and no error", left, err)
	}
}

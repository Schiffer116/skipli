package board

import (
	"os"
	"testing"
)

// testDecoder is what BOARD_DECODER names: `make test` runs these tests with
// each decoder.
var testDecoder = func() Decoder {
	decoder, err := ParseDecoder(os.Getenv("BOARD_DECODER"))
	if err != nil {
		panic(err)
	}
	return decoder
}()

func TestParseDecoder(t *testing.T) {
	for setting, want := range map[string]Decoder{"": DirectDecoder, "direct": DirectDecoder, "sdk": SDKDecoder} {
		if got, err := ParseDecoder(setting); err != nil || got != want {
			t.Errorf("%q: got %q, %v, want %q", setting, got, err, want)
		}
	}
	for _, setting := range []string{"SDK", "Direct", "sdk ", "none"} {
		if got, err := ParseDecoder(setting); err == nil {
			t.Errorf("%q: got %q, want an error", setting, got)
		}
	}
}

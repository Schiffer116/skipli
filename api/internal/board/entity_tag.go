package board

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// writeIfChanged answers with value as JSON, or with 304 and no body when the
// caller already holds exactly that. The entity tag is a hash of the finished
// response, so it changes with anything the response shows and no write has to
// announce itself. The caller's access must be checked before this.
func writeIfChanged(w http.ResponseWriter, req *http.Request, value any) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(value); err != nil {
		requestlog.Error(req.Context(), "failed to encode response", err)
		http.Error(w, "failed to encode response", http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(body.Bytes())
	// Weak, because the compressed and the plain body share it.
	tag := `W/"` + hex.EncodeToString(sum[:]) + `"`

	w.Header().Set("ETag", tag)
	// The browser may keep the body, but must ask before each use.
	w.Header().Set("Cache-Control", "private, no-cache")
	if matches(req.Header.Values("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(body.Bytes())
}

// matches says whether If-None-Match names tag, by the weak comparison RFC
// 9110 asks for: W/ is ignored. Splitting at every comma is safe although a
// tag may contain one, as the tags made here never do.
func matches(ifNoneMatch []string, tag string) bool {
	opaque := strings.TrimPrefix(tag, "W/")
	for candidate := range strings.SplitSeq(strings.Join(ifNoneMatch, ","), ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == opaque {
			return true
		}
	}
	return false
}

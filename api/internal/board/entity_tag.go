package board

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/Schiffer116/skipli/api/internal/compression"
)

// Answer is a value as JSON, ready to be sent.
type Answer struct {
	// Tag is made by EntityTag from the SHA-256 of the text, so it changes with
	// anything the answer shows and no write has to announce itself.
	Tag  string
	Text func() []byte
	// Compressed is the text as gzip. It is nil where the server has to see to that.
	Compressed func() []byte
}

// EntityTag is weak, because the compressed and the plain body share it.
func EntityTag(hash []byte) string { return `W/"` + hex.EncodeToString(hash) + `"` }

func encode(value any) (Answer, error) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(value); err != nil {
		return Answer{}, err
	}
	sum := sha256.Sum256(body.Bytes())
	return Answer{Tag: EntityTag(sum[:]), Text: body.Bytes}, nil
}

// send answers with 304 and no body when the caller already holds exactly this.
// The caller's access must be checked before.
func (a Answer) send(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("ETag", a.Tag)
	// The browser may keep the body, but must ask before each use.
	w.Header().Set("Cache-Control", "private, no-cache")
	if matches(req.Header.Values("If-None-Match"), a.Tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if a.Compressed == nil || !compression.Accepted(req.Header) {
		w.Write(a.Text())
		return
	}
	body := a.Compressed()
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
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

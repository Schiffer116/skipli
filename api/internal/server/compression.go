package server

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/gzip"
)

// minimumCompressedLength is the shortest body worth compressing. Anything
// shorter travels in one network packet either way.
const minimumCompressedLength = 1024

// compressors are reused, as each one allocates several hundred kilobytes.
var compressors = sync.Pool{New: func() any {
	compressor, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return compressor
}}

// withCompression compresses response bodies for clients that accept gzip. It
// is done here because CloudFront compresses only what it may cache, and API
// Gateway's HTTP APIs do not compress at all.
func withCompression(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		if !acceptsGzip(r.Header.Values("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		compressed := &compressedWriter{ResponseWriter: w}
		next.ServeHTTP(compressed, r)
		compressed.finish()
	})
}

func acceptsGzip(values []string) bool {
	for coding := range strings.SplitSeq(strings.Join(values, ","), ",") {
		name, weight, weighted := strings.Cut(coding, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if !weighted {
			return true
		}
		_, value, _ := strings.Cut(weight, "=")
		quality, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return err == nil && quality > 0
	}
	return false
}

// compressedWriter decides at the first write, by its length, whether to
// compress. The handlers write each body whole, so that is the body's length.
// The status waits for the decision, which changes the headers.
type compressedWriter struct {
	http.ResponseWriter
	status     int
	decided    bool
	compressor *gzip.Writer
}

func (w *compressedWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *compressedWriter) Write(body []byte) (int, error) {
	if !w.decided {
		w.decide(body)
	}
	if w.compressor != nil {
		return w.compressor.Write(body)
	}
	return w.ResponseWriter.Write(body)
}

func (w *compressedWriter) decide(body []byte) {
	w.decided = true
	header := w.Header()
	if len(body) >= minimumCompressedLength && header.Get("Content-Encoding") == "" {
		// Afterwards the type could only be guessed from compressed bytes.
		if header.Get("Content-Type") == "" {
			header.Set("Content-Type", http.DetectContentType(body))
		}
		header.Set("Content-Encoding", "gzip")
		header.Del("Content-Length")
		w.compressor = compressors.Get().(*gzip.Writer)
		w.compressor.Reset(w.ResponseWriter)
	}
	if w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	}
}

func (w *compressedWriter) finish() {
	if !w.decided && w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	}
	if w.compressor != nil {
		w.compressor.Close()
		compressors.Put(w.compressor)
	}
}

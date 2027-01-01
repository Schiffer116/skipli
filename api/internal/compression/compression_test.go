package compression

import (
	"bytes"
	"compress/gzip"
	"hash/crc32"
	"io"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestJoinedPiecesAreOneBody(t *testing.T) {
	noise := make([]byte, 100_000) // can't be made shorter
	for i := range noise {
		noise[i] = byte(rand.Uint32())
	}
	for name, texts := range map[string][]string{
		"nothing":     {},
		"empty piece": {"", "a", ""},
		"repeated":    {strings.Repeat("the same words ", 5_000), strings.Repeat("the same words ", 5_000)},
		"noise":       {string(noise), "text", string(noise)},
		"other order": {"text", string(noise), "text"},
	} {
		var pieces [][]byte
		var whole string
		for _, text := range texts {
			pieces = append(pieces, Piece([]byte(text)), ShortPiece(","))
			whole += text + ","
		}
		body := bytes.NewReader(Join(pieces, crc32.ChecksumIEEE([]byte(whole)), len(whole)))
		reader, err := gzip.NewReader(body)
		if err != nil {
			t.Fatal(name, err)
		}
		reader.Multistream(false)
		got, err := io.ReadAll(reader) // compares checksum and length
		if err != nil || string(got) != whole || body.Len() != 0 {
			t.Errorf("%s: read %d bytes, %v, %d left; want %d", name, len(got), err, body.Len(), len(whole))
		}
	}
}

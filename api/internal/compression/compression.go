// Package compression makes gzip bodies out of pieces that are compressed once
// and sent many times.
package compression

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// MinimumLength is the shortest body worth compressing. Anything shorter travels
// in one network packet either way.
const MinimumLength = 1024

// Accepted says whether the sender of a request with these headers takes gzip.
func Accepted(header http.Header) bool {
	for coding := range strings.SplitSeq(strings.Join(header.Values("Accept-Encoding"), ","), ",") {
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

// compressors are reused, as each one allocates several hundred kilobytes.
var compressors = sync.Pool{New: func() any {
	compressor, _ := flate.NewWriter(io.Discard, flate.BestSpeed)
	return compressor
}}

// Piece compresses a part of a body, given as texts that follow each other. It
// refers to no other part and ends on a whole byte, so pieces can be put together
// in any order.
func Piece(texts ...[]byte) []byte {
	var out bytes.Buffer
	compressor := compressors.Get().(*flate.Writer)
	defer compressors.Put(compressor)
	compressor.Reset(&out)
	for _, text := range texts {
		compressor.Write(text) // a bytes.Buffer never fails
	}
	compressor.Flush()
	return bytes.Clone(out.Bytes())
}

// ShortPiece is a Piece that leaves the text as it is, for a few characters.
func ShortPiece(text string) []byte {
	length := uint16(len(text))
	piece := binary.LittleEndian.AppendUint16([]byte{0}, length)
	return append(binary.LittleEndian.AppendUint16(piece, ^length), text...)
}

// Join makes one gzip body of pieces. checksum is the CRC-32 (IEEE) of their
// texts, one after the other, and length that of the texts together.
func Join(pieces [][]byte, checksum uint32, length int) []byte {
	size := 20
	for _, piece := range pieces {
		size += len(piece)
	}
	// Compressed with deflate, no name or time, by an unknown system.
	body := append(make([]byte, 0, size), 0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0xff)
	for _, piece := range pieces {
		body = append(body, piece...)
	}
	body = append(body, 3, 0) // an empty last block
	body = binary.LittleEndian.AppendUint32(body, checksum)
	return binary.LittleEndian.AppendUint32(body, uint32(length))
}

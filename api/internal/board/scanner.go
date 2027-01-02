package board

import (
	"encoding/json"
	"errors"
	"strings"
)

// scanner reads JSON in one pass, for the answers of DynamoDB only: it
// decodes a board several times faster than encoding/json, which first checks
// the whole text and then looks each field up by name. The strings it returns
// are parts of the text. After an error it reads nothing more.
type scanner struct {
	text string
	at   int
	err  error
}

var errNotJSON = errors.New("not the JSON of a DynamoDB answer")

func (s *scanner) fail() {
	s.err = errNotJSON
	s.at = len(s.text)
}

// next returns the next character that isn't a space, without taking it, or 0
// at the end.
func (s *scanner) next() byte {
	for ; s.at < len(s.text); s.at++ {
		switch c := s.text[s.at]; c {
		case ' ', '\t', '\r', '\n':
		default:
			return c
		}
	}
	return 0
}

// take takes the next character if it is c.
func (s *scanner) take(c byte) bool {
	if s.next() != c {
		return false
	}
	s.at++
	return true
}

// object calls member with each name, to read or skip its value.
func (s *scanner) object(member func(name string)) {
	s.list('{', '}', func() {
		name := s.string()
		if !s.take(':') {
			s.fail()
			return
		}
		member(name)
	})
}

// list calls element at the start of each one, to read or skip it.
func (s *scanner) list(open, close byte, element func()) {
	if !s.take(open) {
		s.fail()
		return
	}
	if s.take(close) {
		return
	}
	for {
		element()
		if s.err != nil || s.take(close) {
			return
		}
		if !s.take(',') {
			s.fail()
			return
		}
	}
}

func (s *scanner) string() string {
	if !s.take('"') {
		s.fail()
		return ""
	}
	start := s.at
	length := strings.IndexByte(s.text[start:], '"')
	if length < 0 {
		s.fail()
		return ""
	}
	s.at += length + 1
	if strings.IndexByte(s.text[start:start+length], '\\') < 0 {
		return s.text[start : start+length]
	}

	// Find the first quote that no backslash escapes.
	for s.at = start; s.at < len(s.text) && s.text[s.at] != '"'; s.at++ {
		if s.text[s.at] == '\\' {
			s.at++
		}
	}
	var value string
	if s.at >= len(s.text) || json.Unmarshal([]byte(s.text[start-1:s.at+1]), &value) != nil {
		s.fail()
		return ""
	}
	s.at++
	return value
}

// skip passes over a value of any kind.
func (s *scanner) skip() {
	switch s.next() {
	case '{':
		s.object(func(string) { s.skip() })
	case '[':
		s.list('[', ']', s.skip)
	case '"':
		s.string()
	default: // a number, true, false or null
		length := strings.IndexAny(s.text[s.at:], ",]} \t\r\n")
		if length <= 0 {
			s.fail()
			return
		}
		s.at += length
	}
}

// attribute reads an attribute value, such as {"S":"..."}, if it is of the
// type kind. Another type counts as empty.
func (s *scanner) attribute(kind string) (value string) {
	s.object(func(name string) {
		if name == kind {
			value = s.string()
		} else {
			s.skip()
		}
	})
	return value
}

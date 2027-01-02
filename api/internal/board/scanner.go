package board

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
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

	s.at = start
	value, ok := s.escaped(start + length)
	if !ok {
		s.fail()
		return ""
	}
	return value
}

// escaped reads the rest of a string with backslashes in it. quote is where the
// next quotation mark is, which may be an escaped one.
func (s *scanner) escaped(quote int) (string, bool) {
	var value strings.Builder
	value.Grow(quote - s.at)
	for {
		if quote < s.at {
			length := strings.IndexByte(s.text[s.at:], '"')
			if length < 0 {
				return "", false
			}
			quote = s.at + length
		}
		length := strings.IndexByte(s.text[s.at:quote], '\\')
		if length < 0 {
			value.WriteString(s.text[s.at:quote])
			s.at = quote + 1
			break
		}
		value.WriteString(s.text[s.at : s.at+length])
		s.at += length + 1
		r, ok := s.escape()
		if !ok {
			return "", false
		}
		value.WriteRune(r)
	}
	return value.String(), true
}

// escape reads what follows a backslash.
func (s *scanner) escape() (rune, bool) {
	if s.at == len(s.text) {
		return 0, false
	}
	c := s.text[s.at]
	s.at++
	switch c {
	case '"', '\\', '/':
		return rune(c), true
	case 'b':
		return '\b', true
	case 'f':
		return '\f', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case 'u':
		first, ok := s.codeUnit()
		if !ok || !utf16.IsSurrogate(first) {
			return first, ok
		}
		// Half a character: the other half follows, or it stands for none.
		before := s.at
		if strings.HasPrefix(s.text[s.at:], `\u`) {
			s.at += 2
			second, ok := s.codeUnit()
			if !ok {
				return 0, false
			}
			if r := utf16.DecodeRune(first, second); r != unicode.ReplacementChar {
				return r, true
			}
		}
		s.at = before
		return unicode.ReplacementChar, true
	}
	return 0, false
}

// codeUnit reads the four hexadecimal digits of \u.
func (s *scanner) codeUnit() (rune, bool) {
	if len(s.text)-s.at < 4 {
		return 0, false
	}
	unit, err := strconv.ParseUint(s.text[s.at:s.at+4], 16, 16)
	s.at += 4
	return rune(unit), err == nil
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

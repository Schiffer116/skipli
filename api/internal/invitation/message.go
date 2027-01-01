package invitation

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// maxName is how much of a name a mail shows, in characters.
const maxName = 80

func compose(inviterName, inviterEmail, boardName, link, to string) (subject, body string) {
	inviter := plain(inviterName)
	if inviter == "" {
		inviter = "Someone"
	}
	board := "a board"
	if name := plain(boardName); name != "" {
		board = `the board "` + name + `"`
	}

	subject = fmt.Sprintf("%s invited you to %s on Skipli", inviter, board)
	body = fmt.Sprintf(`%s (%s) invited you to %s on Skipli.

Open the board:
%s

Sign in with %s. You are a member already: there is nothing to accept.

If you don't know who invited you, you can ignore this email.
`, inviter, inviterEmail, board, link, to)
	return subject, body
}

// blank are characters that are letters or symbols to Unicode but show nothing.
const blank = "\u115F\u1160\u2800\u3164\uFFA0"

// joiners show nothing, but change the letters or emoji they stand between.
const joiners = "\u200C\u200D"

// scheme is what starts an address, even without the slashes of https://.
var scheme = regexp.MustCompile(`(?i)\b(https?|ftp|mailto|tel|sms):`)

// plain is a name someone wrote, made harmless in a mail: on one line, without
// invisible characters, not too long, and with nothing a mail app would turn
// into a link. It is empty when nothing of it would show.
func plain(name string) string {
	var visible strings.Builder
	shows := false
	for _, r := range name {
		switch {
		case unicode.IsSpace(r), unicode.IsControl(r), strings.ContainsRune(blank, r):
			visible.WriteRune(' ')
		case strings.ContainsRune(joiners, r):
			visible.WriteRune(r)
		// Cf has the characters that reverse text or take no room.
		case unicode.Is(unicode.Cf, r), !unicode.IsGraphic(r):
		default:
			visible.WriteRune(r)
			shows = shows || !unicode.Is(unicode.M, r)
		}
	}
	if !shows {
		return ""
	}

	var words []string
	for _, word := range strings.Fields(strings.ReplaceAll(visible.String(), "//", " ")) {
		words = append(words, unlinked(word))
	}
	out := []rune(strings.Join(strings.Fields(strings.Join(words, " ")), " "))
	if len(out) <= maxName {
		return string(out)
	}
	end := maxName
	// Accents of their own stay with their letter.
	for end > 0 && unicode.Is(unicode.M, out[end]) {
		end--
	}
	return strings.TrimSpace(string(out[:end])) + "…"
}

// unlinked is a word without what makes it an address: a scheme, and the dots
// inside it. A dot before a digit stays, as in 2.5, unless it is in an IP
// address or after www.
func unlinked(word string) string {
	word = scheme.ReplaceAllString(word, "$1 ")
	runes := []rune(word)
	var dots, numeric []int
	for i, r := range runes[:max(len(runes)-1, 0)] {
		if !strings.ContainsRune(".。．｡", r) {
			continue
		}
		dots = append(dots, i)
		if unicode.IsDigit(runes[i+1]) {
			numeric = append(numeric, i)
		}
	}
	address := len(numeric) >= 3 || strings.Contains(strings.ToLower(word), "www")
	for _, i := range dots {
		if address || !slices.Contains(numeric, i) {
			runes[i] = ' '
		}
	}
	return string(runes)
}

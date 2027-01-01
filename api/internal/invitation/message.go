package invitation

import (
	"fmt"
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

// plain is a name someone wrote, made harmless in a mail: on one line, without
// invisible characters, not too long, and with nothing a mail app would turn
// into a link.
func plain(name string) string {
	var visible []rune
	for _, r := range name {
		switch {
		case unicode.IsSpace(r), unicode.IsControl(r):
			visible = append(visible, ' ')
		// Cf has the characters that reverse text or take no room.
		case unicode.Is(unicode.Cf, r), !unicode.IsGraphic(r):
		default:
			visible = append(visible, r)
		}
	}

	var out []rune
	for i, r := range visible {
		next := ' '
		if i+1 < len(visible) {
			next = visible[i+1]
		}
		switch {
		// A dot links what is around it, unless it ends a sentence or is in a number.
		case strings.ContainsRune(".。．｡", r) && !unicode.IsSpace(next) && !unicode.IsDigit(next):
			out = append(out, ' ')
		default:
			out = append(out, r)
		}
	}

	// Nor is anything an address without the slashes of https://.
	words := strings.Fields(strings.ReplaceAll(string(out), "//", " "))
	out = []rune(strings.Join(words, " "))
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

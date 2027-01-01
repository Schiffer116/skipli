package server

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"
)

// warnings are the lines since the last time that say that something is wrong.
func (l *logLines) warnings(t *testing.T) string {
	t.Helper()
	var all strings.Builder
	for _, line := range l.take(t, "") {
		if line["level"] != "INFO" {
			fmt.Fprintln(&all, line)
		}
	}
	return all.String()
}

func newCheckFixture(t *testing.T) (*memoryFixture, *logLines) {
	logged := collectLog(t)
	f := newFixture(t, boardCopies{newCopies("map"), true})
	f.seed("b1")
	return f, logged
}

const differs = "differs from the table"

// What the server itself writes never makes a difference.
func TestCheckingFindsNoDifferenceOfItsOwn(t *testing.T) {
	f, logged := newCheckFixture(t)
	for range 150 {
		actions := writes("b1")
		a := actions[rand.IntN(len(actions))]
		if f.do(a); strings.HasPrefix(a.name, "delete the board") {
			f.seed("b1")
		}
		f.compare("b1", a.name)
		f.compare("b1", a.name)
		if text := logged.warnings(t); text != "" {
			t.Fatalf("after %s logged %s", a.name, text)
		}
	}
}

func TestCheckingFindsNoDifferenceWhileManyEdit(t *testing.T) {
	f, logged := newCheckFixture(t)
	var all sync.WaitGroup
	for writer := range 9 {
		all.Go(func() {
			for n := range 15 {
				f.do(change("u-member", "b1", fmt.Sprintf(`"type":"updateTask","cardId":"c%d","taskId":"t%d%d","name":"%d"`, writer/3, writer/3, writer%3, n)))
			}
		})
		all.Go(func() {
			for range 15 {
				f.request(context.Background(), f.kept, open("u-other", "b1"))
			}
		})
	}
	all.Wait()
	if text := logged.warnings(t); text != "" {
		t.Errorf("logged %s", text)
	}
}

// Another writer, such as Development's Lambda, harms nobody: everyone is answered
// from the table, and the difference is logged once.
func TestCheckingAnswersFromTheTableAndLogsWhatOthersWrote(t *testing.T) {
	for _, a := range writes("b1") {
		t.Run(a.name, func(t *testing.T) {
			f, logged := newCheckFixture(t)
			f.do(open("u-member", "b1")) // now held
			if status := f.request(context.Background(), f.plain, a).Code; status/100 != 2 {
				t.Fatalf("gets %d", status)
			}
			want := 1
			if a.path == "/me" { // names are not kept
				want = 0
			}
			f.compare("b1", "a write of someone else")
			f.compare("b1", "a write of someone else")
			text := logged.warnings(t)
			if got := strings.Count(text, differs); got != want {
				t.Errorf("logged %d differences, want %d: %s", got, want, text)
			}
			for _, secret := range []string{"Renamed", "Edited", "edited", "@"} {
				if strings.Contains(text, secret) {
					t.Errorf("logged a text of the board: %s", text)
				}
			}
		})
	}
}

// The memory still has them as a member, but must not decide.
func TestCheckingLetsNobodyInWhomAnotherServerRemoved(t *testing.T) {
	f, _ := newCheckFixture(t)
	f.do(open("u-member", "b1"))
	f.request(context.Background(), f.plain, action{"remove", "u-owner", "DELETE", "/boards/b1/members/u-member", ""})
	for _, a := range append(writes("b1"), open("u-member", "b1")) {
		if a.user != "u-member" {
			continue
		}
		if status := f.do(a); status != 403 {
			t.Errorf("%s gets %d, want 403", a.name, status)
		}
	}
}

func TestCheckingAcceptsEditsOfWhomAnotherServerInvited(t *testing.T) {
	f, _ := newCheckFixture(t)
	f.do(open("u-member", "b1"))
	f.request(context.Background(), f.plain, action{"invite", "u-owner", "POST", "/boards/b1/invite", `{"email":"u-outsider@example.com"}`})
	if status := f.do(change("u-outsider", "b1", `"type":"deleteCard","cardId":"c1"`)); status != 204 {
		t.Errorf("gets %d, want 204", status)
	}
}

// An edit is in the table a moment before it is in the copy.
func TestCheckingWaitsForAnEditThatIsBeingSaved(t *testing.T) {
	f, logged := newCheckFixture(t)
	f.do(open("u-member", "b1"))
	opened := make(chan struct{})
	f.answer(func(op string, body map[string]any) (int, any) {
		status, answer := f.table.Respond(op, body)
		if op == "UpdateItem" {
			go func() {
				defer close(opened)
				f.do(open("u-other", "b1"))
			}()
			select {
			case <-opened:
			case <-time.After(interruption):
			}
		}
		return status, answer
	})
	f.do(change("u-member", "b1", `"type":"updateCard","cardId":"c1","name":"Edited"`))
	<-opened
	if text := logged.warnings(t); text != "" {
		t.Errorf("logged %s", text)
	}
}

func TestADifferenceIsLoggedWithTheIdsOfItsRequest(t *testing.T) {
	const id = "3b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	f, logged := newCheckFixture(t)
	f.seed(id)
	f.do(open("u-member", id))
	f.request(context.Background(), f.plain, change("u-member", id, `"type":"updateCard","cardId":"c1","name":"Edited"`))
	logged.take(t, "")
	f.do(open("u-other", id))
	lines := logged.take(t, "the memory of a board differs from the table")
	if len(lines) != 1 || lines[0]["board_id"] != id || lines[0]["user_id"] != "u-other" || lines[0]["request_id"] == nil || lines[0]["difference"] != "card c1" {
		t.Errorf("logged %v", lines)
	}
}

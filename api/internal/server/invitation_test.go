package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Schiffer116/skipli/api/internal/invitation"
)

// invite answers whether the person was mailed.
func (s *boardServer) invite(email string) bool {
	s.t.Helper()
	return s.inviteAs("u-member", email)
}

func (s *boardServer) inviteAs(inviter, email string) bool {
	s.t.Helper()
	rec := s.send(inviter, "POST", boardPath+"/invite", `{"email":"`+email+`"}`, nil)
	var answer map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusOK || len(answer) != 1 {
		s.t.Fatalf("inviting %s answered %d %s", email, rec.Code, rec.Body)
	}
	return answer["emailSent"]
}

func (s *boardServer) addMember(id string) {
	s.table.Put(item(map[string]any{"PK": "b1", "SK": "MEMBER#" + id, "Member": id, "Email": id + "@example.com", "Order": 1}))
}

func (s *boardServer) isMember(email string) bool {
	name, _, _ := strings.Cut(email, "@")
	return s.send("u-"+name, "GET", boardPath, "", nil).Code == http.StatusOK
}

func (s *boardServer) mails() []map[string]any {
	var mails []map[string]any
	for _, call := range s.fake.Calls("SendEmail") {
		mails = append(mails, call.Body)
	}
	return mails
}

func TestInvitingMailsTheNewMember(t *testing.T) {
	s := newBoardServer(t)
	s.table.Put(item(map[string]any{"PK": "USER#u-member", "SK": "PROFILE", "Name": "Đặng Thị Ánh"}))
	s.table.Put(item(map[string]any{"PK": "b1", "SK": "META", "ID": "b1", "Owner": "u-member", "Name": "Kế hoạch tuần\r\nBcc: x@evil.com", "Description": ""}))
	if !s.invite("friend@example.com") {
		t.Fatal("no mail was sent")
	}

	mails := s.mails()
	if len(mails) != 1 {
		t.Fatalf("sent %d mails, want 1", len(mails))
	}
	message := mails[0]["Content"].(map[string]any)["Simple"].(map[string]any)
	subject := message["Subject"].(map[string]any)["Data"]
	body := message["Body"].(map[string]any)["Text"].(map[string]any)["Data"]
	if want := `Đặng Thị Ánh invited you to the board "Kế hoạch tuần Bcc: x@evil com" on Skipli`; subject != want {
		t.Errorf("subject %q, want %q", subject, want)
	}
	want := `Đặng Thị Ánh (u-member@example.com) invited you to the board "Kế hoạch tuần Bcc: x@evil com" on Skipli.

Open the board:
https://skipli.test/boards/b1

Sign in with friend@example.com. You are a member already: there is nothing to accept.

If you don't know who invited you, you can ignore this email.
`
	if body != want {
		t.Errorf("body\n%s\nwant\n%s", body, want)
	}
	if to := fmt.Sprintf("%v %v", mails[0]["Destination"], mails[0]["FromEmailAddress"]); to != "map[ToAddresses:[friend@example.com]] Skipli <no-reply@skipli.test>" {
		t.Errorf("addressed %s", to)
	}
}

// Nobody has been mailed yet, so no limit holds these mails back.
func TestInvitingAMemberSendsNoMail(t *testing.T) {
	s := newBoardServer(t)
	s.addMember("u-friend")
	for _, member := range []string{"friend@example.com", "member@example.com"} {
		if s.invite(member) || len(s.mails()) != 0 {
			t.Errorf("inviting %s, a member already, sent %d mails", member, len(s.mails()))
		}
	}
}

func TestInvitingARemovedPersonAgainMailsThemOnceTheHourIsOver(t *testing.T) {
	s := newBoardServer(t)
	remove := func() {
		t.Helper()
		if rec := s.send("u-member", "DELETE", boardPath+"/members/u-friend", "", nil); rec.Code != http.StatusNoContent || s.isMember("friend@example.com") {
			t.Fatalf("removal answered %d, and still a member: %t", rec.Code, s.isMember("friend@example.com"))
		}
	}
	if !s.invite("friend@example.com") {
		t.Fatal("no mail was sent")
	}
	remove()
	if s.invite("friend@example.com") || !s.isMember("friend@example.com") {
		t.Error("within the hour, want a member without a mail")
	}
	remove()
	for _, held := range s.table.Items() {
		if fmt.Sprint(held["SK"]) == "map[S:INVITATION_COOLDOWN]" {
			held["ExpiresAt"] = map[string]any{"N": "1"}
			s.table.Put(held)
		}
	}
	if !s.invite("friend@example.com") || len(s.mails()) != 2 {
		t.Errorf("after the hour, sent %d mails in all, want 2", len(s.mails()))
	}
}

func TestInvitationMailsAreLimited(t *testing.T) {
	s := newBoardServer(t)
	if !s.invite("friend@example.com") || s.invite("friend@example.com") {
		t.Error("want a mail for the new member, and none once they are one")
	}

	// The same inbox by another address, and so another member, within the hour.
	if s.invite("friend+2@example.com") || !s.isMember("friend+2@example.com") {
		t.Error("want a second address of one inbox to be a member without a mail")
	}

	// The refused ones don't count towards the day.
	for i := range invitation.DailyLimit - 1 {
		if !s.invite(fmt.Sprintf("person%d@example.com", i)) {
			t.Fatalf("mail %d of the day was not sent", i+2)
		}
	}
	if s.invite("late@example.com") || !s.isMember("late@example.com") {
		t.Error("want a member without a mail past the daily limit")
	}
	if got := len(s.mails()); got != invitation.DailyLimit {
		t.Errorf("sent %d mails, want %d", got, invitation.DailyLimit)
	}

	// Neither does it use up the address's hour, for whoever invites next.
	for _, held := range s.table.Items() {
		if fmt.Sprint(held["PK"], held["SK"]) == "map[S:EMAIL#late@example.com] map[S:INVITATION_COOLDOWN]" {
			t.Error("a mail that was not tried holds the address")
		}
	}
	// Signing in is not held up by an invitation.
	if rec := s.send("u-member", "POST", "/api/auth/send", `{"email":"friend@example.com"}`, nil); rec.Code == http.StatusTooManyRequests {
		t.Error("an invitation mail held up the sign-in mail")
	}
}

func TestInvitationStandsWithoutItsMail(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	t.Run("refused", func(t *testing.T) {
		s := newBoardServer(t)
		s.sendEmail = func() (int, any) {
			return 400, map[string]any{"__type": "MessageRejected", "message": "Email address is not verified: friend@example.com"}
		}
		if s.invite("friend@example.com") || !s.isMember("friend@example.com") {
			t.Error("want a member without a mail")
		}
		if got := logged.String(); !strings.Contains(got, "MessageRejected") || strings.Contains(got, "@") {
			t.Errorf("logged %q, want the error's code and no address", got)
		}
	})

	t.Run("slow", func(t *testing.T) {
		s := newBoardServer(t)
		release := make(chan struct{})
		defer close(release)
		s.sendEmail = func() (int, any) { <-release; return 200, map[string]any{} }
		// What is left of a Lambda's time after a slow start.
		ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "POST", boardPath+"/invite", strings.NewReader(`{"email":"friend@example.com"}`))
		req.AddCookie(&http.Cookie{Name: "id_token", Value: signToken(t, s.key, "u-member")})
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		if ctx.Err() != nil || rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"emailSent":false}` {
			t.Errorf("answered %d %s, in time: %t", rec.Code, rec.Body, ctx.Err() == nil)
		}
		if !s.isMember("friend@example.com") {
			t.Error("want a member without a mail")
		}
	})
}

// What an invitation costs the table, which allows 5 units of each a second.
func TestInvitationUnits(t *testing.T) {
	s := newBoardServer(t)
	read, write := s.table.Units()
	s.invite("friend@example.com")
	readAfter, writeAfter := s.table.Units()
	if read, write = readAfter-read, writeAfter-write; read != 1.5 || write != 9 {
		t.Errorf("used %v read and %v write units, want 1.5 and 9", read, write)
	}
}

func TestCreatingABoardLogsNothingOfIt(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s := newBoardServer(t)
	if rec := s.send("u-member", "POST", "/api/boards", `{"name":"Secret"}`, nil); rec.Code != http.StatusCreated {
		t.Fatalf("answered %d", rec.Code)
	}
	if got := logged.String(); !strings.Contains(got, "request") || strings.Contains(got, "Secret") || strings.Contains(got, "@") {
		t.Errorf("logged %q, want the request and nothing of the board or its owner", got)
	}
}

// Every +alias is an account of its own, but one person's inbox.
func TestInvitationMailsAreLimitedByInbox(t *testing.T) {
	s := newBoardServer(t)
	for i := range 3 {
		s.addMember(fmt.Sprintf("u-me+%d", i))
	}
	var all sync.WaitGroup
	for i := range 3 * invitation.DailyLimit {
		all.Go(func() {
			s.inviteAs(fmt.Sprintf("u-me+%d", i%3), fmt.Sprintf("person%d@example.com", i))
		})
	}
	all.Wait()
	if got := len(s.mails()); got != invitation.DailyLimit {
		t.Errorf("one inbox sent %d mails, want %d", got, invitation.DailyLimit)
	}
}

func TestInvitationMailsOfTheWholeAppAreLimited(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s := newBoardServer(t)
	today := time.Now().UTC().Format(time.DateOnly)
	s.table.Put(item(map[string]any{"PK": "INVITATION_MAILS", "SK": today, "Mails": invitation.AppDailyLimit - 3}))

	// People with an inbox each, at the same time.
	const people = 12
	var all sync.WaitGroup
	for i := range people {
		s.addMember(fmt.Sprintf("u-inviter%d", i))
		all.Go(func() {
			s.inviteAs(fmt.Sprintf("u-inviter%d", i), fmt.Sprintf("person%d@example.com", i))
		})
	}
	all.Wait()

	if got := len(s.mails()); got != 3 {
		t.Errorf("sent %d mails, want the 3 left", got)
	}
	for i := range people {
		if !s.isMember(fmt.Sprintf("person%d@example.com", i)) {
			t.Errorf("person %d is not a member", i)
		}
	}
	if got := logged.String(); strings.Count(got, "the app reached the daily limit") != people-3 || strings.Contains(got, "@") {
		t.Errorf("logged %q, want each refusal once and no address", got)
	}
	// What wasn't tried counts for nobody.
	counted, held := 0, 0
	for _, stored := range s.table.Items() {
		switch sk := fmt.Sprint(stored["SK"]); {
		case strings.Contains(sk, "INVITATION_MAILS#") && fmt.Sprint(stored["Mails"]) == "map[N:1]":
			counted++
		case strings.Contains(sk, "INVITATION_COOLDOWN"):
			held++
		}
	}
	if counted != 3 || held != 3 {
		t.Errorf("counted %d inviters and hold %d addresses, want 3 of each", counted, held)
	}
}

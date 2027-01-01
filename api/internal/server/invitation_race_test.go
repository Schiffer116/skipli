package server

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// before runs during ahead of the call to AWS of the given number. What it gives
// back waits for during to end, and says whether there was such a call.
func (f *removalFixture) before(call int, during func()) (ended func() bool) {
	calls, done := 0, chan struct{}(nil)
	f.onCall = func() {
		if calls++; calls == call {
			f.onCall = nil
			done = make(chan struct{})
			go func() {
				defer close(done)
				during()
			}()
			// With boards in memory it may have to wait for the request that it
			// interrupts.
			select {
			case <-done:
			case <-time.After(interruption):
			}
		}
	}
	return func() bool {
		if done == nil {
			return false
		}
		<-done
		return true
	}
}

// interruption is how long a request is held up for another that may be waiting
// for it.
const interruption = 100 * time.Millisecond

func (f *removalFixture) invite(inviter, invitee string) int {
	return f.request(inviter, "POST", "/api/boards/b1/invite", `{"email":"`+invitee+`@example.com"}`).Code
}

func (f *removalFixture) isMember(id string) bool {
	return slices.Contains(f.keys(), "MEMBER#"+id)
}

// u-second is another address of u-member's.
func TestARemovedMembersInvitationUnderWayGivesNoAccess(t *testing.T) {
	for _, invitee := range []string{"u-member", "u-second"} {
		t.Run("removed while inviting "+invitee, func(t *testing.T) {
			for call := 1; ; call++ {
				f := newRemovalFixture(t)
				ran := f.before(call, func() {
					if got := f.remove("u-owner", "u-member"); got != 204 {
						t.Errorf("removal gets %d", got)
					}
				})
				got := f.invite("u-member", invitee)
				if !ran() {
					if call < 3 {
						t.Errorf("inviting made only %d calls", call-1)
					}
					return
				}
				// In memory, a removal waits for an invitation that is being saved,
				// which then was made while u-member still was one.
				if testCopies().store != nil && invitee == "u-second" && got == 200 && f.isMember("u-second") && !f.isMember("u-member") {
					continue
				}
				if f.isMember("u-member") || f.isMember("u-second") {
					t.Errorf("removed before call %d, inviting gets %d and leaves %v", call, got, f.keys())
				}
				if invitee == "u-second" && got != 403 {
					t.Errorf("removed before call %d, inviting gets %d, want 403", call, got)
				}
			}
		})
		t.Run("inviting "+invitee+" while being removed", func(t *testing.T) {
			for call := 1; ; call++ {
				f := newRemovalFixture(t)
				invited := 0
				ran := f.before(call, func() { invited = f.invite("u-member", invitee) })
				if got := f.remove("u-owner", "u-member"); got != 204 {
					t.Errorf("removal gets %d", got)
				}
				if !ran() {
					return
				}
				if f.isMember("u-member") {
					t.Errorf("inviting before call %d gets %d and leaves %v", call, invited, f.keys())
				}
				// Invited while u-member still was one, as any other member is.
				if invitee == "u-second" && f.isMember("u-second") != (invited == 200) {
					t.Errorf("inviting before call %d gets %d and leaves %v", call, invited, f.keys())
				}
			}
		})
	}
}

func TestInvitingToABoardDeletedMeanwhileLeavesNothing(t *testing.T) {
	f := newRemovalFixture(t)
	f.respond = func(op string, body map[string]any) (int, any) {
		if op == "TransactWriteItems" || op == "PutItem" {
			f.table.Respond("DeleteItem", map[string]any{"Key": item(map[string]any{"PK": "b1", "SK": "META"})})
		}
		return f.table.Respond(op, body)
	}
	if got := f.invite("u-member", "u-new"); got != 404 || f.isMember("u-new") {
		t.Errorf("got %d and %v, want 404 and no membership", got, f.keys())
	}
}

func TestInvitingAMemberChangesNothing(t *testing.T) {
	for _, invitee := range []string{"u-other", "u-member", "u-owner"} {
		f := newRemovalFixture(t)
		before := f.table.Items()
		if got := f.invite("u-member", invitee); got != 200 {
			t.Errorf("inviting %s gets %d, want 200", invitee, got)
		}
		if after := f.table.Items(); !sameItems(before, after) {
			t.Errorf("inviting %s changed %v to %v", invitee, before, after)
		}
	}
}

func TestInvitingIsTriedAgainWhenItMeetsAnotherWrite(t *testing.T) {
	f := newRemovalFixture(t)
	conflicts := 2
	f.respond = func(op string, body map[string]any) (int, any) {
		if op == "TransactWriteItems" && conflicts > 0 {
			conflicts--
			return 400, map[string]any{"__type": "TransactionCanceledException", "CancellationReasons": []any{
				map[string]any{"Code": "TransactionConflict"}, map[string]any{"Code": "None"}, map[string]any{"Code": "None"},
			}}
		}
		return f.table.Respond(op, body)
	}
	if got := f.invite("u-member", "u-new"); got != 200 || !f.isMember("u-new") || conflicts != 0 {
		t.Errorf("got %d and %v after %d conflicts", got, f.keys(), 2-conflicts)
	}
}

// What an invitation costs the table, which allows 5 units of each a second.
func TestUnitsOfInvitingAndRemoving(t *testing.T) {
	f := newRemovalFixture(t)
	for _, c := range []struct {
		name        string
		do          func() int
		read, write float64
	}{
		{"inviting someone new", func() int { return f.invite("u-member", "u-new") }, 0.5, 6},
		{"inviting a member", func() int { return f.invite("u-member", "u-other") }, 0.5, 6},
		{"inviting oneself", func() int { return f.invite("u-member", "u-member") }, 0.5, 0},
		{"removing", func() int { return f.remove("u-owner", "u-member") }, 1.5, 4},
		{"removing again", func() int { return f.remove("u-owner", "u-member") }, 1.5, 0},
	} {
		read, write := f.table.Units()
		if got := c.do(); got/100 != 2 {
			t.Errorf("%s gets %d", c.name, got)
		}
		readAfter, writeAfter := f.table.Units()
		if read, write = readAfter-read, writeAfter-write; read != c.read || write != c.write {
			t.Errorf("%s used %v read and %v write units, want %v and %v", c.name, read, write, c.read, c.write)
		}
	}
}

func sameItems(a, b []map[string]any) bool {
	return slices.EqualFunc(a, b, func(a, b map[string]any) bool { return reflect.DeepEqual(a, b) })
}

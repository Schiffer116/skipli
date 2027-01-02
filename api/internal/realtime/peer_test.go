package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Schiffer116/skipli/api/internal/broadcast"
)

// peers opens count WebSockets through accept, without the relay around it.
func peers(t *testing.T, count int) (ours []*peer, theirs []*websocket.Conn) {
	t.Helper()
	accepted := make(chan *peer)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p, err := accept(w, req)
		if err != nil {
			t.Error(err)
			return
		}
		defer p.socket.CloseNow()
		accepted <- p
		for {
			if _, _, err := p.socket.Read(context.Background()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	for range count {
		conn, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetReadLimit(-1)
		t.Cleanup(func() { conn.CloseNow() })
		p := <-accepted
		// So that the system takes little at once, and longer messages have to wait.
		if err := p.Conn.(*net.TCPConn).SetWriteBuffer(4 << 10); err != nil {
			t.Fatal(err)
		}
		ours, theirs = append(ours, p), append(theirs, conn)
	}
	return ours, theirs
}

func TestFramesOfEveryLengthArriveWhole(t *testing.T) {
	ours, theirs := peers(t, 1)
	// Around the lengths at which the header changes, and far more than the
	// system takes at once.
	for _, length := range []int{0, 1, 125, 126, 127, 65535, 65536, 900_000} {
		want := strings.Repeat("x", length)
		if err := ours[0].send(textFrame([]byte(want))); err != nil {
			t.Fatal(err)
		}
		kind, got, err := theirs[0].Read(t.Context())
		if err != nil || kind != websocket.MessageText || string(got) != want {
			t.Errorf("%d bytes arrived as %d, %v, %v", length, len(got), kind, err)
		}
	}
}

// The websocket package answers pings by itself, while messages that the system
// did not take at once are still being written.
func TestControlFramesComeBetweenMessagesNeverWithin(t *testing.T) {
	ours, theirs := peers(t, 1)
	const count, length = 30, 30_000
	for n := range count {
		if err := ours[0].send(textFrame([]byte(strings.Repeat(string(rune('a'+n)), length)))); err != nil {
			t.Fatal(err)
		}
	}
	ours[0].mu.Lock()
	waiting := ours[0].length
	ours[0].mu.Unlock()
	if waiting == 0 {
		t.Fatal("nothing waits, so this tests nothing")
	}
	var pings sync.WaitGroup
	for range 3 {
		pings.Go(func() {
			if err := theirs[0].Ping(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	// The pings are under way before anything is read.
	time.Sleep(50 * time.Millisecond)
	for n := range count {
		_, got, err := theirs[0].Read(t.Context())
		if err != nil || string(got) != strings.Repeat(string(rune('a'+n)), length) {
			t.Fatalf("message %d arrived with %d bytes, %v", n, len(got), err)
		}
	}
	go theirs[0].Read(t.Context()) // takes the answers to the pings
	pings.Wait()
}

func TestAPeerThatReadsNothingIsClosedAndHoldsNobodyUp(t *testing.T) {
	ours, theirs := peers(t, 2)
	slow, reading := ours[0], ours[1]
	r := &room{peers: map[*peer]broadcast.Person{slow: {}, reading: {}}}
	frame := textFrame([]byte(strings.Repeat("x", 100_000)))
	begun := time.Now()
	for n := 0; !slow.unread(); n++ {
		if n == 1000 {
			t.Fatal("100 MB wait for a peer that reads nothing")
		}
		var reached deliveries
		r.mu.Lock()
		r.send(frame, &reached)
		r.mu.Unlock()
		if _, got, err := theirs[1].Read(t.Context()); err != nil || len(got) != 100_000 {
			t.Fatalf("the other got %d bytes, %v", len(got), err)
		}
	}
	if took := time.Since(begun); took >= broadcastTimeout {
		t.Errorf("took %s, as long as waiting for the slow one", took)
	}
	if err := slow.send(frame); err == nil {
		t.Error("still takes messages once closed")
	}
}

// Two who get the same messages get them in the same order, whoever sends.
func TestEveryoneGetsABoardsMessagesInTheSameOrder(t *testing.T) {
	f := setup(t)
	f.handler.gateway = nil
	srv := httptest.NewServer(f.handler.ServeLocal(GatewayLimits))
	t.Cleanup(srv.Close)
	first, second := f.dial(t, srv.URL), f.dial(t, srv.URL)

	const senders, each = 8, 25
	var sending sync.WaitGroup
	for sender := range senders {
		sending.Go(func() {
			for n := range each {
				f.handler.Broadcast(context.Background(), "b1", broadcast.Message{Type: broadcast.Change, ID: fmt.Sprint(sender, "-", n)})
			}
		})
	}
	ids := func(conn *websocket.Conn) (ids []string) {
		for range senders * each {
			message, err := read(t, conn)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, message["id"].(string))
		}
		return ids
	}
	one, other := ids(first), ids(second)
	sending.Wait()
	if fmt.Sprint(one) != fmt.Sprint(other) {
		t.Errorf("one got\n%v\nthe other\n%v", one, other)
	}
}

// As people come and go at once, the last list that someone gets is right.
func TestTheLastPresenceIsTheLatest(t *testing.T) {
	f := setup(t)
	f.handler.gateway = nil
	srv := httptest.NewServer(f.handler.ServeLocal(GatewayLimits))
	t.Cleanup(srv.Close)
	watching := f.dial(t, srv.URL)

	ours, _ := peers(t, 20)
	var moving sync.WaitGroup
	for n, p := range ours {
		moving.Go(func() {
			f.handler.join("b1", p, broadcast.Person{ID: fmt.Sprint("u", n), Name: "x"})
			f.handler.enter("b1", p)
			f.handler.sendPresence(t.Context(), "b1", "")
			if n%2 == 0 {
				f.handler.leave(t.Context(), "b1", p)
			}
		})
	}
	moving.Wait()
	// A crowd hears of it only after a while.
	time.Sleep(5 * collectionTime)
	f.handler.Broadcast(context.Background(), "b1", changed)
	var last map[string]any
	for {
		message, err := readAny(t, watching)
		if err != nil {
			t.Fatal(err)
		}
		if message["type"] == "change" {
			break
		}
		last = message
	}
	got, _ := json.Marshal(last["people"])
	want, _ := json.Marshal(f.handler.Present(t.Context(), "b1"))
	if !sameJSON(string(got), string(want)) || len(last["people"].([]any)) != 11 {
		t.Errorf("last heard of\n%s\nwant\n%s", got, want)
	}
}

// inRoom puts peers on board b1 as different people, past the relay.
func (f *fixture) inRoom(t *testing.T, count int) (ours []*peer, theirs []*websocket.Conn) {
	t.Helper()
	f.handler.gateway = nil
	ours, theirs = peers(t, count)
	for n, p := range ours {
		f.handler.join("b1", p, broadcast.Person{ID: fmt.Sprint("u", n), Name: fmt.Sprintf("%02d", n)})
		f.handler.enter("b1", p)
	}
	return ours, theirs
}

// next is the id of the next message, or its type if it has none.
func next(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	message, err := readAny(t, conn)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := message["id"].(string); ok {
		return id
	}
	return message["type"].(string)
}

func change(id string) broadcast.Message { return broadcast.Message{Type: broadcast.Change, ID: id} }

func TestACrowdGetsItsMessagesInOrderAndOneListOfThosePresent(t *testing.T) {
	f := setup(t)
	_, theirs := f.inRoom(t, crowd)
	for _, id := range []string{"1", "2", "3"} {
		f.handler.Broadcast(t.Context(), "b1", change(id))
		f.handler.sendPresence(t.Context(), "b1", "")
	}
	for _, conn := range theirs {
		for _, want := range []string{"1", "2", "3", "presence"} {
			if got := next(t, conn); got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		}
	}
	// What follows is collected anew, without another list.
	for _, want := range []string{"4", "5"} {
		f.handler.Broadcast(t.Context(), "b1", change(want))
		if got := next(t, theirs[0]); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
}

// Together these are more than maximumWaiting, but the system takes the rest at once.
func TestABurstOfLongMessagesIsNotCollectedWhole(t *testing.T) {
	f := setup(t)
	f.handler.gateway = nil
	_, theirs := f.inRoom(t, crowd)
	const count, length = 18, 60_000
	var reading sync.WaitGroup
	for _, conn := range theirs {
		conn.SetReadLimit(-1)
		reading.Go(func() {
			for n := range count {
				if got, err := readAny(t, conn); err != nil || got["id"] != strconv.Itoa(n) {
					t.Errorf("got %v %v, want message %d", got["id"], err, n)
					return
				}
			}
		})
	}
	most := 0
	for n := range count {
		message := change(strconv.Itoa(n))
		message.Change = strings.Repeat("x", length)
		f.handler.Broadcast(t.Context(), "b1", message)
		r := f.handler.room("b1")
		if r == nil {
			t.Fatal("everyone was disconnected")
		}
		r.mu.Lock()
		most = max(most, len(r.collected))
		r.mu.Unlock()
		time.Sleep(time.Millisecond / 2)
	}
	reading.Wait()
	if most >= collectionLimit {
		t.Errorf("%d bytes were collected, want less than %d", most, collectionLimit)
	}
}

func TestFewGetEachMessageAtOnce(t *testing.T) {
	f := setup(t)
	f.inRoom(t, crowd-1)
	f.handler.Broadcast(t.Context(), "b1", change("1"))
	if r := f.handler.room("b1"); r.flush != nil {
		t.Error("the message waits for others")
	}
}

// While messages wait, one person is removed, of which the others are told, and another
// comes.
func TestWhatIsCollectedGoesToThoseWhoAreStillThereOnly(t *testing.T) {
	f := setup(t)
	_, theirs := f.inRoom(t, crowd)
	f.handler.Broadcast(t.Context(), "b1", change("1"))
	if err := f.handler.Disconnect(t.Context(), "b1", "u0"); err != nil {
		t.Fatal(err)
	}
	f.handler.Broadcast(t.Context(), "b1", change("2"))
	arrived, hears := peers(t, 1)
	f.handler.join("b1", arrived[0], broadcast.Person{ID: "late"})
	f.handler.enter("b1", arrived[0])
	f.handler.Broadcast(t.Context(), "b1", change("3"))

	if got := next(t, theirs[0]); got != broadcast.MemberRemoved {
		t.Errorf("the one removed got %s", got)
	}
	if _, _, err := theirs[0].Read(t.Context()); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Errorf("the one removed got %v, want the connection closed", err)
	}
	for _, want := range []string{"1", "2", broadcast.PresenceChanged, "3"} {
		if got := next(t, theirs[1]); got != want {
			t.Errorf("one who stayed got %s, want %s", got, want)
		}
	}
	if got := next(t, hears[0]); got != "3" {
		t.Errorf("the newcomer got %s, want only 3", got)
	}
}

// The app may take seconds to answer a close frame, and nothing may follow one.
func TestAConnectionLeavesItsBoardBeforeItIsClosed(t *testing.T) {
	f := setup(t)
	f.handler.gateway = nil
	srv := httptest.NewServer(f.handler.ServeLocal(Limits{Idle: time.Hour, Lifetime: 50 * time.Millisecond, Frame: 64}))
	t.Cleanup(srv.Close)
	f.dial(t, srv.URL) // and reads nothing more
	for deadline := time.Now().Add(2 * time.Second); f.handler.room("b1") != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still on the board while it is being closed")
		}
	}
}

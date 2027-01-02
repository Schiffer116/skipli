package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/Schiffer116/skipli/api/internal/workload"
)

// browsers are the people using one server: what their browsers hold, and
// their open WebSockets.
type browsers struct {
	address string
	tokens  []string // by user
	// tags has the entity tag of each board as last answered, by path. An edit
	// makes it outdated, as in a browser.
	tags *sync.Map

	mu     sync.Mutex
	tabs   map[int]*tab      // of each user
	others []*websocket.Conn // of the setting sockets

	bytes       atomic.Int64 // of answers, as sent, without headers
	messages    atomic.Int64 // received over WebSockets
	opens       atomic.Int64 // of boards
	notModified atomic.Int64 // answers to them
}

func newBrowsers(address string, tokens []string, tags map[string]string) *browsers {
	b := &browsers{address: address, tokens: tokens, tags: &sync.Map{}, tabs: map[int]*tab{}}
	for path, tag := range tags {
		b.tags.Store(path, tag)
	}
	return b
}

// entityTags asks a server for the tag of every board that a browser holds in
// the first count requests. A build that sends none gets no If-None-Match.
func entityTags(o options, b *browsers, w *workload.Workload, count int) (map[string]string, error) {
	var held []workload.Request
	seen := map[string]bool{}
	for n := range count {
		if r := w.Nth(n); r.Unchanged && !seen[r.Path] {
			seen[r.Path] = true
			r.Unchanged, r.Live = false, false
			held = append(held, r)
		}
	}
	if _, err := b.send(o, len(held), func(n int) workload.Request { return held[n] }); err != nil {
		return nil, err
	}
	tags := map[string]string{}
	b.tags.Range(func(path, tag any) bool {
		tags[path.(string)] = tag.(string)
		return true
	})
	return tags, nil
}

// tab is the one in which a user has a board open.
type tab struct {
	mu    sync.Mutex // held while another board is opened
	conn  *websocket.Conn
	board string
	// shares says that the server lets the WebSocket have other boards, as it
	// names the board in its messages.
	shares atomic.Bool
	joined chan string // the answers to joining a board
}

// answerLimit is for joining a board on an open WebSocket.
const answerLimit = 10 * time.Second

// hear looks for the messages that the app acts on beyond showing them.
func (t *tab) hear(data []byte) {
	var message struct{ Type, BoardID string }
	if json.Unmarshal(data, &message) != nil || message.BoardID == "" {
		return
	}
	t.shares.Store(true)
	if message.Type == "joined" || message.Type == "refused" {
		t.joined <- message.Type
	}
}

// join opens a board on the WebSocket that is already open.
func (t *tab) join(board string) error {
	ask := func(action, board string) error {
		return t.conn.Write(context.Background(), websocket.MessageText, fmt.Appendf(nil, `{"action":%q,"boardId":%q,"id":"1"}`, action, board))
	}
	leave := func() error { return ask("leave", t.board) }
	if t.board == board {
		if err := leave(); err != nil {
			return err
		}
		leave = func() error { return nil }
	}
	if err := ask("join", board); err != nil {
		return err
	}
	select {
	case answer := <-t.joined:
		if answer != "joined" {
			return fmt.Errorf("the server refused to let a WebSocket join board %s", board)
		}
	case <-time.After(answerLimit):
		return fmt.Errorf("no answer to joining board %s", board)
	}
	if err := leave(); err != nil {
		return err
	}
	t.board = board
	return nil
}

// connect opens a WebSocket, whose messages hear gets, if there is one.
func (b *browsers) connect(path string, user int, hear func([]byte)) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(context.Background(), "ws://"+b.address+path,
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"id_token=" + b.tokens[user]}}})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(-1)
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			b.messages.Add(1)
			if hear != nil {
				hear(data)
			}
		}
	}()
	return conn, nil
}

// watch does what the app does after opening a board. On a server that lets a
// WebSocket have several boards it joins this one and leaves the one before. On
// others it connects to this one, closes the WebSocket before and asks who is
// present.
func (b *browsers) watch(c *client, r workload.Request) error {
	socket, presence := workload.Watching(r)
	_, board, _ := strings.Cut(socket, "boardId=")
	b.mu.Lock()
	t := b.tabs[r.User]
	if t == nil {
		t = &tab{joined: make(chan string, 1)}
		b.tabs[r.User] = t
	}
	b.mu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn != nil && t.shares.Load() {
		return t.join(board)
	}

	conn, err := b.connect(socket, r.User, t.hear)
	if err != nil {
		return err
	}
	before := t.conn
	t.conn, t.board = conn, board
	if before != nil {
		before.CloseNow()
	}
	_, err = c.send(presence, "gzip")
	return err
}

// connectOthers opens the WebSockets of the setting sockets.
func (b *browsers) connectOthers(o options, w *workload.Workload) error {
	b.others = make([]*websocket.Conn, w.Sockets)
	var opened atomic.Int64
	failures := make([]error, o.connections)
	var clients sync.WaitGroup
	for i := range o.connections {
		clients.Go(func() {
			for n := int(opened.Add(1)) - 1; n < w.Sockets; n = int(opened.Add(1)) - 1 {
				path, user := w.Socket(n)
				conn, err := b.connect(path, user, nil)
				if err != nil {
					failures[i] = err
					return
				}
				b.others[n] = conn
			}
		})
	}
	clients.Wait()
	return errors.Join(failures...)
}

func (b *browsers) close() {
	for _, conn := range b.others {
		if conn != nil {
			conn.CloseNow()
		}
	}
	for _, t := range b.tabs {
		if t.conn != nil {
			t.conn.CloseNow()
		}
	}
}

package main

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"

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

	mu       sync.Mutex
	watching map[int]*websocket.Conn // the board each user has open
	others   []*websocket.Conn       // of the setting sockets

	bytes       atomic.Int64 // of answers, as sent, without headers
	messages    atomic.Int64 // received over WebSockets
	opens       atomic.Int64 // of boards
	notModified atomic.Int64 // answers to them
}

func newBrowsers(address string, tokens []string, tags map[string]string) *browsers {
	b := &browsers{address: address, tokens: tokens, tags: &sync.Map{}, watching: map[int]*websocket.Conn{}}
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

func (b *browsers) connect(path string, user int) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(context.Background(), "ws://"+b.address+path,
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"id_token=" + b.tokens[user]}}})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(-1)
	go func() {
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				return
			}
			b.messages.Add(1)
		}
	}()
	return conn, nil
}

// watch does what the app does after opening a board: it leaves the board
// before, connects to this one and asks who is present.
func (b *browsers) watch(c *client, r workload.Request) error {
	socket, presence := workload.Watching(r)
	conn, err := b.connect(socket, r.User)
	if err != nil {
		return err
	}
	b.mu.Lock()
	before := b.watching[r.User]
	b.watching[r.User] = conn
	b.mu.Unlock()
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
				conn, err := b.connect(path, user)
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
	for _, conn := range b.watching {
		conn.CloseNow()
	}
}

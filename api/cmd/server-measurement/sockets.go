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

// sockets are the open WebSockets of users who look at a board while others
// change it.
type sockets struct {
	connections []*websocket.Conn
	received    atomic.Int64 // messages
}

func openSockets(o options, address string, tokens []string, w *workload.Workload) (*sockets, error) {
	s := &sockets{connections: make([]*websocket.Conn, w.Sockets)}
	var opened atomic.Int64
	failures := make([]error, o.connections)
	var clients sync.WaitGroup
	for i := range o.connections {
		clients.Go(func() {
			for n := int(opened.Add(1)) - 1; n < w.Sockets; n = int(opened.Add(1)) - 1 {
				path, user := w.Socket(n)
				conn, _, err := websocket.Dial(context.Background(), "ws://"+address+path,
					&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"id_token=" + tokens[user]}}})
				if err != nil {
					failures[i] = err
					return
				}
				s.connections[n] = conn
				go func() {
					for {
						if _, _, err := conn.Read(context.Background()); err != nil {
							return
						}
						s.received.Add(1)
					}
				}()
			}
		})
	}
	clients.Wait()
	if err := errors.Join(failures...); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *sockets) close() {
	for _, conn := range s.connections {
		if conn != nil {
			conn.CloseNow()
		}
	}
}

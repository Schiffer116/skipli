package realtime

import (
	"bufio"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// peer is one WebSocket of a server's own. Messages to it are written past the
// websocket package, which would encode each of them again for every peer and
// wait for a slow one. What the package writes itself goes through the same peer,
// so the two never mix within a frame.
type peer struct {
	net.Conn
	socket  *websocket.Conn
	nowWait syscall.RawConn // writes what the system takes at once, or is nil

	// The boards it is on, and whether it joins no more. Guarded by Handler.mu.
	boards  map[string]struct{}
	leaving bool

	mu sync.Mutex
	// waiting is what the system hasn't taken yet, in order, and its length. While
	// there is any, one goroutine writes it.
	waiting [][]byte
	length  int
	failed  error
}

const (
	// maximumWaiting is for one peer, in bytes. Who misses more is closed: the app
	// connects again and loads the board.
	maximumWaiting = 1 << 20
	// controlFrame is the longest frame that the websocket package writes here.
	controlFrame = 2 + 125
)

var (
	errWaiting = errors.New("too much is waiting for a WebSocket")
	// errSlow is also how the log calls the limit.
	errSlow = errors.New("unread")
)

// accept opens a WebSocket. An error has been answered already.
func accept(w http.ResponseWriter, req *http.Request) (*peer, error) {
	taken := &takenConnection{ResponseWriter: w}
	socket, err := websocket.Accept(taken, req, &websocket.AcceptOptions{OriginPatterns: []string{"localhost:*"}})
	if err != nil {
		return nil, err
	}
	taken.peer.socket = socket
	return taken.peer, nil
}

// takenConnection gives the websocket package a peer in place of the connection.
type takenConnection struct {
	http.ResponseWriter
	peer *peer
}

func (t *takenConnection) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buffered, err := http.NewResponseController(t.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	t.peer = newPeer(conn)
	return t.peer, bufio.NewReadWriter(buffered.Reader, bufio.NewWriterSize(t.peer, controlFrame)), nil
}

func newPeer(conn net.Conn) *peer {
	p := &peer{Conn: conn}
	if system, ok := conn.(syscall.Conn); ok {
		p.nowWait, _ = system.SyscallConn()
	}
	return p
}

// textFrame is a message as it is sent to every peer, unmasked as from any
// server (RFC 6455, section 5.2).
func textFrame(data []byte) []byte {
	const finalText = 0x81
	frame := make([]byte, 0, len(data)+10)
	switch {
	case len(data) <= 125:
		frame = append(frame, finalText, byte(len(data)))
	case len(data) <= 0xffff:
		frame = binary.BigEndian.AppendUint16(append(frame, finalText, 126), uint16(len(data)))
	default:
		frame = binary.BigEndian.AppendUint64(append(frame, finalText, 127), uint64(len(data)))
	}
	return append(frame, data...)
}

// send passes a frame on without waiting for the other side. Frames arrive in the
// order of the calls. The frame must not change afterwards.
func (p *peer) send(frame []byte) error { return p.pass(frame, false) }

// Write is for the websocket package, which writes one whole control frame at a
// time and uses its buffer again.
func (p *peer) Write(frame []byte) (int, error) {
	if err := p.pass(frame, true); err != nil {
		return 0, err
	}
	return len(frame), nil
}

func (p *peer) pass(frame []byte, reused bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failed != nil {
		return p.failed
	}
	writing := len(p.waiting) > 0
	if !writing {
		written, err := p.writeNow(frame)
		if err != nil {
			return p.fail(err)
		}
		if frame = frame[written:]; len(frame) == 0 {
			return nil
		}
	}
	if p.length+len(frame) > maximumWaiting {
		return p.fail(errWaiting)
	}
	if reused {
		frame = append([]byte(nil), frame...)
	}
	p.waiting = append(p.waiting, frame)
	p.length += len(frame)
	if !writing {
		go p.writeWaiting()
	}
	return nil
}

// writeNow writes as much as the system takes without waiting.
func (p *peer) writeNow(frame []byte) (written int, err error) {
	if p.nowWait == nil {
		return 0, nil
	}
	failure := p.nowWait.Write(func(descriptor uintptr) bool {
		for {
			written, err = syscall.Write(int(descriptor), frame)
			if err != syscall.EINTR {
				return true
			}
		}
	})
	if err == syscall.EAGAIN {
		err = nil
	}
	return max(0, written), errors.Join(failure, err)
}

// writeWaiting writes until nothing waits any more. A frame that isn't taken
// within broadcastTimeout ends the connection.
func (p *peer) writeWaiting() {
	for {
		p.mu.Lock()
		frame := p.waiting[0]
		p.mu.Unlock()

		p.SetWriteDeadline(time.Now().Add(broadcastTimeout))
		_, err := p.Conn.Write(frame)
		p.SetWriteDeadline(time.Time{})

		p.mu.Lock()
		if p.failed == nil && err != nil {
			if timeout := net.Error(nil); errors.As(err, &timeout) && timeout.Timeout() {
				err = errSlow
			}
			p.fail(err)
		}
		if p.failed != nil {
			p.mu.Unlock()
			return
		}
		p.waiting[0] = nil
		p.waiting = p.waiting[1:]
		p.length -= len(frame)
		done := len(p.waiting) == 0
		if done {
			p.waiting = nil
		}
		p.mu.Unlock()
		if done {
			return
		}
	}
}

// end is fail for others.
func (p *peer) end(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failed == nil {
		p.fail(err)
	}
}

// fail ends the connection, which its reader then finds closed. It is called with
// mu held.
func (p *peer) fail(err error) error {
	p.failed = err
	p.waiting, p.length = nil, 0
	p.Conn.Close()
	return err
}

// unread says whether the connection was ended because nobody took its messages.
func (p *peer) unread() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failed == errSlow || p.failed == errWaiting
}

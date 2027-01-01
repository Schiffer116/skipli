package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

// pipeListener gives a server connections within the program, so that hours
// pass at once in a synctest bubble.
type pipeListener struct {
	connections     chan net.Conn
	context.Context // until it is closed
	close           context.CancelFunc
}

func (l pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.connections:
		return conn, nil
	case <-l.Done():
		return nil, net.ErrClosed
	}
}
func (l pipeListener) Close() error   { l.close(); return nil }
func (l pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

// startTestServer serves as in production, and returns how to connect to it.
func startTestServer(t *testing.T, router http.HandlerFunc, socket http.HandlerFunc) (connect func() net.Conn) {
	open, stop := context.WithCancel(context.Background())
	listener := pipeListener{make(chan net.Conn), open, stop}
	server := newServer("", serverHandler(router, socket))
	go server.Serve(listener)
	t.Cleanup(func() {
		server.Close()
		time.Sleep(time.Second) // it waits a moment after an early answer
	})
	return func() net.Conn {
		browser, accepted := net.Pipe()
		listener.connections <- accepted
		t.Cleanup(func() { browser.Close() })
		return browser
	}
}

// status is that of the next answer on a connection, or an error once closed.
func status(conn net.Conn) (int, error) {
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return 0, err
	}
	io.Copy(io.Discard, res.Body)
	return res.StatusCode, res.Body.Close()
}

const signIn = "POST /api/auth/send HTTP/1.1\r\nHost: skipli\r\nContent-Length: 100\r\n\r\n"

// Anyone can send these, without an account.
func TestUnfinishedRequestsKeepNobodyOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(_ http.ResponseWriter, req *http.Request) { io.ReadAll(req.Body) }, http.NotFound)
		var unfinished []net.Conn
		for range maximumRequests {
			conn := connect()
			fmt.Fprint(conn, signIn+"{")
			unfinished = append(unfinished, conn)
		}
		synctest.Wait()

		other := connect()
		fmt.Fprint(other, "GET /api/boards HTTP/1.1\r\nHost: skipli\r\n\r\n")
		if got, err := status(other); err != nil || got != http.StatusOK {
			t.Errorf("someone else gets %d, %v; want 200", got, err)
		}

		begun := time.Now()
		for _, conn := range unfinished {
			if got, err := status(conn); err != nil || got != http.StatusRequestTimeout {
				t.Fatalf("an unfinished request gets %d, %v; want 408", got, err)
			}
			if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("its connection: %v, want it closed", err)
			}
		}
		if waited := time.Since(begun); waited < longestPause || waited > longestPause+time.Second {
			t.Errorf("they were given up after %v, want %v", waited, longestPause)
		}
	})
}

func TestUnfinishedHeadersAreGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(http.ResponseWriter, *http.Request) {}, http.NotFound)
		conn := connect()
		fmt.Fprint(conn, "GET /api/boards HTTP/1.1\r\nHost:")
		begun := time.Now()
		if _, err := status(conn); err == nil || time.Since(begun) != longestPause {
			t.Errorf("got %v after %v, want the connection closed after %v", err, time.Since(begun), longestPause)
		}
	})
}

// A phone on a bad connection sends little at a time, over minutes, and the
// answer may take longer than the limit of a pause. Its connection stays usable.
func TestASlowPhoneIsNotCutOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		received := make(chan string, 1)
		connect := startTestServer(t, func(w http.ResponseWriter, req *http.Request) {
			body, _ := io.ReadAll(req.Body)
			received <- string(body)
			select {
			case <-req.Context().Done():
				w.WriteHeader(http.StatusInternalServerError)
			case <-time.After(3 * longestPause):
			}
		}, http.NotFound)
		conn := connect()
		for range 2 {
			fmt.Fprint(conn, signIn)
			for range 4 {
				time.Sleep(longestPause - time.Second)
				fmt.Fprint(conn, "0123456789012345678901234")
			}
			if got, err := status(conn); err != nil || got != http.StatusOK {
				t.Fatalf("got %d, %v; want 200", got, err)
			}
			if body := <-received; body != strings.Repeat("0123456789012345678901234", 4) {
				t.Errorf("the API received %q", body)
			}
			time.Sleep(time.Hour)
		}
	})
}

func TestABodyOfMoreThanTheMaximumIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(http.ResponseWriter, *http.Request) { t.Error("the API got the request") }, http.NotFound)
		conn := connect()
		go fmt.Fprintf(conn, "POST /api/boards HTTP/1.1\r\nHost: skipli\r\nContent-Length: %d\r\n\r\n%s", maximumBody+1, strings.Repeat(" ", maximumBody+1))
		if got, err := status(conn); err != nil || got != http.StatusRequestEntityTooLarge {
			t.Errorf("got %d, %v; want 413", got, err)
		}
	})
}

func TestAnOpenWebSocketHasNoTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, http.NotFound, func(w http.ResponseWriter, req *http.Request) {
			conn, err := websocket.Accept(w, req, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			kind, message, err := conn.Read(context.Background())
			if err != nil {
				t.Errorf("the server lost the WebSocket: %v", err)
				return
			}
			conn.Write(context.Background(), kind, message)
		})
		transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return connect(), nil }}
		conn, _, err := websocket.Dial(context.Background(), "ws://skipli/api/ws", &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		time.Sleep(2 * time.Hour)
		if err := conn.Write(context.Background(), websocket.MessageText, []byte("ping")); err != nil {
			t.Fatal(err)
		}
		if _, message, err := conn.Read(context.Background()); err != nil || string(message) != "ping" {
			t.Errorf("after two hours: %q, %v", message, err)
		}
	})
}

// largeAnswer is more than any buffer on the way holds.
var largeAnswer = strings.Repeat("0123456789abcdef", 10*answerPart/16)

func TestAnswersNobodyReceivesKeepNobodyOutForLong(t *testing.T) {
	for name, receive := range map[string]func(net.Conn){
		"nothing": func(net.Conn) {},
		"a byte at a time": func(conn net.Conn) {
			for {
				if _, err := conn.Read(make([]byte, 1)); err != nil {
					return
				}
				time.Sleep(time.Second)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				connect := startTestServer(t, func(w http.ResponseWriter, req *http.Request) {
					if req.URL.Path == "/api/large" {
						io.WriteString(w, largeAnswer)
					}
				}, http.NotFound)
				for range maximumRequests {
					conn := connect()
					fmt.Fprint(conn, "GET /api/large HTTP/1.1\r\nHost: skipli\r\n\r\n")
					go receive(conn)
				}
				time.Sleep(longestTransfer + time.Second)
				other := connect()
				fmt.Fprint(other, "GET /api/boards HTTP/1.1\r\nHost: skipli\r\n\r\n")
				if got, err := status(other); err != nil || got != http.StatusOK {
					t.Errorf("someone else gets %d, %v; want 200", got, err)
				}
			})
		})
	}
}

func TestASlowPhoneReceivesAWholeAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, largeAnswer) }, http.NotFound)
		conn := connect()
		for range 2 {
			fmt.Fprint(conn, "GET /api/large HTTP/1.1\r\nHost: skipli\r\n\r\n")
			res, err := http.ReadResponse(bufio.NewReaderSize(conn, 16), nil)
			if err != nil {
				t.Fatal(err)
			}
			var body strings.Builder
			for err == nil {
				_, err = io.CopyN(&body, res.Body, answerPart)
				time.Sleep(10 * time.Second)
			}
			if err != io.EOF || body.String() != largeAnswer {
				t.Errorf("received %d of %d bytes: %v", body.Len(), len(largeAnswer), err)
			}
			time.Sleep(time.Hour)
		}
	})
}

func post(conn net.Conn, length, sent int) {
	fmt.Fprintf(conn, "POST /api/boards HTTP/1.1\r\nHost: skipli\r\nContent-Length: %d\r\n\r\n%s", length, strings.Repeat(" ", sent))
}

// Anyone can send these too, and one server has 2 GB.
func TestUnfinishedBodiesTakeABoundedAmountOfMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(_ http.ResponseWriter, req *http.Request) { io.ReadAll(req.Body) }, http.NotFound)
		fits := maximumBodies / maximumBody
		refused := 0
		var unfinished []net.Conn
		for range fits + 6 {
			conn := connect()
			go post(conn, maximumBody, maximumBody-10)
			synctest.Wait()
			conn.SetReadDeadline(time.Now().Add(time.Millisecond))
			if got, err := status(conn); err == nil && got == http.StatusServiceUnavailable {
				refused++
			} else {
				conn.SetReadDeadline(time.Time{})
				unfinished = append(unfinished, conn)
			}
		}
		if len(unfinished) != fits || refused != 6 {
			t.Fatalf("%d bodies wait and %d are refused, want %d and 6", len(unfinished), refused, fits)
		}

		for size, want := range map[int]int{smallBody: http.StatusOK, maximumBody: http.StatusServiceUnavailable} {
			conn := connect()
			go post(conn, size, size)
			if got, err := status(conn); err != nil || got != want {
				t.Errorf("meanwhile a body of %d bytes gets %d, %v; want %d", size, got, err, want)
			}
		}

		for _, conn := range unfinished {
			if got, err := status(conn); err != nil || got != http.StatusRequestTimeout {
				t.Fatalf("an unfinished body gets %d, %v; want 408", got, err)
			}
		}
		// More than fits at once, one after the other: each gives back what it took.
		for range fits + 1 {
			conn := connect()
			go post(conn, maximumBody, maximumBody)
			if got, err := status(conn); err != nil || got != http.StatusOK {
				t.Fatalf("afterwards a whole body gets %d, %v; want 200", got, err)
			}
		}
	})
}

func TestABodyHasALimitInAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(http.ResponseWriter, *http.Request) { t.Error("the API got the request") }, http.NotFound)
		conn := connect()
		begun := time.Now()
		go func() {
			fmt.Fprint(conn, signIn)
			for {
				if _, err := fmt.Fprint(conn, " "); err != nil {
					return
				}
				time.Sleep(longestPause / 2)
			}
		}()
		if got, err := status(conn); err != nil || got != http.StatusRequestTimeout || time.Since(begun) != longestTransfer {
			t.Errorf("got %d, %v after %v; want 408 after %v", got, err, time.Since(begun), longestTransfer)
		}
		time.Sleep(longestPause) // until the sender has noticed
	})
}

func TestHeadersHaveAMaximum(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(http.ResponseWriter, *http.Request) {}, http.NotFound)
		// API Gateway takes up to 10 KB, and net/http 4 KB more than it is told.
		for size, want := range map[int]int{12 << 10: http.StatusOK, maximumHeaders + 5<<10: http.StatusRequestHeaderFieldsTooLarge} {
			conn := connect()
			go fmt.Fprintf(conn, "GET /api/boards HTTP/1.1\r\nHost: skipli\r\nCookie: id_token=%s\r\n\r\n", strings.Repeat("x", size))
			if got, err := status(conn); err != nil || got != want {
				t.Errorf("headers of %d bytes get %d, %v; want %d", size, got, err, want)
			}
		}
	})
}

// A request's memory is given back once it ends, which for a WebSocket can take
// hours.
func TestOpenWebSocketsHoldNoMemoryForBodies(t *testing.T) {
	const upgrade = "GET /api/ws HTTP/1.1\r\nHost: skipli\r\nConnection: Upgrade\r\nUpgrade: WebSocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: MDEyMzQ1Njc4OWFiY2RlZg==\r\n"
	synctest.Test(t, func(t *testing.T) {
		connect := startTestServer(t, func(_ http.ResponseWriter, req *http.Request) { io.ReadAll(req.Body) }, func(w http.ResponseWriter, req *http.Request) {
			conn, err := websocket.Accept(w, req, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			conn.Read(context.Background())
		})
		whole := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", maximumBody, strings.Repeat(" ", maximumBody))
		for range maximumBodies / maximumBody {
			for body, want := range map[string]int{"\r\n": http.StatusSwitchingProtocols, whole: http.StatusBadRequest} {
				conn := connect()
				go fmt.Fprint(conn, upgrade+body)
				if got, err := status(conn); err != nil || got != want {
					t.Fatalf("a WebSocket with %d bytes after its headers gets %d, %v; want %d", len(body), got, err, want)
				}
			}
		}
		conn := connect()
		go post(conn, maximumBody, maximumBody)
		if got, err := status(conn); err != nil || got != http.StatusOK {
			t.Errorf("with the WebSockets open, a body of 1 MiB gets %d, %v; want 200", got, err)
		}

		// None of the body has to arrive for the refusal. The library takes the
		// long s for an s.
		for _, request := range []string{upgrade, strings.Replace(upgrade, "WebSocket", "web\u017focket", 1)} {
			for _, body := range []string{"Content-Length: 1\r\n\r\n", "Transfer-Encoding: chunked\r\n\r\n"} {
				conn, begun := connect(), time.Now()
				go fmt.Fprint(conn, request+body)
				if got, err := status(conn); err != nil || got != http.StatusBadRequest || time.Since(begun) != 0 {
					t.Errorf("%q gets %d, %v after %v; want 400 at once", request+body, got, err, time.Since(begun))
				}
			}
		}
	})
}

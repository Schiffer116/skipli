package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Schiffer116/skipli/api/internal/workload"
)

// measure runs one build under load and returns its result as a line of Go
// benchmark output, with its answers to one request of each kind.
func measure(o options, aws *standIn, binary string) (result string, answers []string, err error) {
	aws.reset()
	api, err := startServer(binary, o.core, aws)
	if err != nil {
		return "", nil, err
	}
	defer api.stop()

	if answers, err = sampleAnswers(api.address, aws.tokens); err != nil {
		return "", nil, err
	}

	var recording, stopped atomic.Bool
	var sent atomic.Int64
	times := make([][]time.Duration, o.connections)
	failures := make([]error, o.connections)
	var clients sync.WaitGroup
	for i := range o.connections {
		clients.Go(func() {
			c, err := dial(api.address, aws.tokens)
			if err != nil {
				failures[i] = err
				return
			}
			defer c.conn.Close()
			for !stopped.Load() {
				begun := time.Now()
				if _, err := c.send(workload.Nth(int(sent.Add(1))), "gzip"); err != nil {
					failures[i] = err
					return
				}
				if recording.Load() {
					times[i] = append(times[i], time.Since(begun))
				}
			}
		})
	}

	time.Sleep(o.warmUp)
	used, err := api.processorTime()
	readUnits, writeUnits := aws.table.Load().Units()
	begun := time.Now()
	recording.Store(true)
	time.Sleep(o.duration)
	recording.Store(false)
	elapsed := time.Since(begun)
	usedAfter, errAfter := api.processorTime()
	readAfter, writeAfter := aws.table.Load().Units()
	stopped.Store(true)
	clients.Wait()

	memory, errMemory := api.peakMemory()
	if err := errors.Join(append(failures, err, errAfter, errMemory)...); err != nil {
		return "", nil, err
	}
	all := slices.Concat(times...)
	if len(all) == 0 {
		return "", nil, errors.New("no request was answered")
	}
	slices.Sort(all)
	count := float64(len(all))
	percentile := func(p int) float64 { return float64(all[len(all)*p/100].Microseconds()) / 1000 }
	return fmt.Sprintf("BenchmarkServer %d %.0f requests/s %.1f cpu-us/request %.1f p95-ms %.1f p99-ms %.3f read-units/request %.3f write-units/request %.1f peak-MB %.0f core-%%",
		len(all), count/elapsed.Seconds(), float64((usedAfter-used).Microseconds())/count,
		percentile(95), percentile(99), (readAfter-readUnits)/count, (writeAfter-writeUnits)/count,
		float64(memory)/1e6, 100*(usedAfter-used).Seconds()/elapsed.Seconds()), answers, nil
}

var description = regexp.MustCompile(`"description":"[^"]*"`)

// sampleAnswers asks for one of each kind of request, then for the board
// edit, so its answer shows it.
func sampleAnswers(address string, tokens []string) ([]string, error) {
	c, err := dial(address, tokens)
	if err != nil {
		return nil, err
	}
	defer c.conn.Close()
	var answers []string
	for _, kind := range workload.Kinds {
		request := kind.New(0, 0)
		if request.Method == http.MethodPost {
			request.Body = description.ReplaceAllString(request.Body, `"description":"edited"`)
		}
		answer, err := c.send(request, "identity")
		if err != nil {
			return nil, err
		}
		answers = append(answers, answer)
	}
	return answers, nil
}

type client struct {
	conn   net.Conn
	in     *bufio.Reader
	out    bytes.Buffer
	tokens []string
}

func dial(address string, tokens []string) (*client, error) {
	conn, err := net.Dial("tcp", address)
	if err != nil {
		return nil, err
	}
	return &client{conn: conn, in: bufio.NewReaderSize(conn, 16<<10), tokens: tokens}, nil
}

// send writes the request itself, as net/http's client would take more
// processor time than the API has.
func (c *client) send(r workload.Request, encoding string) (string, error) {
	c.out.Reset()
	fmt.Fprintf(&c.out, "%s %s HTTP/1.1\r\nHost: skipli\r\nAccept-Encoding: %s\r\nCookie: id_token=%s\r\n", r.Method, r.Path, encoding, c.tokens[r.User])
	if r.Body != "" {
		fmt.Fprintf(&c.out, "Content-Type: application/json\r\nContent-Length: %d\r\n", len(r.Body))
	}
	fmt.Fprintf(&c.out, "\r\n%s", r.Body)
	if _, err := c.conn.Write(c.out.Bytes()); err != nil {
		return "", err
	}
	response, err := http.ReadResponse(c.in, nil)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", err
	}
	if response.StatusCode != r.Status {
		return "", fmt.Errorf("%s %s answered %d: %s", r.Method, r.Path, response.StatusCode, body)
	}
	return string(body), nil
}

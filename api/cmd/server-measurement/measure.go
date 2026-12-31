package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Schiffer116/skipli/api/internal/workload"
)

const (
	attempts    = 3  // at one measurement
	disturbance = 10 // percent of the core used by other programs that spoils one
)

// measurement is one line of results.
type measurement []metric

type metric struct {
	unit, format string
	value        float64
}

// String is the measurement as Go benchmarks write theirs.
func (m measurement) String() string {
	var line strings.Builder
	for _, metric := range m {
		fmt.Fprintf(&line, " "+metric.format+" %s", metric.value, metric.unit)
	}
	return line.String()
}

// othersUnit is the share of the core that went to other programs.
const othersUnit = "others-%"

func (m measurement) others() float64 {
	return m[slices.IndexFunc(m, func(metric metric) bool { return metric.unit == othersUnit })].value
}

// measureUndisturbed repeats a measurement during which other programs used
// the core, and returns the least disturbed one.
func measureUndisturbed(o options, aws *standIn, s *subject) (best measurement, answers []string, err error) {
	for range attempts {
		result, answered, err := measure(o, aws, s)
		if err != nil {
			return nil, nil, err
		}
		if best == nil || result.others() < best.others() {
			best, answers = result, answered
		}
		if result.others() <= disturbance {
			break
		}
		fmt.Printf("%-18s%s (disturbed)\n", s.name, result)
	}
	return best, answers, nil
}

// measure runs one build under load and returns its result, with its answers
// to a sample of the requests.
func measure(o options, aws *standIn, s *subject) (result measurement, answers []string, err error) {
	w := s.workload
	aws.reset(w)
	api, err := startServer(s.binary, o.core, aws)
	if err != nil {
		return nil, nil, err
	}
	defer api.stop()

	b := newBrowsers(api.address, aws.tokens, s.tags)
	defer b.close()
	if answers, err = b.sampleAnswers(w); err != nil {
		return nil, nil, err
	}
	if err := b.connectOthers(o, w); err != nil {
		return nil, nil, err
	}
	served := w.Served(o.warmUp, o.requests)
	for _, phase := range []struct {
		count   int
		request func(n int) workload.Request
	}{
		{len(served), func(n int) workload.Request { return served[n] }},
		{w.Present(), w.Opening},
		{o.warmUp, w.Nth},
	} {
		if _, err := b.send(o, phase.count, phase.request); err != nil {
			return nil, nil, err
		}
	}

	used, err := api.processorTime()
	busy, errBusy := coreTime(o.core)
	readUnits, writeUnits := aws.table.Load().Units()
	bytesBefore := b.bytes.Load()
	messages, opens, notModified := b.messages.Load(), b.opens.Load(), b.notModified.Load()
	begun := time.Now()
	times, errLoad := b.send(o, o.requests, func(n int) workload.Request { return w.Nth(o.warmUp + n) })
	elapsed := time.Since(begun)
	usedAfter, errAfter := api.processorTime()
	busyAfter, errBusyAfter := coreTime(o.core)
	readAfter, writeAfter := aws.table.Load().Units()
	memory, errMemory := api.peakMemory()
	if err := errors.Join(err, errBusy, errLoad, errAfter, errBusyAfter, errMemory); err != nil {
		return nil, nil, err
	}

	slices.Sort(times)
	count := float64(len(times))
	percentile := func(p int) float64 { return float64(times[len(times)*p/100].Microseconds()) / 1000 }
	result = measurement{
		{"requests/s", "%.0f", count / elapsed.Seconds()},
		{"cpu-us/request", "%.1f", float64((usedAfter - used).Microseconds()) / count},
		{"p95-ms", "%.1f", percentile(95)},
		{"p99-ms", "%.1f", percentile(99)},
		{"read-units/request", "%.3f", (readAfter - readUnits) / count},
		{"write-units/request", "%.3f", (writeAfter - writeUnits) / count},
		{"response-KB/request", "%.3f", float64(b.bytes.Load()-bytesBefore) / 1000 / count},
		{"peak-MB", "%.1f", float64(memory) / 1e6},
		{"core-%", "%.0f", 100 * (usedAfter - used).Seconds() / elapsed.Seconds()},
		{othersUnit, "%.0f", 100 * max(0, (busyAfter-busy)-(usedAfter-used)).Seconds() / elapsed.Seconds()},
	}
	if w.UnchangedShare > 0 {
		result = append(result, metric{"unchanged-%", "%.0f", 100 * float64(b.notModified.Load()-notModified) / float64(b.opens.Load()-opens)})
	}
	if w.LiveShare > 0 || w.Sockets > 0 {
		result = append(result, metric{"live-messages/request", "%.3f", float64(b.messages.Load()-messages) / count})
	}
	return result, answers, nil
}

// send sends count requests, as many at once as there are connections, and
// returns how long each took once all are answered. A fixed number of
// requests, rather than of seconds, has every build do the same work. What the
// app does after opening a board is not part of its time.
func (b *browsers) send(o options, count int, request func(n int) workload.Request) ([]time.Duration, error) {
	var sent atomic.Int64
	times := make([]time.Duration, count)
	failures := make([]error, o.connections)
	var clients sync.WaitGroup
	for i := range o.connections {
		clients.Go(func() {
			c, err := b.dial()
			if err != nil {
				failures[i] = err
				return
			}
			defer c.conn.Close()
			for n := int(sent.Add(1)) - 1; n < count; n = int(sent.Add(1)) - 1 {
				r := request(n)
				begun := time.Now()
				_, err := c.send(r, "gzip")
				times[n] = time.Since(begun)
				if err == nil && r.Live {
					err = b.watch(c, r)
				}
				if err != nil {
					failures[i] = err
					return
				}
			}
		})
	}
	clients.Wait()
	return times, errors.Join(failures...)
}

func (b *browsers) sampleAnswers(w *workload.Workload) ([]string, error) {
	c, err := b.dial()
	if err != nil {
		return nil, err
	}
	defer c.conn.Close()
	var answers []string
	for _, request := range w.Sample() {
		answer, err := c.send(request, "identity")
		if err != nil {
			return nil, err
		}
		answers = append(answers, answer)
	}
	return answers, nil
}

type client struct {
	*browsers
	conn net.Conn
	in   *bufio.Reader
	out  bytes.Buffer
}

func (b *browsers) dial() (*client, error) {
	conn, err := net.Dial("tcp", b.address)
	if err != nil {
		return nil, err
	}
	return &client{browsers: b, conn: conn, in: bufio.NewReaderSize(conn, 16<<10)}, nil
}

// send writes the request itself, as net/http's client would take more
// processor time than the API has.
func (c *client) send(r workload.Request, encoding string) (string, error) {
	c.out.Reset()
	fmt.Fprintf(&c.out, "%s %s HTTP/1.1\r\nHost: skipli\r\nAccept-Encoding: %s\r\nCookie: id_token=%s\r\n", r.Method, r.Path, encoding, c.tokens[r.User])
	if tag, ok := c.tags.Load(r.Path); ok && r.Unchanged {
		fmt.Fprintf(&c.out, "If-None-Match: %s\r\n", tag)
	}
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
	c.bytes.Add(int64(len(body)))
	if r.OpensBoard() {
		c.opens.Add(1)
		if tag := response.Header.Get("ETag"); tag != "" {
			c.tags.Store(r.Path, tag)
		}
		if response.StatusCode == http.StatusNotModified && r.Unchanged {
			c.notModified.Add(1)
			return "", nil
		}
	}
	if response.StatusCode != r.Status {
		return "", fmt.Errorf("%s %s answered %d: %s", r.Method, r.Path, response.StatusCode, body)
	}
	return string(body), nil
}

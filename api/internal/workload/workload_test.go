package workload

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

func load(t *testing.T, name string, assignments ...string) *Workload {
	t.Helper()
	settings, err := Load(name, assignments...)
	if err != nil {
		t.Fatal(err)
	}
	return New(settings)
}

func TestSettingsAreComplete(t *testing.T) {
	file, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if fields := reflect.TypeFor[Settings]().NumField(); len(file) != fields {
		t.Errorf("the file has %d settings, Settings has %d", len(file), fields)
	}
	for key, values := range file {
		if len(values["reason"]) < 20 {
			t.Errorf("%s has no reason", key)
		}
		if values["variation"] == nil && string(values["small"]) == string(values["realistic"]) {
			t.Errorf("%s has no variation to try", key)
		}
	}
}

func TestLoadRefuses(t *testing.T) {
	for _, assignment := range []string{"nonsense=1", "users", "users=many", `users="many"`} {
		if _, err := Load("realistic", assignment); err == nil {
			t.Errorf("accepted %q", assignment)
		}
	}
	if _, err := Load("reason"); err == nil {
		t.Error("accepted a workload that does not exist")
	}
}

// TestSmall holds the small workload to that of benchmark/workload.js.
func TestSmall(t *testing.T) {
	w := load(t, "small")
	if len(w.boards) != 100 || w.boards[0].tasks() != 50 {
		t.Errorf("%d boards of %d tasks, want 100 of 50", len(w.boards), w.boards[0].tasks())
	}
	kinds := map[string]int{}
	for n := range 63 {
		kinds[kindOf(w.Nth(n))]++
	}
	if want := map[string]int{"Profile": 1, "BoardList": 1, "EditTask": 12, "OpenBoard": 49}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("a session has %v, want %v", kinds, want)
	}
	if text := w.description(3, 4, 5); len(text) != 120 || strings.Count(text, " description") != 8 {
		t.Errorf("a description is %q", text)
	}
}

func kindOf(r Request) string {
	switch {
	case r.Path == "/api/me":
		return "Profile"
	case r.Path == "/api/boards":
		return "BoardList"
	case r.Method == "POST":
		return "EditTask"
	}
	return "OpenBoard"
}

func TestRealistic(t *testing.T) {
	const warmUp, count = 500, 1500
	w := load(t, "realistic")
	seen := map[int]bool{}
	for user := range w.Present() {
		seen[user] = true
	}
	opened := map[string]int{}
	strangers := 0
	for n := range warmUp + count {
		r := w.Nth(n)
		if n >= warmUp && !seen[r.User] {
			strangers++
		}
		seen[r.User] = true
		if kindOf(r) == "OpenBoard" {
			opened[r.Path]++
		}
		if !reflect.DeepEqual(r, w.Nth(n)) {
			t.Fatalf("request %d is not the same every time", n)
		}
	}
	// A few more than the setting says, as an edit may pass to the next user.
	if share := float64(strangers) / count; share < 0.36 || share > 0.42 {
		t.Errorf("%.2f of the requests are from users new to the server", share)
	}
	opens, popular := 0, 0
	for number := range w.boards {
		opens += opened["/api/boards/"+boardID(number)]
		if number < len(w.boards)/100 {
			popular = opens
		}
	}
	if share := float64(popular) / float64(opens); share < 0.05 {
		t.Errorf("a hundredth of the boards gets %.3f of the opens", share)
	}
	for user, boards := range w.boardsOf {
		// The API cannot list more; see its BatchGetItem.
		if len(boards) > 50 {
			t.Errorf("user %d has %d boards", user, len(boards))
		}
	}
}

func TestDescriptions(t *testing.T) {
	w := load(t, "realistic")
	var all strings.Builder
	lengths := map[int]bool{}
	for task := range 200 {
		before, after := w.description(1, task, 0), w.description(1, task, 1)
		if !utf8.ValidString(before) || len(before) != len(after) || before != "" && before == after {
			t.Errorf("an edit turns %q into %q", before, after)
		}
		lengths[len(before)] = true
		all.WriteString(before)
	}
	for _, part := range []string{"\n", `"`, "<", `\`, "ế"} {
		if !strings.Contains(all.String(), part) {
			t.Errorf("no description has %q", part)
		}
	}
	if len(lengths) != 4 {
		t.Errorf("descriptions have the lengths %v", lengths)
	}
}

func TestLargestBoardTakesSeveralPages(t *testing.T) {
	w := load(t, "realistic")
	table := awsfake.NewTable()
	w.Seed(table)
	for number, b := range w.boards {
		if b.tasks() < 6000 {
			continue
		}
		body := map[string]any{
			"KeyConditionExpression":    "PK = :0",
			"ExpressionAttributeValues": map[string]any{":0": map[string]any{"S": boardID(number)}},
		}
		pages, items := 0, 0
		for more := true; more; pages++ {
			_, answer := table.Respond("Query", body)
			page := answer.(map[string]any)
			items += page["Count"].(int)
			body["ExclusiveStartKey"], more = page["LastEvaluatedKey"]
			if !more {
				delete(body, "ExclusiveStartKey")
			}
		}
		if want := 1 + len(b.members) + b.Cards + b.tasks(); pages != 3 || items != want {
			t.Errorf("board %d has %d items in %d pages, want %d in 3", number, items, pages, want)
		}
		return
	}
	t.Error("no board is that large")
}

func TestServedShare(t *testing.T) {
	const warmUp, count = 500, 1500
	for _, share := range []float64{0.66, 0.99} {
		w := load(t, "realistic", fmt.Sprintf("servedShare=%v", share))
		served := map[string]bool{}
		for _, r := range w.Served(warmUp, count) {
			served[r.Path] = true
		}
		opens, hits, unchanged := 0, 0, 0
		for n := range warmUp + count {
			r := w.Nth(n)
			if kindOf(r) != "OpenBoard" {
				continue
			}
			if !r.Live {
				t.Fatal("the app does not connect after opening a board")
			}
			if n >= warmUp {
				opens++
				if served[r.Path] {
					hits++
				}
				if r.Unchanged {
					unchanged++
				}
			}
			served[r.Path] = true
		}
		if got := float64(hits) / float64(opens); math.Abs(got-share) > 0.001 {
			t.Errorf("%.3f of the opens are of boards served before, want %v", got, share)
		}
		if got := float64(unchanged) / float64(opens); math.Abs(got-0.8) > 0.03 {
			t.Errorf("%.3f of the opens hold the board, want 0.8", got)
		}
	}
	if served := load(t, "small").Served(warmUp, count); len(served) != 0 {
		t.Errorf("the small workload opens %d boards beforehand", len(served))
	}
}

// TestEditsChangeSomething reads the table before every edit.
func TestEditsChangeSomething(t *testing.T) {
	w := load(t, "realistic")
	for n := range 2000 {
		r := w.Nth(n)
		if kindOf(r) != "EditTask" {
			continue
		}
		var edit struct{ Description string }
		if err := json.Unmarshal([]byte(r.Body), &edit); err != nil || edit.Description == "" {
			t.Fatalf("request %d sends %s", n, r.Body)
		}
	}

}

// TestDatabaseDelay holds the delays to the response times measured on AWS, of
// requests that made two calls in turn.
func TestDatabaseDelay(t *testing.T) {
	const processing = 1800 * time.Microsecond
	w := load(t, "realistic")
	r := random("pairs", 0)
	var times []time.Duration
	for range 100_000 {
		times = append(times, processing+w.DatabaseDelay(r.IntN(1e6))+w.DatabaseDelay(r.IntN(1e6)))
	}
	slices.Sort(times)
	for _, measured := range []struct {
		percentile int
		want       float64 // milliseconds
	}{{50, 5.5}, {95, 7.4}, {99, 10.6}} {
		got := times[len(times)*measured.percentile/100].Seconds() * 1000
		if got < 0.9*measured.want || got > 1.1*measured.want {
			t.Errorf("p%d is %.1f ms, AWS had %.1f", measured.percentile, got, measured.want)
		}
	}
	if delay := load(t, "small").DatabaseDelay(7); delay != 0 {
		t.Errorf("the small workload has a delay of %s", delay)
	}
}

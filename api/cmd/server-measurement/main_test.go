package main

import (
	"strings"
	"testing"
)

func TestChangesTable(t *testing.T) {
	line := func(requests, live float64) measurement {
		m := measurement{{"requests/s", "%.0f", requests}, {"read-units/request", "%.1f", 0}}
		if live > 0 {
			m = append(m, metric{"live-messages/request", "%.1f", live})
		}
		return m
	}
	// A setting may add a figure that the unchanged workload does not have.
	got := changes([]*subject{
		{name: "unchanged", measurements: []measurement{line(100, 0), line(300, 0), line(210, 0), line(190, 0)}},
		{name: "sockets", measurements: []measurement{line(150, 2)}},
	})
	want := `| Setting changed | requests/s | read-units/request |
|---|---|---|
| unchanged | 200 | 0.0 |
| sockets | 150 (-25%) | 0.0 |
`
	if got != want {
		t.Errorf("printed\n%swant\n%s", got, want)
	}
}

func TestOthersIsReported(t *testing.T) {
	m := measurement{{"core-%", "%.0f", 90}, {othersUnit, "%.0f", 7}}
	if m.others() != 7 || !strings.Contains(m.String(), "7 others-%") {
		t.Errorf("%v has others at %v", m, m.others())
	}
}

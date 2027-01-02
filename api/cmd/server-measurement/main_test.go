package main

import (
	"strings"
	"testing"
)

func TestChangesTable(t *testing.T) {
	line := func(requests float64, more ...metric) measurement {
		return append(append(measurement{{"requests/s", "%.0f", requests}}, more...), metric{"read-units/request", "%.1f", 0})
	}
	unchanged := metric{"unchanged-%", "%.0f", 80}
	// A setting may add a figure, or take one away.
	got := changes([]*subject{
		{name: "unchanged", measurements: []measurement{line(100, unchanged), line(300, unchanged), line(210, unchanged), line(190, unchanged)}},
		{name: "sockets", measurements: []measurement{line(150, unchanged, metric{"live-messages/request", "%.1f", 2})}},
		{name: "unchangedShare", measurements: []measurement{line(100)}},
	})
	want := `| Setting changed | requests/s | unchanged-% | read-units/request |
|---|---|---|---|
| unchanged | 200 | 80 | 0.0 |
| sockets | 150 (-25%) | 80 (+0%) | 0.0 |
| unchangedShare | 100 (-50%) | - | 0.0 |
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

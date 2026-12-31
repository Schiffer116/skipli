package workload

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Settings are the assumptions about how Skipli is used, as there are no
// figures of its use. settings.json has the values and the reason for each.
type Settings struct {
	Users              int
	ReturningShare     float64
	ServedShare        float64
	UnchangedShare     float64
	LiveShare          float64
	BoardsPerUser      int
	MembersPerBoard    []Choice[int]
	BoardSizes         []Choice[BoardSize]
	BoardPopularity    float64
	DescriptionLengths []Choice[int]
	Vocabulary         int
	EscapedShare       float64
	RequestShares      map[string]int
	DatabaseDelays     []Choice[float64]
	Sockets            int
}

// Choice is a value and how often it occurs.
type Choice[T any] struct {
	Share float64
	Value T
}

type BoardSize struct{ Cards, TasksPerCard int }

// pick is the value at a point from 0 to 1.
func pick[T any](choices []Choice[T], point float64) T {
	for _, choice := range choices {
		if point < choice.Share {
			return choice.Value
		}
		point -= choice.Share
	}
	return choices[len(choices)-1].Value
}

//go:embed settings.json
var settingsFile []byte

// setting has the value of one setting in each workload, by the workload's
// name, with a "reason" and, where the two are equal, a "variation" to try.
type setting map[string]json.RawMessage

func readSettings() (map[string]setting, error) {
	var file map[string]setting
	err := json.Unmarshal(settingsFile, &file)
	return file, err
}

// Load returns the settings of the workload "small" or "realistic", changed
// by assignments such as "users=100".
func Load(name string, assignments ...string) (Settings, error) {
	file, err := readSettings()
	if err != nil {
		return Settings{}, err
	}
	values := map[string]json.RawMessage{}
	for key, s := range file {
		value, ok := s[name]
		if !ok || name == "reason" || name == "variation" {
			return Settings{}, fmt.Errorf("there is no workload %q", name)
		}
		values[key] = value
	}
	for _, assignment := range assignments {
		key, value, _ := strings.Cut(assignment, "=")
		if _, ok := values[key]; !ok || !json.Valid([]byte(value)) {
			return Settings{}, fmt.Errorf("%q does not give a setting a JSON value", assignment)
		}
		values[key] = json.RawMessage(value)
	}

	chosen, err := json.Marshal(values)
	if err != nil {
		return Settings{}, err
	}
	var settings Settings
	decoder := json.NewDecoder(bytes.NewReader(chosen))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(&settings)
	return settings, err
}

// Variations returns one assignment for each setting that changes the
// realistic workload: to the small one's value, or to the variation where
// that is the same.
func Variations() ([]string, error) {
	file, err := readSettings()
	if err != nil {
		return nil, err
	}
	var assignments []string
	for _, key := range slices.Sorted(maps.Keys(file)) {
		value, ok := file[key]["variation"]
		if !ok {
			value = file[key]["small"]
		}
		var line bytes.Buffer
		if err := json.Compact(&line, value); err != nil {
			return nil, err
		}
		assignments = append(assignments, key+"="+line.String())
	}
	return assignments, nil
}

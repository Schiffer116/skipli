package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
)

// Frames that say nothing about the cause: the layers every request and every
// call to AWS passes through, and the runtime's own entry points.
const passedThrough = `\.Handle(Finalize|Build|Serialize|Initialize|Deserialize|Middleware)?$|\.func[0-9.]+$|\(partial-inline\)$|-fm$|ServeHTTP|invokeOperation|^net/http\.|^github.com/aws/(smithy-go|aws-sdk-go-v2/aws)/|^runtime\.(mcall|goexit|systemstack|main|morestack)`

// summaries are the lists of functions the report shows of a step, each over
// all its servers together.
var summaries = []struct {
	title, kind string
	options     []string
}{
	{"Processor time, by the function itself", "processor", []string{"-nodecount=10"}},
	{"Processor time, with the functions it calls", "processor", []string{"-cum", "-nodecount=15", "-hide=" + passedThrough}},
	{"Heap allocated since the server started", "heap", []string{"-sample_index=alloc_space", "-nodecount=5"}},
	{"Waiting for mutexes", "mutex", []string{"-nodecount=5"}},
	{"Blocked while answering requests", "blocking", []string{"-cum", "-nodecount=5", "-focus=skipli/api/internal", "-ignore=internal/profiling", "-hide=" + passedThrough + `|^runtime\.`}},
}

func profileFile(directory string, step Step, server int, kind string) string {
	return filepath.Join(directory, step.Name, fmt.Sprintf("server-%d-%s", server, kind))
}

// topFunctions is what `go tool pprof -top` prints of a step's profiles of one
// kind, without its heading. found is false when no server saved one.
func topFunctions(directory string, step Step, kind string, options []string) (table string, found bool, err error) {
	files, err := filepath.Glob(filepath.Join(directory, step.Name, "server-*-"+kind+".pprof"))
	if err != nil || len(files) == 0 {
		return "", false, err
	}
	out, err := exec.Command("go", append(append([]string{"tool", "pprof", "-top"}, options...), files...)...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w: %s", err, exit.Stderr)
		}
		return "", false, fmt.Errorf("pprof of the %s profiles of %s: %w", kind, step.Name, err)
	}
	const heading = "      flat  flat%"
	_, rows, _ := strings.Cut(string(out), heading)
	if strings.Count(strings.TrimSpace(rows), "\n") == 0 {
		return "None recorded.", true, nil
	}
	return heading + strings.TrimRight(rows, "\n"), true, nil
}

// goroutines is the mean and the highest count a server recorded in a step. ok
// is false when it recorded none.
func goroutines(directory string, step Step, server int) (mean, highest float64, ok bool, err error) {
	table, err := readTable(profileFile(directory, step, server, "goroutines.csv"), 2)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(table) == 0 {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	for _, row := range table {
		mean += row[1] / float64(len(table))
		highest = max(highest, row[1])
	}
	return mean, highest, true, nil
}

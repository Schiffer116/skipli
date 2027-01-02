// Command server-measurement compares builds of the API on this machine. Each
// build runs unmodified on one processor core with 2 GB of memory, as on the
// Benchmark's server, against a stand-in for DynamoDB and the user pool, while
// a load generator sends a workload (internal/workload) as fast as it is
// answered. The builds take turns, and each one's results are written for
// benchstat. With -assumptions, one build takes turns with itself under the
// workload with one setting changed at a time.
//
// benchmark/compare_revisions.sh builds two revisions, or one, and runs it.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Schiffer116/skipli/api/internal/workload"
)

type options struct {
	core        int
	connections int
	warmUp      int
	requests    int
	rounds      int
	output      string
	workload    string
	settings    []string
	assumptions bool
}

func main() {
	var o options
	flag.IntVar(&o.core, "core", 3, "processor core the API runs on; run this command on others")
	flag.IntVar(&o.connections, "connections", 64, "requests in progress at once")
	flag.IntVar(&o.warmUp, "warm-up", 500, "requests before each measurement, after the users present open the app")
	flag.IntVar(&o.requests, "requests", 1500, "requests in each measurement, the same ones every time")
	flag.IntVar(&o.rounds, "rounds", 6, "measurements of each build")
	flag.StringVar(&o.output, "output", ".", "directory for one <name>.txt per build")
	flag.StringVar(&o.workload, "workload", "realistic", "small or realistic, as in internal/workload/settings.json")
	flag.Func("set", "change a setting of the workload, such as sockets=10000; may be repeated", func(assignment string) error {
		o.settings = append(o.settings, assignment)
		return nil
	})
	flag.BoolVar(&o.assumptions, "assumptions", false, "measure one build with each setting changed in turn")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: server-measurement [flags] <name>=<binary>...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 || o.assumptions && flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := compare(o, flag.Args()); err != nil {
		log.Fatal(err)
	}
}

// subject is a build with the workload it is measured under.
type subject struct {
	name, binary string
	workload     *workload.Workload
	tags         map[string]string // of the boards browsers hold, by path
	results      *os.File
	measurements []measurement
}

func (o options) subjects(arguments []string) ([]*subject, error) {
	settings, err := workload.Load(o.workload, o.settings...)
	if err != nil {
		return nil, err
	}
	common := workload.New(settings)
	var subjects []*subject
	for _, argument := range arguments {
		name, binary, ok := strings.Cut(argument, "=")
		if !ok {
			return nil, fmt.Errorf("%q is not <name>=<binary>", argument)
		}
		subjects = append(subjects, &subject{name: name, binary: binary, workload: common})
	}
	if !o.assumptions {
		return subjects, nil
	}
	variations, err := workload.Variations()
	if err != nil {
		return nil, err
	}
	for _, variation := range variations {
		settings, err := workload.Load(o.workload, append(slices.Clone(o.settings), variation)...)
		if err != nil {
			return nil, err
		}
		name, _, _ := strings.Cut(variation, "=")
		subjects = append(subjects, &subject{name: name, binary: subjects[0].binary, workload: workload.New(settings)})
	}
	return subjects, nil
}

func compare(o options, arguments []string) error {
	subjects, err := o.subjects(arguments)
	if err != nil {
		return err
	}
	users := 0
	for _, s := range subjects {
		if s.results, err = os.Create(filepath.Join(o.output, s.name+".txt")); err != nil {
			return err
		}
		defer s.results.Close()
		values, err := json.Marshal(s.workload.Settings)
		if err != nil {
			return err
		}
		fmt.Fprintf(s.results, "workload: %s\nsettings: %s\nload: %d connections, %d requests after %d\nUnit requests/s better=higher\n",
			strings.Join(append([]string{o.workload}, o.settings...), " "), values, o.connections, o.requests, o.warmUp)
		users = max(users, s.workload.Users)
	}

	aws, err := startStandIn(users)
	if err != nil {
		return err
	}
	defer aws.close()

	for _, s := range subjects {
		if err := s.readEntityTags(o, aws); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}

	expected := map[*workload.Workload][]string{}
	order := slices.Clone(subjects)
	for range o.rounds {
		for _, s := range order {
			result, answers, err := measureUndisturbed(o, aws, s)
			if err != nil {
				return fmt.Errorf("%s: %w", s.name, err)
			}
			if expected[s.workload] == nil {
				expected[s.workload] = answers
			}
			for i, answer := range answers {
				if want := expected[s.workload][i]; answer != want {
					return fmt.Errorf("%s answers differently: %s", s.name, difference(answer, want))
				}
			}
			s.measurements = append(s.measurements, result)
			fmt.Fprintf(s.results, "BenchmarkServer %d%s\n", o.requests, result)
			fmt.Printf("%-18s%s\n", s.name, result)
		}
		// Each goes first equally often.
		slices.Reverse(order)
	}
	if o.assumptions {
		fmt.Print("\n" + changes(subjects))
	}
	return nil
}

// readEntityTags runs the build once before the measurements, so that asking
// for the tags does not have the measured server serve those boards.
func (s *subject) readEntityTags(o options, aws *standIn) error {
	if s.workload.UnchangedShare == 0 {
		return nil
	}
	aws.reset(s.workload)
	api, err := startServer(s.binary, o.core, aws)
	if err != nil {
		return err
	}
	defer api.stop()
	s.tags, err = entityTags(o, newBrowsers(api.address, aws.tokens, nil), s.workload, o.warmUp+o.requests)
	return err
}

// difference shows where two answers part, as they may be megabytes long.
func difference(got, want string) string {
	at := 0
	for at < min(len(got), len(want)) && got[at] == want[at] {
		at++
	}
	excerpt := func(s string) string { return s[max(0, at-100):min(len(s), at+100)] }
	return fmt.Sprintf("at byte %d\n%s\nnot\n%s", at, excerpt(got), excerpt(want))
}

// changes is a Markdown table of each subject's medians, with their
// change from the first one's.
func changes(subjects []*subject) string {
	var table strings.Builder
	fmt.Fprint(&table, "| Setting changed |")
	for _, m := range subjects[0].measurements[0] {
		fmt.Fprintf(&table, " %s |", m.unit)
	}
	fmt.Fprintln(&table, "\n|---"+strings.Repeat("|---", len(subjects[0].measurements[0]))+"|")
	for i, s := range subjects {
		fmt.Fprintf(&table, "| %s |", s.name)
		for _, m := range subjects[0].measurements[0] {
			value, ok := median(s.measurements, m.unit)
			if !ok {
				fmt.Fprint(&table, " - |")
				continue
			}
			base, _ := median(subjects[0].measurements, m.unit)
			fmt.Fprintf(&table, " "+m.format, value)
			if i > 0 && base > 0 {
				fmt.Fprintf(&table, " (%+.0f%%)", 100*(value/base-1))
			}
			fmt.Fprint(&table, " |")
		}
		fmt.Fprintln(&table)
	}
	return table.String()
}

// median is false when the measurements do not have the figure, as some depend
// on a setting.
func median(measurements []measurement, unit string) (float64, bool) {
	var values []float64
	for _, m := range measurements {
		for _, metric := range m {
			if metric.unit == unit {
				values = append(values, metric.value)
			}
		}
	}
	if len(values) == 0 {
		return 0, false
	}
	slices.Sort(values)
	middle := len(values) / 2
	if len(values)%2 == 0 {
		return (values[middle-1] + values[middle]) / 2, true
	}
	return values[middle], true
}

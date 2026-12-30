// Command server-measurement compares builds of the API on this machine. Each
// build runs unmodified on one processor core with 2 GB of memory, as on the
// Benchmark's server, against a stand-in for DynamoDB and the user pool, while
// a load generator sends the Benchmark's workload as fast as it is answered.
// The builds take turns, and each one's results are written for benchstat.
//
// benchmark/compare_revisions.sh builds two revisions and runs it.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type options struct {
	core        int
	connections int
	warmUp      time.Duration
	duration    time.Duration
}

func main() {
	var o options
	flag.IntVar(&o.core, "core", 3, "processor core the API runs on; run this command on others")
	flag.IntVar(&o.connections, "connections", 64, "requests in progress at once")
	flag.DurationVar(&o.warmUp, "warm-up", time.Second, "load before each measurement")
	flag.DurationVar(&o.duration, "duration", 2*time.Second, "length of each measurement")
	rounds := flag.Int("rounds", 6, "measurements of each build")
	output := flag.String("output", ".", "directory for one <name>.txt per build")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: server-measurement [flags] <name>=<binary>...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := compare(o, *rounds, *output, flag.Args()); err != nil {
		log.Fatal(err)
	}
}

type build struct {
	name, binary string
	results      *os.File
}

func compare(o options, rounds int, output string, arguments []string) error {
	var builds []build
	for _, argument := range arguments {
		name, binary, ok := strings.Cut(argument, "=")
		if !ok {
			return fmt.Errorf("%q is not <name>=<binary>", argument)
		}
		results, err := os.Create(filepath.Join(output, name+".txt"))
		if err != nil {
			return err
		}
		defer results.Close()
		fmt.Fprintln(results, "Unit requests/s better=higher")
		builds = append(builds, build{name, binary, results})
	}

	aws, err := startStandIn()
	if err != nil {
		return err
	}
	defer aws.close()

	var expected []string
	for range rounds {
		for _, b := range builds {
			result, answers, err := measure(o, aws, b.binary)
			if err != nil {
				return fmt.Errorf("%s: %w", b.name, err)
			}
			if expected == nil {
				expected = answers
			}
			for i := range answers {
				if answers[i] != expected[i] {
					return fmt.Errorf("%s answers differently:\n%s\nnot\n%s", b.name, answers[i], expected[i])
				}
			}
			fmt.Fprintln(b.results, result)
			fmt.Printf("%-12s %s\n", b.name, strings.TrimPrefix(result, "BenchmarkServer "))
		}
		// Each build goes first equally often.
		slices.Reverse(builds)
	}
	return nil
}

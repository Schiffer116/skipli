// Command benchmark-report writes the Markdown report of one Benchmark (see
// GLOSSARY.md) from the files benchmark/run_benchmark.sh collected.
package main

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// A Concurrent User sends 63 requests in a session of 600 seconds
// (benchmark/workload.js).
const secondsPerRequest = 600.0 / 63

// Above this the load generator, not the server, may have set the limit.
const loadGeneratorLimit = 80.0

// Step is one request rate held for a while, a line of steps.jsonl.
type Step struct {
	Run         int     `json:"run"`
	Rate        int     `json:"rate"`
	Requests    float64 `json:"requests"`
	Unsent      float64 `json:"unsent"`
	FailedShare float64 `json:"failed_share"`
	P50         float64 `json:"p50"`
	P95         float64 `json:"p95"`
	P99         float64 `json:"p99"`
	Started     int64   `json:"started"`
	Ended       int64   `json:"ended"`
	Passed      bool    `json:"passed"`
}

type Environment struct {
	Commit             string  `json:"commit"`
	Region             string  `json:"region"`
	Server             string  `json:"server"`
	LoadGenerator      string  `json:"load_generator"`
	ReadUnits          float64 `json:"read_units"`
	WriteUnits         float64 `json:"write_units"`
	Throttles          float64 `json:"throttles"`
	LambdaMilliseconds float64 `json:"lambda_milliseconds"`
	LambdaInvocations  float64 `json:"lambda_invocations"`
	LambdaGigabytes    float64 `json:"lambda_gigabytes"`
}

type Prices struct {
	Region                 string             `json:"region"`
	Retrieved              string             `json:"retrieved"`
	InstanceHour           map[string]float64 `json:"instance_hour"`
	MillionReadUnits       float64            `json:"million_read_units"`
	MillionWriteUnits      float64            `json:"million_write_units"`
	MillionLambdaRequests  float64            `json:"million_lambda_requests"`
	LambdaGigabyteSecond   float64            `json:"lambda_gigabyte_second"`
	MillionHTTPAPIRequests float64            `json:"million_http_api_requests"`
}

// Sample is one line of a utilization file.
type Sample struct {
	Time              int64
	Processor, Memory float64
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 3 {
		log.Fatal("usage: benchmark-report <results directory> <prices file>")
	}
	if err := run(os.Args[1], os.Args[2], os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func run(directory, pricesFile string, out io.Writer) error {
	steps, err := readSteps(filepath.Join(directory, "steps.jsonl"))
	if err != nil {
		return err
	}
	var environment Environment
	if err := readJSON(filepath.Join(directory, "environment.json"), &environment); err != nil {
		return err
	}
	var prices Prices
	if err := readJSON(pricesFile, &prices); err != nil {
		return err
	}
	server, err := readSamples(filepath.Join(directory, "server_utilization.csv"))
	if err != nil {
		return err
	}
	loadGenerator, err := readSamples(filepath.Join(directory, "load_generator_utilization.csv"))
	if err != nil {
		return err
	}
	return write(out, steps, environment, prices, server, loadGenerator)
}

func readJSON(file string, into any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

func readSteps(file string) ([]Step, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var steps []Step
	for lines := bufio.NewScanner(f); lines.Scan(); {
		var step Step
		if err := json.Unmarshal(lines.Bytes(), &step); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		steps = append(steps, step)
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("%s has no steps", file)
	}
	return steps, nil
}

func readSamples(file string) ([]Sample, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	var samples []Sample
	for _, row := range rows[min(1, len(rows)):] {
		time, errTime := strconv.ParseInt(row[0], 10, 64)
		processor, errProcessor := strconv.ParseFloat(row[1], 64)
		memory, errMemory := strconv.ParseFloat(row[2], 64)
		if errTime != nil || errProcessor != nil || errMemory != nil {
			return nil, fmt.Errorf("%s: malformed line %v", file, row)
		}
		samples = append(samples, Sample{time, processor, memory})
	}
	return samples, nil
}

// during averages the samples taken in a step. ok is false without any.
func during(samples []Sample, step Step) (processor, memory float64, ok bool) {
	n := 0.0
	for _, s := range samples {
		if s.Time >= step.Started && s.Time <= step.Ended {
			processor += s.Processor
			memory += s.Memory
			n++
		}
	}
	if n == 0 {
		return 0, 0, false
	}
	return processor / n, memory / n, true
}

// capacities is the highest rate each run sustained, in run order.
func capacities(steps []Step) []int {
	var runs []int
	for _, step := range steps {
		for len(runs) < step.Run {
			runs = append(runs, 0)
		}
		if step.Passed {
			runs[step.Run-1] = max(runs[step.Run-1], step.Rate)
		}
	}
	return runs
}

func median(values []int) int {
	sorted := slices.Sorted(slices.Values(values))
	return sorted[(len(sorted)-1)/2]
}

// serverCost is the server's cost of a million requests at a steady rate.
func serverCost(hour, rate float64) float64 { return hour / (rate * 3600) * 1e6 }

func write(out io.Writer, steps []Step, environment Environment, prices Prices, server, loadGenerator []Sample) error {
	hour, ok := prices.InstanceHour[environment.Server]
	if !ok {
		return fmt.Errorf("no price for %s; add it to the prices file", environment.Server)
	}
	if environment.Region != prices.Region {
		return fmt.Errorf("the prices are for %s, not %s", prices.Region, environment.Region)
	}
	runs := capacities(steps)
	capacity := median(runs)

	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	p("# Benchmark of one %s", environment.Server)
	p("")
	p("Commit %s, %s. Load from one %s in the same availability zone.", environment.Commit, environment.Region, environment.LoadGenerator)
	p("")

	var warnings []string
	if capacity == 0 {
		warnings = append(warnings, "The server did not sustain even the lowest rate, so there is no Capacity or cost to report.")
	}
	highest := map[int]bool{}
	for _, step := range steps {
		highest[step.Run] = highest[step.Run] || !step.Passed
		if processor, _, ok := during(loadGenerator, step); ok && processor > loadGeneratorLimit {
			warnings = append(warnings, fmt.Sprintf("**Invalid**: the load generator was at %.0f%% processor in run %d at %d requests per second, so it may have set the limit.", processor, step.Run, step.Rate))
		}
	}
	for run := 1; run <= len(runs); run++ {
		if !highest[run] {
			warnings = append(warnings, fmt.Sprintf("Run %d never failed, so its Capacity is at least the highest rate tried.", run))
		}
	}
	if environment.Throttles > 0 {
		warnings = append(warnings, fmt.Sprintf("DynamoDB throttled %.0f times, so the table may have set the limit.", environment.Throttles))
	}
	for _, warning := range warnings {
		p("> %s", warning)
		p(">")
	}

	if capacity > 0 {
		var each []string
		for _, run := range runs {
			each = append(each, strconv.Itoa(run))
		}
		p("## Capacity")
		p("")
		p("**%d requests per second, about %.0f Concurrent Users** (median of %s).", capacity, float64(capacity)*secondsPerRequest, strings.Join(each, ", "))
		p("")
		p("## Cost of a million requests")
		p("")
		p("| | US dollars |")
		p("|---|---|")
		p("| Server, fully used | %.4f |", serverCost(hour, float64(capacity)))
		p("| Server, at 10%% of Capacity | %.4f |", serverCost(hour, float64(capacity)/10))

		requests := 0.0
		for _, step := range steps {
			requests += step.Requests
		}
		database := (environment.ReadUnits*prices.MillionReadUnits + environment.WriteUnits*prices.MillionWriteUnits) / requests
		p("| DynamoDB, on either deployment | %.4f |", database)
		if environment.LambdaInvocations > 0 {
			milliseconds := environment.LambdaMilliseconds / environment.LambdaInvocations
			lambda := prices.MillionLambdaRequests + prices.MillionHTTPAPIRequests +
				milliseconds/1000*environment.LambdaGigabytes*prices.LambdaGigabyteSecond*1e6
			p("| Lambda and API Gateway, **estimated** | %.4f |", lambda)
			p("")
			p("The Lambda figure is not measured here: it assumes the average of %.0f ms per call in Development over the last 60 days, live updates included. By that estimate the server is cheaper above %.1f requests per second on average.",
				milliseconds, hour/3600*1e6/lambda)
		} else {
			p("")
			p("There is no Lambda estimate: Development has no calls in the last 60 days.")
		}
		p("")
		p("Prices are on-demand, retrieved %s, without the free tier, disk, public address or data transfer.", prices.Retrieved)
		p("")
	}

	p("## Steps")
	p("")
	p("| Run | Requests/s | p50 ms | p95 ms | p99 ms | Failed | Unsent | Server processor | Server memory | Load generator processor | Result |")
	p("|---|---|---|---|---|---|---|---|---|---|---|")
	for _, step := range steps {
		result := "fail"
		if step.Passed {
			result = "pass"
		}
		serverProcessor, serverMemory := "-", "-"
		if processor, memory, ok := during(server, step); ok {
			serverProcessor, serverMemory = fmt.Sprintf("%.0f%%", processor), fmt.Sprintf("%.0f%%", memory)
		}
		loadProcessor := "-"
		if processor, _, ok := during(loadGenerator, step); ok {
			loadProcessor = fmt.Sprintf("%.0f%%", processor)
		}
		p("| %d | %d | %.0f | %.0f | %.0f | %.2f%% | %.0f | %s | %s | %s | %s |", step.Run, step.Rate, step.P50, step.P95, step.P99,
			step.FailedShare*100, step.Unsent, serverProcessor, serverMemory, loadProcessor, result)
	}
	p("")
	p("A step passes with at most 1%% of requests failed, at most 1%% unsent, p95 under 300 ms and p99 under 1 second. Requests go over plain HTTP inside the network, so the cost of HTTPS is not included, and live updates are not exercised.")
	return nil
}

package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// A Concurrent User sends 63 requests in a session of 600 seconds
// (benchmark/workload.js).
const secondsPerRequest = 600.0 / 63

// Above this the load generator, not the servers, may have set the limit.
const loadGeneratorLimit = 80.0

// Use is a machine's utilization during a step, in percent.
type Use struct{ Processor, HighestProcessor, Memory float64 }

// during sums up the samples taken in a step. ok is false without any.
func during(samples []Sample, step Step) (use Use, ok bool) {
	n := 0.0
	for _, s := range samples {
		// A sample is of the five seconds before it.
		if s.Time >= step.Started+5 && s.Time <= step.Ended {
			use.Processor += s.Processor
			use.HighestProcessor = max(use.HighestProcessor, s.Processor)
			use.Memory += s.Memory
			n++
		}
	}
	if n == 0 {
		return Use{}, false
	}
	use.Processor /= n
	use.Memory /= n
	return use, true
}

// Fleet is what was measured with one server count.
type Fleet struct {
	Servers int
	// Runs has the highest rate each run sustained, in run order.
	Runs []int
	// Unlimited are the runs in which no step failed.
	Unlimited []int
	Steps     []Step
}

func (f Fleet) capacity() int {
	sorted := slices.Sorted(slices.Values(f.Runs))
	return sorted[(len(sorted)-1)/2]
}

// boundary is the step with the highest rate that passed and the one with the
// lowest that failed.
func (f Fleet) boundary() []Step {
	var passed, failed *Step
	for i, step := range f.Steps {
		if step.Passed && (passed == nil || step.Rate > passed.Rate) {
			passed = &f.Steps[i]
		}
		if !step.Passed && (failed == nil || step.Rate < failed.Rate) {
			failed = &f.Steps[i]
		}
	}
	var steps []Step
	for _, step := range []*Step{passed, failed} {
		if step != nil {
			steps = append(steps, *step)
		}
	}
	return steps
}

// fleets sorts the steps by server count.
func fleets(steps []Step) []Fleet {
	var all []Fleet
	for _, step := range steps {
		i := slices.IndexFunc(all, func(f Fleet) bool { return f.Servers == step.Servers })
		if i < 0 {
			i = len(all)
			all = append(all, Fleet{Servers: step.Servers})
		}
		all[i].Steps = append(all[i].Steps, step)
	}
	slices.SortFunc(all, func(a, b Fleet) int { return a.Servers - b.Servers })
	for i := range all {
		failed := map[int]bool{}
		for _, step := range all[i].Steps {
			for len(all[i].Runs) < step.Run {
				all[i].Runs = append(all[i].Runs, 0)
			}
			if step.Passed {
				all[i].Runs[step.Run-1] = max(all[i].Runs[step.Run-1], step.Rate)
			} else {
				failed[step.Run] = true
			}
		}
		for run := 1; run <= len(all[i].Runs); run++ {
			if !failed[run] {
				all[i].Unlimited = append(all[i].Unlimited, run)
			}
		}
	}
	return all
}

// millionCost is what machines cost for a million requests at a steady rate.
func millionCost(hour, rate float64) float64 { return hour / (rate * 3600) * 1e6 }

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

// result is a step's, which counts for nothing once a server was lost.
func (w writer) result(step Step) string {
	if len(w.Environment.LostServers) > 0 {
		return "invalid"
	}
	if step.Passed {
		return "pass"
	}
	return "fail"
}

type writer struct {
	Results
	prices Prices
	out    io.Writer
}

func (w writer) p(format string, args ...any) { fmt.Fprintf(w.out, format+"\n", args...) }

func writeReport(out io.Writer, results Results, prices Prices) error {
	if err := prices.check(results.Settings); err != nil {
		return err
	}
	w := writer{results, prices, out}
	s := w.Settings
	counts := make([]string, len(s.ServerCounts))
	for i, count := range s.ServerCounts {
		counts[i] = strconv.Itoa(count)
	}
	machine := "server"
	if largest(s.ServerCounts) > 1 {
		machine = "servers"
	}
	w.p("# Benchmark of %s %s %s", strings.Join(counts, ", "), s.ServerInstanceType, machine)
	w.p("")
	w.p("Commit %s, %s. The servers are %s. Load from one %s in the same availability zone, which sends the requests to the servers in turn: there is no load balancer, so its delay and cost are not included.",
		w.Environment.Commit, s.Region, map[string]string{"spot": "Spot", "on-demand": "On-Demand"}[s.ServerPurchaseOption], s.LoadGeneratorType)
	w.p("")

	all := fleets(w.Steps)
	for _, warning := range w.warnings(all) {
		w.p("> %s", warning)
		w.p(">")
	}
	if len(w.Environment.LostServers) == 0 {
		if s.RequestRate == nil {
			w.capacity(all)
		} else {
			w.heldRate()
		}
		w.cost(all)
	}
	if len(w.Steps) > 0 {
		w.steps()
		if err := w.utilization(all); err != nil {
			return err
		}
		return w.functions()
	}
	return nil
}

func (w writer) warnings(all []Fleet) []string {
	var warnings []string
	add := func(format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) }
	e := w.Environment
	if len(e.LostServers) > 0 {
		add("**Invalid**: %s did not run until the end (%s), so nothing below is a result. AWS may reclaim a Spot server at any time; run the Benchmark again.",
			plural(len(e.LostServers), "server"), strings.Join(e.LostServers, ", "))
	}
	for _, step := range w.Steps {
		if use, ok := during(w.LoadGenerator, step); ok && use.Processor > loadGeneratorLimit {
			add("**Invalid**: the load generator was at %.0f%% processor with %s at %d requests per second (run %d), so it may have set the limit.", use.Processor, plural(step.Servers, "server"), step.Rate, step.Run)
		}
	}
	if w.Settings.RequestRate == nil {
		for _, fleet := range all {
			if fleet.capacity() == 0 {
				add("%s did not sustain even the lowest rate, so there is no Capacity to report.", plural(fleet.Servers, "server"))
			}
			for _, run := range fleet.Unlimited {
				add("Run %d with %s never failed, so the Capacity is at least the highest rate tried.", run, plural(fleet.Servers, "server"))
			}
		}
	}
	if e.ReadThrottles+e.WriteThrottles > 0 {
		add("**DynamoDB throttled** %.0f reads and %.0f writes, so the table may have set the limit. Its maximum is %d read and %d write units per second, and a new table serves %d and %d at once unless warmed.",
			e.ReadThrottles, e.WriteThrottles, w.Settings.TableMaximumReadUnits, w.Settings.TableMaximumWrites, newTableReadUnits, newTableWriteUnits)
	}
	for i, samples := range w.Servers {
		if samples == nil && len(e.LostServers) == 0 {
			add("The utilization of server %d could not be collected.", i+1)
		}
	}
	return warnings
}

func (w writer) capacity(all []Fleet) {
	w.p("## Capacity")
	w.p("")
	w.p("| Servers | Requests/s | Requests/s per server | Per server, compared with %s | Concurrent Users | Each run |", plural(all[0].Servers, "server"))
	w.p("|---|---|---|---|---|---|")
	first := float64(all[0].capacity()) / float64(all[0].Servers)
	for _, fleet := range all {
		var runs []string
		for _, run := range fleet.Runs {
			runs = append(runs, strconv.Itoa(run))
		}
		capacity := float64(fleet.capacity())
		each, compared := capacity/float64(fleet.Servers), "-"
		if first > 0 {
			compared = fmt.Sprintf("%.0f%%", 100*each/first)
		}
		w.p("| %d | **%.0f** | %.0f | %s | %.0f | %s |", fleet.Servers, capacity, each, compared, capacity*secondsPerRequest, strings.Join(runs, ", "))
	}
	w.p("")
	w.p("At 100%% Capacity grows evenly with the number of servers. With more than one run, the Capacity is their median.")
	w.p("")
}

func (w writer) heldRate() {
	w.p("## Result")
	w.p("")
	w.p("| Servers | Requests/s asked | Requests/s sent | Sent per server | Held for | Result |")
	w.p("|---|---|---|---|---|---|")
	for _, step := range w.Steps {
		sent := step.Requests / float64(step.Seconds)
		w.p("| %d | %d | %.0f | %.0f | %d s | **%s** |", step.Servers, step.Rate, sent, sent/float64(step.Servers), step.Seconds, w.result(step))
	}
	w.p("")
}

// cost is of the largest fleet that sustained a rate.
func (w writer) cost(all []Fleet) {
	var fleet *Fleet
	for i := range all {
		if all[i].capacity() > 0 {
			fleet = &all[i]
		}
	}
	if fleet == nil {
		return
	}
	hour, capacity := w.prices.InstanceHour[w.Settings.ServerInstanceType], float64(fleet.capacity())
	fleetHour := hour * float64(fleet.Servers)
	// The table's units are those of the warm-ups too.
	requests := 0.0
	for _, step := range slices.Concat(w.WarmUps, w.Steps) {
		requests += step.Requests
	}
	e := w.Environment
	w.p("## Cost of a million requests")
	w.p("")
	w.p("| | US dollars |")
	w.p("|---|---|")
	w.p("| %s at %.0f requests/s | %.4f |", plural(fleet.Servers, "server"), capacity, millionCost(fleetHour, capacity))
	w.p("| %s at a tenth of that | %.4f |", plural(fleet.Servers, "server"), millionCost(fleetHour, capacity/10))
	w.p("| DynamoDB, on either deployment | %.4f |", (e.ReadUnits*w.prices.MillionReadUnits+e.WriteUnits*w.prices.MillionWriteUnits)/requests)
	if e.LambdaInvocations > 0 {
		milliseconds := e.LambdaMilliseconds / e.LambdaInvocations
		lambda := w.prices.MillionLambdaRequests + w.prices.MillionHTTPAPIRequests +
			milliseconds/1000*e.LambdaGigabytes*w.prices.LambdaGigabyteSecond*1e6
		w.p("| Lambda and API Gateway, **estimated** | %.4f |", lambda)
		w.p("")
		w.p("The Lambda figure is not measured here: it assumes the average of %.0f ms per call in Development over the last 60 days, live updates included. By that estimate one server is cheaper above %.1f requests per second on average.",
			milliseconds, hour/3600*1e6/lambda)
	} else {
		w.p("")
		w.p("There is no Lambda estimate: Development has no calls in the last 60 days.")
	}
	w.p("")
	w.p("Prices are On-Demand, for Spot servers too, retrieved %s, without the free tier, disk, public address, data transfer or a load balancer.", w.prices.Retrieved)
	w.p("")
}

func (w writer) steps() {
	w.p("## Steps")
	w.p("")
	w.p("| Servers | Run | Requests/s | p50 ms | p95 ms | p99 ms | Failed | Unsent | Boards unchanged | Received per request | Servers' processor | Load generator processor | Result |")
	w.p("|---|---|---|---|---|---|---|---|---|---|---|---|---|")
	for _, step := range w.Steps {
		loadProcessor := "-"
		if use, ok := during(w.LoadGenerator, step); ok {
			loadProcessor = fmt.Sprintf("%.0f%%", use.Processor)
		}
		notModified, received := "-", "-"
		if step.NotModifiedShare != nil {
			notModified = fmt.Sprintf("%.1f%%", *step.NotModifiedShare*100)
		}
		if step.ReceivedBytes != nil && step.Requests > 0 {
			received = fmt.Sprintf("%.2f KB", *step.ReceivedBytes/step.Requests/1000)
		}
		w.p("| %d | %d | %d | %.0f | %.0f | %.0f | %.2f%% | %.0f | %s | %s | %s | %s | %s |", step.Servers, step.Run, step.Rate, step.P50, step.P95, step.P99,
			step.FailedShare*100, step.Unsent, notModified, received, w.processors(step), loadProcessor, w.result(step))
	}
	w.p("")
	w.p("A step passes with at most 1%% of requests failed, at most 1%% unsent, p95 under 500 ms and p99 under 1 second. Requests go over plain HTTP inside the network, so the cost of HTTPS is not included, and live updates are not exercised.")
	w.p("")
	if w.Settings.UnchangedShare != nil {
		w.p("Boards unchanged is the share of board opens answered with 304, so without the board. The Benchmark assumes that %.0f%% are by a browser that holds the board as it is (`unchangedShare` in `api/internal/workload/settings.json`).", *w.Settings.UnchangedShare*100)
		w.p("")
	}
}

// processors is the mean processor utilization of a step's servers, and its
// range over them when there are several.
func (w writer) processors(step Step) string {
	var means []float64
	sum := 0.0
	for _, samples := range w.Servers[:min(step.Servers, len(w.Servers))] {
		if use, ok := during(samples, step); ok {
			means = append(means, use.Processor)
			sum += use.Processor
		}
	}
	switch len(means) {
	case 0:
		return "-"
	case 1:
		return fmt.Sprintf("%.0f%%", sum)
	}
	return fmt.Sprintf("%.0f%% (%.0f-%.0f%%)", sum/float64(len(means)), slices.Min(means), slices.Max(means))
}

func (w writer) utilization(all []Fleet) error {
	w.p("## Utilization per server")
	w.p("")
	w.p("In the highest step that passed and the lowest that failed, for each number of servers.")
	w.p("")
	w.p("| Servers | Requests/s | Result | Server | Processor, mean | Processor, highest | Memory | Goroutines, mean | Goroutines, highest |")
	w.p("|---|---|---|---|---|---|---|---|---|")
	for _, fleet := range all {
		for _, step := range fleet.boundary() {
			for server := 1; server <= step.Servers; server++ {
				processor, highest, memory := "-", "-", "-"
				if server <= len(w.Servers) {
					if use, ok := during(w.Servers[server-1], step); ok {
						processor, highest, memory = fmt.Sprintf("%.0f%%", use.Processor), fmt.Sprintf("%.0f%%", use.HighestProcessor), fmt.Sprintf("%.0f%%", use.Memory)
					}
				}
				mean, most := "-", "-"
				count, highestCount, ok, err := goroutines(w.Profiles, step, server)
				if err != nil {
					return err
				}
				if ok {
					mean, most = fmt.Sprintf("%.0f", count), fmt.Sprintf("%.0f", highestCount)
				}
				w.p("| %d | %d | %s | %d | %s | %s | %s | %s | %s |", step.Servers, step.Rate, w.result(step), server, processor, highest, memory, mean, most)
			}
		}
	}
	w.p("")
	return nil
}

func (w writer) functions() error {
	w.p("## Top functions")
	w.p("")
	if w.Settings.ProfileSeconds == 0 {
		w.p("Profiling was off.")
		return nil
	}
	w.p("From the profiles of the last %d seconds of each step, of all its servers together. The files are `profiles/<step>/server-<number>-<kind>.pprof` beside this report; open one with `go tool pprof -http=: <file>`.", w.Settings.ProfileSeconds)
	for _, step := range w.Steps {
		w.p("")
		w.p("### %s at %d requests/s, run %d: %s", plural(step.Servers, "server"), step.Rate, step.Run, w.result(step))
		w.p("")
		w.p("`%s`", step.Name)
		found := false
		for _, summary := range summaries {
			table, saved, err := topFunctions(w.Profiles, step, summary.kind, summary.options)
			if err != nil {
				return err
			}
			if !saved {
				continue
			}
			found = true
			w.p("")
			w.p("%s:", summary.title)
			w.p("")
			w.p("```")
			w.p("%s", table)
			w.p("```")
		}
		if !found {
			w.p("")
			w.p("No profiles were saved.")
		}
	}
	return nil
}

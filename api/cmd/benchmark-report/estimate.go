package main

import (
	"fmt"
	"io"
)

// What a request takes from the table: figures of the DynamoDB stand-in
// (benchmark/optimization_log.md). For the API of 28 December 2026 the stand-in
// gave 3.04 and 0.19, which agrees with that day's run on AWS to within 1% once
// its warm-up is counted. AWS has not yet confirmed the 2.65 of the API since.
const (
	readUnitsPerRequest  = 2.65
	writeUnitsPerRequest = 0.19
)

// expectedServerRate is what one c7g.medium is assumed to sustain: the 650
// measured on 28 December 2026 (benchmark/capacity_report.md), times the gains
// since then on one core of a laptop, 754/568 and 806/744
// (benchmark/optimization_log.md). No run on AWS has confirmed it.
const expectedServerRate = 935

// Every new on-demand table serves this many units per second at once. More
// must be warmed, or is reached only as the load grows.
const (
	newTableReadUnits  = 12000
	newTableWriteUnits = 4000
)

// The course of benchmark/run_load_steps.sh.
const (
	firstRate   = 200
	refinements = 3
	stepSeconds = 60
	// Signing the users in before a step, and the pause after it.
	betweenSteps = 35
)

// The rest of a Benchmark, in seconds.
const (
	// With the pause between seeding and the first warm-up.
	preparation = 390
	collection  = 300
	destruction = 240
	// Each machine shuts itself down two hours after it starts.
	longestBenchmark = 110 * 60
)

// hold is a rate and how long it is held.
type hold struct{ rate, seconds int }

// expectedLoad is every rate the Benchmark is expected to send, with the
// servers scaling evenly.
func expectedLoad(s Settings) []hold {
	if s.RequestRate != nil {
		return []hold{{*s.RequestRate / 2, stepSeconds}, {*s.RequestRate, s.HoldSeconds}}
	}
	var load []hold
	for _, count := range s.ServerCounts {
		capacity, passed, rate := expectedServerRate*count, 0, firstRate*count
		load = append(load, hold{rate, stepSeconds})
		for ; rate <= capacity; rate *= 2 {
			load = append(load, hold{rate, stepSeconds})
			passed = rate
		}
		load = append(load, hold{rate, stepSeconds})
		failed := rate
		for range refinements {
			rate = (passed + failed) / 2
			load = append(load, hold{rate, stepSeconds})
			if rate <= capacity {
				passed = rate
			} else {
				failed = rate
			}
		}
	}
	return load
}

// writeEstimate writes what the Benchmark is expected to cost. It returns an
// error for one that the machines would not live to finish.
func writeEstimate(out io.Writer, s Settings, prices Prices) error {
	if err := prices.check(s); err != nil {
		return err
	}
	requests, highest, loadSeconds, seconds := 0.0, 0, 0, preparation+collection
	for _, h := range expectedLoad(s) {
		requests += float64(h.rate * h.seconds)
		highest = max(highest, h.rate)
		loadSeconds += h.seconds
		seconds += h.seconds + betweenSteps
	}
	if seconds > longestBenchmark {
		return fmt.Errorf("this would take about %d minutes, but every machine shuts itself down after two hours: measure fewer server counts at once", seconds/60)
	}
	hours := float64(seconds+destruction) / 3600
	servers := largest(s.ServerCounts)

	serverCost := float64(servers) * hours * prices.InstanceHour[s.ServerInstanceType]
	loadGeneratorCost := hours * prices.InstanceHour[s.LoadGeneratorType]
	addressCost := float64(servers+1) * hours * prices.PublicAddressHour
	reads, writes := requests*readUnitsPerRequest, requests*writeUnitsPerRequest
	tableCost := (reads*prices.MillionReadUnits + writes*prices.MillionWriteUnits) / 1e6
	highestTableCost := float64(loadSeconds) / 1e6 *
		(float64(s.TableMaximumReadUnits)*prices.MillionReadUnits + float64(s.TableMaximumWrites)*prices.MillionWriteUnits)
	warmReads, warmWrites := newTableReadUnits, newTableWriteUnits
	if s.TableWarmReadUnits != nil {
		warmReads = *s.TableWarmReadUnits
	}
	if s.TableWarmWriteUnits != nil {
		warmWrites = *s.TableWarmWriteUnits
	}
	warmCost := float64(warmReads-newTableReadUnits)*prices.ProvisionedReadUnitHour +
		float64(warmWrites-newTableWriteUnits)*prices.ProvisionedWriteUnitHour

	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	p("Expected cost of this Benchmark, in US dollars, for about %d minutes:", (seconds+destruction)/60)
	p("  %6.2f  %d %s, %s", serverCost, servers, s.ServerInstanceType, s.ServerPurchaseOption)
	if s.ServerPurchaseOption == "spot" {
		p("          (at the On-Demand price, which Spot does not exceed)")
	}
	p("  %6.2f  1 %s, on-demand, for the load", loadGeneratorCost, s.LoadGeneratorType)
	p("  %6.2f  %d public addresses", addressCost, servers+1)
	p("  %6.2f  DynamoDB, %.1f million requests at %.2f read and %.2f write units each", tableCost, requests/1e6, readUnitsPerRequest, writeUnitsPerRequest)
	if warmCost > 0 {
		p("  %6.2f  DynamoDB, warm throughput of %d read and %d write units per second", warmCost, warmReads, warmWrites)
	}
	p("  %6.2f  in total", serverCost+loadGeneratorCost+addressCost+tableCost+warmCost)
	if s.RequestRate == nil {
		p("This assumes %d requests per second from each server, which no run on AWS has confirmed.", expectedServerRate)
	}
	p("The units per request are an estimate, from measurements on a laptop.")
	p("DynamoDB's requests cost at most %.2f, if the table serves its maximum throughput during the whole load.", highestTableCost)

	neededReads, neededWrites := float64(highest)*readUnitsPerRequest, float64(highest)*writeUnitsPerRequest
	if neededReads > float64(s.TableMaximumReadUnits) || neededWrites > float64(s.TableMaximumWrites) {
		p("WARNING: %d requests per second need about %.0f read and %.0f write units per second, more than the table's maximum of %d and %d.",
			highest, neededReads, neededWrites, s.TableMaximumReadUnits, s.TableMaximumWrites)
	} else if served := min(float64(warmReads)/readUnitsPerRequest, float64(warmWrites)/writeUnitsPerRequest); float64(highest) > served {
		p("WARNING: %d requests per second need about %.0f read and %.0f write units per second, but the new table serves %d and %d at once: about %.0f requests per second, or %.0f for each of %s. Above that the table may set the limit, not the servers. Set table_warm_read_units or table_warm_write_units.",
			highest, neededReads, neededWrites, warmReads, warmWrites, served, served/float64(servers), plural(servers, "server"))
	}
	return nil
}

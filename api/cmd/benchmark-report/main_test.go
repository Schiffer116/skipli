package main

import (
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
)

var testPrices = Prices{
	Region: "r", InstanceHour: map[string]float64{"small": 0.036, "large": 0.36},
	PublicAddressHour: 0.01, MillionReadUnits: 0.1, MillionWriteUnits: 0.5,
	ProvisionedReadUnitHour: 0.0001, ProvisionedWriteUnitHour: 0.001,
	MillionLambdaRequests: 0.2, LambdaGigabyteSecond: 0.00001, MillionHTTPAPIRequests: 1,
}

func settings(counts ...int) Settings {
	return Settings{
		Region: "r", ServerCounts: counts, ServerInstanceType: "small", ServerPurchaseOption: "on-demand",
		LoadGeneratorType: "large", HoldSeconds: 300, TableMaximumReadUnits: 40000, TableMaximumWrites: 3000,
	}
}

func reportOf(t *testing.T, results Results) string {
	t.Helper()
	var out strings.Builder
	if err := writeReport(&out, results, testPrices); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func expect(t *testing.T, got string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

func refuse(t *testing.T, got string, unwanted ...string) {
	t.Helper()
	for _, text := range unwanted {
		if strings.Contains(got, text) {
			t.Errorf("has %q:\n%s", text, got)
		}
	}
}

func TestReportsCapacityPerServerForEachCount(t *testing.T) {
	got := reportOf(t, Results{
		Settings: settings(1, 2, 4),
		Steps: []Step{
			{Run: 1, Servers: 1, Rate: 100, Requests: 500, Passed: true}, {Run: 1, Servers: 1, Rate: 200, Requests: 500},
			{Run: 2, Servers: 1, Rate: 400, Passed: true}, {Run: 2, Servers: 1, Rate: 800},
			{Run: 3, Servers: 1, Rate: 200, Passed: true}, {Run: 3, Servers: 1, Rate: 400},
			{Run: 1, Servers: 2, Rate: 400, Passed: true}, {Run: 1, Servers: 2, Rate: 800},
			{Run: 1, Servers: 4, Rate: 600, Passed: true}, {Run: 1, Servers: 4, Rate: 800},
		},
		WarmUps: []Step{{Servers: 1, Rate: 100, Requests: 300}, {Servers: 2, Rate: 200, Requests: 700}},
		Environment: Environment{
			ReadUnits: 6000, WriteUnits: 2000,
			LambdaMilliseconds: 2000, LambdaInvocations: 100, LambdaGigabytes: 0.5,
		},
		Servers: [][]Sample{{}, {}, {}, {}},
	})
	expect(t, got,
		"# Benchmark of 1, 2, 4 small servers",
		"there is no load balancer",
		"| 1 | **200** | 200 | 100% | 1905 | 100, 400, 200 |",
		"| 2 | **400** | 200 | 100% | 3810 | 400 |",
		"| 4 | **600** | 150 | 75% | 5714 | 600 |",
		"| 4 servers at 600 requests/s | 0.0667 |",
		"| 4 servers at a tenth of that | 0.6667 |",
		// (6000 x 0.1 + 2000 x 0.5) / 2000 requests, warm-ups included
		"| DynamoDB, on either deployment | 0.8000 |",
		// 0.2 + 1 + 0.02 s x 0.5 GB x 0.00001 x 1e6
		"estimated** | 1.3000 |",
		"one server is cheaper above 7.7 requests per second",
		"p95 under 500 ms",
	)
	refuse(t, got, "Invalid", "never failed", "throttled", "could not be collected")
}

func TestReportsAHeldRate(t *testing.T) {
	s := settings(2)
	rate := 1000
	s.RequestRate = &rate
	step := Step{Run: 1, Servers: 2, Rate: 1000, Seconds: 300, Requests: 297000, Passed: true}
	got := reportOf(t, Results{Settings: s, Steps: []Step{step}, Servers: [][]Sample{{}, {}}})
	expect(t, got, "| 2 | 1000 | 990 | 495 | 300 s | **pass** |")
	refuse(t, got, "## Capacity", "never failed")

	step.Passed = false
	got = reportOf(t, Results{Settings: s, Steps: []Step{step}, Servers: [][]Sample{{}, {}}})
	expect(t, got, "| 300 s | **fail** |")
	refuse(t, got, "## Cost")
}

func TestReportsBoardsFoundUnchanged(t *testing.T) {
	assumed, share, received := 0.8, 0.791, 250000.0
	s := settings(1)
	s.UnchangedShare = &assumed
	step := Step{Run: 1, Servers: 1, Rate: 100, Requests: 100, Passed: true, NotModifiedShare: &share, ReceivedBytes: &received}
	expect(t, reportOf(t, Results{Settings: s, Steps: []Step{step}}),
		"| 0.00% | 0 | 79.1% | 2.50 KB |", "assumes that 80% are by a browser")

	// The results of older Benchmarks say nothing of it.
	step.NotModifiedShare, step.ReceivedBytes = nil, nil
	got := reportOf(t, Results{Settings: settings(1), Steps: []Step{step}})
	expect(t, got, "| 0.00% | 0 | - | - |")
	refuse(t, got, "assumes that")
}

func TestReportsUtilizationOfEachServer(t *testing.T) {
	step := Step{Name: "step-01", Run: 1, Servers: 2, Rate: 100, Requests: 1, Passed: true, Started: 100, Ended: 160}
	directory := t.TempDir()
	if err := os.MkdirAll(filepath.Join(directory, "step-01"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "step-01", "server-2-goroutines.csv"), []byte("time,goroutines\n1,10\n2,30\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := reportOf(t, Results{
		Settings: settings(3), Steps: []Step{step}, Profiles: directory,
		Servers: [][]Sample{
			// The first sample covers time before the step.
			{{102, 0, 0}, {110, 40, 10}, {115, 60, 20}, {161, 100, 90}},
			{{110, 80, 30}},
			nil,
		},
	})
	expect(t, got,
		"| 65% (50-80%) |",
		"| 2 | 100 | pass | 1 | 50% | 60% | 15% | - | - |",
		"| 2 | 100 | pass | 2 | 80% | 80% | 30% | 20 | 30 |",
		"The utilization of server 3 could not be collected.",
	)
}

func TestWarnsWhenTheServersDidNotSetTheLimit(t *testing.T) {
	got := reportOf(t, Results{
		Settings:      settings(1),
		Steps:         []Step{{Run: 1, Servers: 1, Rate: 100, Requests: 1, Passed: true, Started: 10, Ended: 20}},
		Environment:   Environment{ReadThrottles: 3, WriteThrottles: 4},
		LoadGenerator: []Sample{{Time: 15, Processor: 95}},
	})
	expect(t, got,
		"**Invalid**: the load generator was at 95%", "Run 1 with 1 server never failed",
		"**DynamoDB throttled** 3 reads and 4 writes", "40000 read and 3000 write units", "no Lambda estimate")
}

func TestALostServerMakesTheBenchmarkInvalid(t *testing.T) {
	results := Results{
		Settings:    settings(2),
		Environment: Environment{LostServers: []string{"i-1"}},
		Steps:       []Step{{Run: 1, Servers: 2, Rate: 100, Requests: 1, Passed: true}},
	}
	got := reportOf(t, results)
	expect(t, got, "**Invalid**: 1 server did not run until the end (i-1)", "| invalid |")
	refuse(t, got, "pass |", "## Capacity", "## Cost")

	// It may have been lost before the first step.
	results.Steps = nil
	expect(t, reportOf(t, results), "**Invalid**")
}

func TestReportsNoCapacityWhenEveryStepFailed(t *testing.T) {
	got := reportOf(t, Results{Settings: settings(1), Steps: []Step{{Run: 1, Servers: 1, Rate: 100}}})
	expect(t, got, "1 server did not sustain even the lowest rate")
	refuse(t, got, "## Cost")
}

func TestRefusesPricesOfAnotherRegion(t *testing.T) {
	s := settings(1)
	s.Region = "elsewhere"
	if err := writeReport(&strings.Builder{}, Results{Settings: s}, testPrices); err == nil {
		t.Error("accepted")
	}
}

func TestSummarizesProfiles(t *testing.T) {
	directory := t.TempDir()
	step := Step{Name: "step-01", Run: 1, Servers: 2, Rate: 100, Passed: true}
	if err := os.MkdirAll(filepath.Join(directory, step.Name), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"server-1-heap.pprof", "server-2-heap.pprof"} {
		f, err := os.Create(filepath.Join(directory, step.Name, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := pprof.Lookup("allocs").WriteTo(f, 0); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	s := settings(2)
	s.ProfileSeconds = 20
	got := reportOf(t, Results{Settings: s, Steps: []Step{step}, Profiles: directory})
	expect(t, got, "Heap allocated since the server started:", "flat  flat%", "`step-01`")
	refuse(t, got, "No profiles were saved", "Waiting for mutexes")

	got = reportOf(t, Results{Settings: s, Steps: []Step{step}, Profiles: t.TempDir()})
	expect(t, got, "No profiles were saved.")
}

func estimateOf(t *testing.T, s Settings) string {
	t.Helper()
	var out strings.Builder
	if err := writeEstimate(&out, s, testPrices); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestEstimatesAHeldRate(t *testing.T) {
	s := settings(26)
	rate, warm := 10000, 40000
	s.RequestRate, s.TableWarmReadUnits, s.ServerPurchaseOption = &rate, &warm, "spot"
	// 60 s at 5,000 and 300 s at 10,000 requests/s are 3.3 million requests,
	// and with 930 s around them and 35 s after each, take 1,360 s.
	got := estimateOf(t, s)
	expect(t, got,
		"for about 22 minutes",
		"  0.35  26 small, spot", "On-Demand price, which Spot does not exceed",
		"  0.14  1 large, on-demand",
		"  0.10  27 public addresses",
		// 3.3 x (2.65 x 0.1 + 0.19 x 0.5)
		"  1.19  DynamoDB, 3.3 million requests",
		"  2.80  DynamoDB, warm throughput of 40000 read and 4000 write",
		"  4.58  in total",
		// 360 s x (40,000 x 0.1 + 3,000 x 0.5) / 1e6
		"at most 1.98")
	refuse(t, got, "WARNING", "from each server")

	s.TableWarmReadUnits = nil
	expect(t, estimateOf(t, s), "WARNING: 10000 requests per second need about 26500 read", "serves 12000 and 4000 at once: about 4528 requests per second, or 174 for each of 26 servers")
	s.TableMaximumReadUnits = 20000
	expect(t, estimateOf(t, s), "more than the table's maximum of 20000 and 3000")
}

func TestWarnsOfATableThatLimitsACapacitySearch(t *testing.T) {
	// The highest rate expected is 1,600 for each of 4 servers.
	s := settings(1, 2, 4)
	expect(t, estimateOf(t, s), "WARNING: 6400 requests per second need about 16960 read", "or 1132 for each of 4 servers", "assumes 800 requests per second from each server")
	warm := 24000
	s.TableWarmReadUnits = &warm
	refuse(t, estimateOf(t, s), "WARNING")
	refuse(t, estimateOf(t, settings(1, 2)), "WARNING")
}

func TestReadsWarmUpsApartFromSteps(t *testing.T) {
	directory := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("settings.json", `{"server_counts":[1]}`)
	write("environment.json", `{}`)
	write("steps.jsonl", `{"requests":10}`+"\n")
	write("load_generator_utilization.csv", "time,processor,memory\n")
	if _, err := readResults(directory); err == nil {
		t.Error("accepted results without warm-ups, whose units would be charged to the steps")
	}
	write("warm_ups.jsonl", `{"requests":3}`+"\n"+`{"requests":4}`+"\n")
	r, err := readResults(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Steps) != 1 || len(r.WarmUps) != 2 || r.WarmUps[1].Requests != 4 {
		t.Errorf("got steps %v and warm-ups %v", r.Steps, r.WarmUps)
	}
}

func TestExpectsTheLoadOfACapacitySearch(t *testing.T) {
	var rates []int
	for _, h := range expectedLoad(settings(1, 2)) {
		rates = append(rates, h.rate)
	}
	// The warm-up, then the search for 800 requests/s per server, for each count.
	want := []int{200, 200, 400, 800, 1600, 1200, 1000, 900, 400, 400, 800, 1600, 3200, 2400, 2000, 1800}
	if len(rates) != len(want) {
		t.Fatalf("got %v, want %v", rates, want)
	}
	for i := range want {
		if rates[i] != want[i] {
			t.Fatalf("got %v, want %v", rates, want)
		}
	}
}

func TestRefusesWhatWouldOutliveTheMachines(t *testing.T) {
	err := writeEstimate(&strings.Builder{}, settings(1, 2, 3, 4, 5, 6, 7, 8, 9, 10), testPrices)
	if err == nil || !strings.Contains(err.Error(), "two hours") {
		t.Errorf("got %v", err)
	}
}

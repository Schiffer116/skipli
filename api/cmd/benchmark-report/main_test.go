package main

import (
	"strings"
	"testing"
)

var testPrices = Prices{
	Region: "r", InstanceHour: map[string]float64{"small": 0.036},
	MillionReadUnits: 0.1, MillionWriteUnits: 0.5,
	MillionLambdaRequests: 0.2, LambdaGigabyteSecond: 0.00001, MillionHTTPAPIRequests: 1,
}

func report(t *testing.T, steps []Step, environment Environment, loadGenerator []Sample) string {
	t.Helper()
	environment.Server, environment.Region = "small", "r"
	var out strings.Builder
	if err := write(&out, steps, environment, testPrices, nil, loadGenerator); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestReportsMedianCapacityAndCosts(t *testing.T) {
	steps := []Step{
		{Run: 1, Rate: 100, Requests: 500, Passed: true}, {Run: 1, Rate: 200, Requests: 500},
		{Run: 2, Rate: 400, Passed: true}, {Run: 2, Rate: 800},
		{Run: 3, Rate: 200, Passed: true}, {Run: 3, Rate: 400},
	}
	got := report(t, steps, Environment{
		ReadUnits: 3000, WriteUnits: 1000,
		LambdaMilliseconds: 2000, LambdaInvocations: 100, LambdaGigabytes: 0.5,
	}, nil)
	for _, want := range []string{
		"**200 requests per second, about 1905 Concurrent Users** (median of 100, 400, 200)",
		"| Server, fully used | 0.0500 |",
		"| Server, at 10% of Capacity | 0.5000 |",
		// (3000 x 0.1 + 1000 x 0.5) / 1000 requests
		"| DynamoDB, on either deployment | 0.8000 |",
		// 0.2 + 1 + 0.02 s x 0.5 GB x 0.00001 x 1e6
		"estimated** | 1.3000 |",
		"cheaper above 7.7 requests per second",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Invalid") || strings.Contains(got, "never failed") {
		t.Errorf("unexpected warning:\n%s", got)
	}
}

func TestWarnsWhenTheServerDidNotSetTheLimit(t *testing.T) {
	steps := []Step{{Run: 1, Rate: 100, Requests: 1, Passed: true, Started: 10, Ended: 20}}
	got := report(t, steps, Environment{Throttles: 3}, []Sample{{Time: 15, Processor: 95}})
	for _, want := range []string{"**Invalid**: the load generator was at 95%", "Run 1 never failed", "throttled 3 times", "no Lambda estimate"} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
}

func TestReportsNoCapacityWhenEveryStepFailed(t *testing.T) {
	got := report(t, []Step{{Run: 1, Rate: 100}}, Environment{}, nil)
	if !strings.Contains(got, "did not sustain even the lowest rate") || strings.Contains(got, "## Cost") {
		t.Errorf("got:\n%s", got)
	}
}

func TestRefusesPricesOfAnotherRegion(t *testing.T) {
	err := write(&strings.Builder{}, []Step{{Run: 1}}, Environment{Server: "small", Region: "elsewhere"}, testPrices, nil, nil)
	if err == nil {
		t.Error("accepted")
	}
}

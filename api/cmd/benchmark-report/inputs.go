package main

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// Settings are how the Benchmark was asked for: the output of the same name in
// infra/benchmark/outputs.tf.
type Settings struct {
	Region                string `json:"region"`
	ServerCounts          []int  `json:"server_counts"`
	ServerInstanceType    string `json:"server_instance_type"`
	ServerPurchaseOption  string `json:"server_purchase_option"`
	LoadGeneratorType     string `json:"load_generator_instance_type"`
	RequestRate           *int   `json:"request_rate"`
	HoldSeconds           int    `json:"hold_seconds"`
	ProfileSeconds        int    `json:"profile_seconds"`
	TableMaximumReadUnits int    `json:"table_maximum_read_units"`
	TableMaximumWrites    int    `json:"table_maximum_write_units"`
	TableWarmReadUnits    *int   `json:"table_warm_read_units"`
	TableWarmWriteUnits   *int   `json:"table_warm_write_units"`
	// UnchangedShare is the assumed share of board opens by a browser that
	// holds the board as it is. Benchmarks before January 2027 have none.
	UnchangedShare *float64 `json:"unchanged_share"`
}

// Step is one request rate held for a while, a line of steps.jsonl or, without
// a name, run or result, of warm_ups.jsonl.
type Step struct {
	Name        string  `json:"name"`
	Run         int     `json:"run"`
	Servers     int     `json:"servers"`
	Rate        int     `json:"rate"`
	Seconds     int     `json:"seconds"`
	Requests    float64 `json:"requests"`
	Unsent      float64 `json:"unsent"`
	FailedShare float64 `json:"failed_share"`
	// NotModifiedShare is the share of board opens answered with 304. It and
	// ReceivedBytes are missing before January 2027.
	NotModifiedShare *float64 `json:"not_modified_share"`
	ReceivedBytes    *float64 `json:"received_bytes"`
	P50              float64  `json:"p50"`
	P95              float64  `json:"p95"`
	P99              float64  `json:"p99"`
	Started          int64    `json:"started"`
	Ended            int64    `json:"ended"`
	Passed           bool     `json:"passed"`
}

// Environment is what was observed outside the load generator.
type Environment struct {
	Commit string `json:"commit"`
	// LostServers are the instances that AWS reclaimed or that stopped before
	// the results were collected.
	LostServers        []string `json:"lost_servers"`
	ReadUnits          float64  `json:"read_units"`
	WriteUnits         float64  `json:"write_units"`
	ReadThrottles      float64  `json:"read_throttles"`
	WriteThrottles     float64  `json:"write_throttles"`
	LambdaMilliseconds float64  `json:"lambda_milliseconds"`
	LambdaInvocations  float64  `json:"lambda_invocations"`
	LambdaGigabytes    float64  `json:"lambda_gigabytes"`
}

type Prices struct {
	Region                   string             `json:"region"`
	Retrieved                string             `json:"retrieved"`
	InstanceHour             map[string]float64 `json:"instance_hour"`
	PublicAddressHour        float64            `json:"public_address_hour"`
	MillionReadUnits         float64            `json:"million_read_units"`
	MillionWriteUnits        float64            `json:"million_write_units"`
	ProvisionedReadUnitHour  float64            `json:"provisioned_read_unit_hour"`
	ProvisionedWriteUnitHour float64            `json:"provisioned_write_unit_hour"`
	MillionLambdaRequests    float64            `json:"million_lambda_requests"`
	LambdaGigabyteSecond     float64            `json:"lambda_gigabyte_second"`
	MillionHTTPAPIRequests   float64            `json:"million_http_api_requests"`
}

// check refuses prices that do not cover the Benchmark.
func (p Prices) check(s Settings) error {
	if s.Region != p.Region {
		return fmt.Errorf("the prices are for %s, not %s", p.Region, s.Region)
	}
	for _, instance := range []string{s.ServerInstanceType, s.LoadGeneratorType} {
		if _, ok := p.InstanceHour[instance]; !ok {
			return fmt.Errorf("no price for %s; add it to the prices file", instance)
		}
	}
	return nil
}

// Sample is one line of a utilization file.
type Sample struct {
	Time              int64
	Processor, Memory float64
}

// Results are the files of one Benchmark.
type Results struct {
	Settings    Settings
	Environment Environment
	Steps       []Step
	// WarmUps are the loads before the steps of each server count. They count
	// only towards what the table's units were used for.
	WarmUps       []Step
	LoadGenerator []Sample
	// Servers has each server's samples, by its number less one: nil for a
	// server whose record could not be collected.
	Servers [][]Sample
	// Profiles is the directory with a directory for each step.
	Profiles string
}

func readResults(directory string) (Results, error) {
	r := Results{Profiles: filepath.Join(directory, "profiles")}
	if err := readJSON(filepath.Join(directory, "settings.json"), &r.Settings); err != nil {
		return r, err
	}
	if err := readJSON(filepath.Join(directory, "environment.json"), &r.Environment); err != nil {
		return r, err
	}
	// A Benchmark that lost a server was stopped, so it may lack any file.
	stopped := len(r.Environment.LostServers) > 0
	var err error
	if r.Steps, err = readSteps(filepath.Join(directory, "steps.jsonl")); err != nil && !(stopped && errors.Is(err, fs.ErrNotExist)) {
		return r, err
	}
	if r.WarmUps, err = readSteps(filepath.Join(directory, "warm_ups.jsonl")); err != nil && !(stopped && errors.Is(err, fs.ErrNotExist)) {
		return r, err
	}
	if r.LoadGenerator, err = readSamples(filepath.Join(directory, "load_generator_utilization.csv")); err != nil && !(stopped && errors.Is(err, fs.ErrNotExist)) {
		return r, err
	}
	for number := 1; number <= largest(r.Settings.ServerCounts); number++ {
		samples, err := readSamples(filepath.Join(directory, fmt.Sprintf("server_%d_utilization.csv", number)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return r, err
		}
		r.Servers = append(r.Servers, samples)
	}
	return r, nil
}

func largest(counts []int) int {
	most := 0
	for _, count := range counts {
		most = max(most, count)
	}
	return most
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

// readTable reads a CSV file of numbers under a header line.
func readTable(file string, columns int) ([][]float64, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	var table [][]float64
	for _, row := range rows[min(1, len(rows)):] {
		if len(row) != columns {
			return nil, fmt.Errorf("%s: malformed line %v", file, row)
		}
		numbers := make([]float64, columns)
		for i, field := range row {
			if numbers[i], err = strconv.ParseFloat(field, 64); err != nil {
				return nil, fmt.Errorf("%s: malformed line %v", file, row)
			}
		}
		table = append(table, numbers)
	}
	return table, nil
}

func readSamples(file string) ([]Sample, error) {
	table, err := readTable(file, 3)
	if err != nil {
		return nil, err
	}
	var samples []Sample
	for _, row := range table {
		samples = append(samples, Sample{int64(row[0]), row[1], row[2]})
	}
	return samples, nil
}

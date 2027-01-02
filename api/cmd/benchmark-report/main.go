// Command benchmark-report writes the Markdown report of one Benchmark (see
// GLOSSARY.md) from the files benchmark/run_benchmark.sh collected, and before
// that, the cost to expect.
package main

import (
	"bytes"
	"io"
	"log"
	"os"
)

func main() {
	log.SetFlags(0)
	var err error
	switch {
	case len(os.Args) == 4 && os.Args[1] == "estimate":
		err = estimate(os.Args[2], os.Args[3], os.Stdout)
	case len(os.Args) == 3:
		err = report(os.Args[1], os.Args[2], os.Stdout)
	default:
		log.Fatal("usage: benchmark-report <results directory> <prices file>\n       benchmark-report estimate <settings file> <prices file>")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func estimate(settingsFile, pricesFile string, out io.Writer) error {
	var settings Settings
	if err := readJSON(settingsFile, &settings); err != nil {
		return err
	}
	var prices Prices
	if err := readJSON(pricesFile, &prices); err != nil {
		return err
	}
	return writeEstimate(out, settings, prices)
}

func report(directory, pricesFile string, out io.Writer) error {
	results, err := readResults(directory)
	if err != nil {
		return err
	}
	var prices Prices
	if err := readJSON(pricesFile, &prices); err != nil {
		return err
	}
	var whole bytes.Buffer
	if err := writeReport(&whole, results, prices); err != nil {
		return err
	}
	_, err = whole.WriteTo(out)
	return err
}

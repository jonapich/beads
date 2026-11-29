// Command testreport turns `go test -json` output into a readable run summary:
// live package result lines, the output of every failed test, overall counts
// and wall time, and the slowest packages and tests.
//
// Pipe a run through it, optionally keeping the raw JSON:
//
//	go test -json ./... | go run ./scripts/testreport -o dist/test-report/test.json
//
// or summarise a JSON file from an earlier run:
//
//	go run ./scripts/testreport -in dist/test-report/test.json -top 50
//
// Lines that are not JSON events (build chatter, toolchain messages) are
// passed through unchanged. The exit status reflects only whether the input
// could be read; use `set -o pipefail` to keep go test's own status.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

type event struct {
	Time    time.Time
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

type timing struct {
	name    string
	elapsed float64
}

type report struct {
	out io.Writer

	// pending holds output for tests that have not finished yet. A passing
	// test drops its buffer, so memory stays proportional to what is running.
	pending map[string][]string
	// pkgOutput holds package-level output (build errors, panics, TestMain).
	pkgOutput map[string][]string

	failures    []failure
	failedPkgs  []string
	pkgTimes    []timing
	testTimes   []timing
	pass, fail  int
	skip        int
	pkgOK       int
	pkgFail     int
	first, last time.Time
}

type failure struct {
	name   string
	output []string
}

func newReport(out io.Writer) *report {
	return &report{
		out:       out,
		pending:   map[string][]string{},
		pkgOutput: map[string][]string{},
	}
}

func (r *report) handle(ev event) {
	if !ev.Time.IsZero() {
		if r.first.IsZero() || ev.Time.Before(r.first) {
			r.first = ev.Time
		}
		if ev.Time.After(r.last) {
			r.last = ev.Time
		}
	}
	key := ev.Package + "." + ev.Test

	switch ev.Action {
	case "output":
		if ev.Test == "" {
			r.pkgOutput[ev.Package] = append(r.pkgOutput[ev.Package], ev.Output)
		} else {
			r.pending[key] = append(r.pending[key], ev.Output)
		}
	case "pass", "fail", "skip":
		if ev.Test == "" {
			r.finishPackage(ev)
			return
		}
		r.finishTest(ev, key)
	}
}

func (r *report) finishTest(ev event, key string) {
	out := r.pending[key]
	delete(r.pending, key)
	switch ev.Action {
	case "pass":
		r.pass++
	case "skip":
		r.skip++
	case "fail":
		r.fail++
		r.failures = append(r.failures, failure{name: key, output: out})
	}
	if ev.Action != "skip" {
		r.testTimes = append(r.testTimes, timing{name: key, elapsed: ev.Elapsed})
	}
}

func (r *report) finishPackage(ev event) {
	status := map[string]string{"pass": "ok  ", "fail": "FAIL", "skip": "?   "}[ev.Action]
	if ev.Action == "pass" {
		r.pkgOK++
	}
	if ev.Action == "fail" {
		r.pkgFail++
		r.failedPkgs = append(r.failedPkgs, ev.Package)
	}
	r.pkgTimes = append(r.pkgTimes, timing{name: ev.Package, elapsed: ev.Elapsed})
	fmt.Fprintf(r.out, "%s %s (%.1fs)\n", status, ev.Package, ev.Elapsed)
}

func slowest(ts []timing, n int) []timing {
	out := append([]timing(nil), ts...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].elapsed > out[j].elapsed })
	if n >= 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

func (r *report) summary(top int) {
	w := r.out
	// Tests still pending when the stream ended were cut off (timeout, panic).
	for key, out := range r.pending {
		r.failures = append(r.failures, failure{name: key + " (did not finish)", output: out})
	}
	sort.Slice(r.failures, func(i, j int) bool { return r.failures[i].name < r.failures[j].name })

	if len(r.failures) > 0 {
		fmt.Fprintf(w, "\n=== FAILED TESTS (%d) ===\n", len(r.failures))
		for _, f := range r.failures {
			fmt.Fprintf(w, "\n--- %s\n%s", f.name, strings.Join(f.output, ""))
		}
	}
	for _, p := range r.failedPkgs {
		if out := r.pkgOutput[p]; len(out) > 0 && !r.packageHasFailedTest(p) {
			fmt.Fprintf(w, "\n--- package %s\n%s", p, strings.Join(out, ""))
		}
	}

	wall := r.last.Sub(r.first).Round(time.Second)
	fmt.Fprintf(w, "\n=== SUMMARY ===\n")
	fmt.Fprintf(w, "wall time: %s\n", wall)
	fmt.Fprintf(w, "packages:  %d ok, %d failed\n", r.pkgOK, r.pkgFail)
	fmt.Fprintf(w, "tests:     %d passed, %d failed, %d skipped\n", r.pass, r.fail, r.skip)

	if top <= 0 {
		return
	}
	fmt.Fprintf(w, "\n=== SLOWEST PACKAGES (top %d) ===\n", top)
	for i, t := range slowest(r.pkgTimes, top) {
		fmt.Fprintf(w, "%3d. %9.1fs  %s\n", i+1, t.elapsed, t.name)
	}
	fmt.Fprintf(w, "\n=== SLOWEST TESTS (top %d; subtests included, parents include their subtests) ===\n", top)
	for i, t := range slowest(r.testTimes, top) {
		fmt.Fprintf(w, "%3d. %9.1fs  %s\n", i+1, t.elapsed, t.name)
	}
}

func (r *report) packageHasFailedTest(pkg string) bool {
	for _, f := range r.failures {
		if strings.HasPrefix(f.name, pkg+".") {
			return true
		}
	}
	return false
}

// process reads test2json lines from in, copying each raw line to tee (when
// non-nil) and feeding events to r.
func process(in io.Reader, tee io.Writer, r *report) error {
	br := bufio.NewReaderSize(in, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if tee != nil {
				if _, werr := tee.Write(line); werr != nil {
					return werr
				}
			}
			var ev event
			if trimmed := strings.TrimSpace(string(line)); strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &ev) == nil {
				r.handle(ev)
			} else {
				fmt.Fprint(r.out, string(line))
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func main() {
	var (
		outFile = flag.String("o", "", "copy the raw JSON stream to this file")
		inFile  = flag.String("in", "", "read JSON from this file instead of stdin")
		top     = flag.Int("top", 50, "how many slowest packages and tests to list (0 disables)")
	)
	flag.Parse()

	in := io.Reader(os.Stdin)
	if *inFile != "" {
		f, err := os.Open(*inFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "testreport:", err)
			os.Exit(2)
		}
		defer f.Close()
		in = f
	}

	var tee io.Writer
	if *outFile != "" {
		f, err := os.Create(*outFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "testreport:", err)
			os.Exit(2)
		}
		defer f.Close()
		tee = f
	}

	r := newReport(os.Stdout)
	if err := process(in, tee, r); err != nil {
		fmt.Fprintln(os.Stderr, "testreport:", err)
		os.Exit(2)
	}
	r.summary(*top)
}

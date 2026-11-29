package main

import (
	"bytes"
	"strings"
	"testing"
)

const sample = `go: downloading something
{"Time":"2026-01-01T00:00:00Z","Action":"run","Package":"p/a","Test":"TestSlow"}
{"Time":"2026-01-01T00:00:01Z","Action":"output","Package":"p/a","Test":"TestSlow","Output":"chatter\n"}
{"Time":"2026-01-01T00:00:05Z","Action":"pass","Package":"p/a","Test":"TestSlow","Elapsed":5}
{"Time":"2026-01-01T00:00:05Z","Action":"run","Package":"p/a","Test":"TestBad"}
{"Time":"2026-01-01T00:00:05Z","Action":"output","Package":"p/a","Test":"TestBad","Output":"boom\n"}
{"Time":"2026-01-01T00:00:06Z","Action":"fail","Package":"p/a","Test":"TestBad","Elapsed":1}
{"Time":"2026-01-01T00:00:06Z","Action":"skip","Package":"p/a","Test":"TestSkip","Elapsed":0}
{"Time":"2026-01-01T00:00:07Z","Action":"fail","Package":"p/a","Elapsed":7}
{"Time":"2026-01-01T00:00:08Z","Action":"pass","Package":"p/b","Elapsed":0.5}
`

func TestReport(t *testing.T) {
	var out, tee bytes.Buffer
	r := newReport(&out)
	if err := process(strings.NewReader(sample), &tee, r); err != nil {
		t.Fatal(err)
	}
	r.summary(2)

	if tee.String() != sample {
		t.Errorf("raw stream was not copied verbatim")
	}
	got := out.String()
	for _, want := range []string{
		"go: downloading something",
		"FAIL p/a (7.0s)",
		"ok   p/b (0.5s)",
		"--- p/a.TestBad\nboom",
		"wall time: 8s",
		"packages:  1 ok, 1 failed",
		"tests:     1 passed, 1 failed, 1 skipped",
		"  1.       7.0s  p/a",
		"  1.       5.0s  p/a.TestSlow",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "chatter") {
		t.Errorf("output of passing tests must not be shown")
	}
}

func TestSlowestLimit(t *testing.T) {
	ts := []timing{{"a", 1}, {"b", 3}, {"c", 2}}
	got := slowest(ts, 2)
	if len(got) != 2 || got[0].name != "b" || got[1].name != "c" {
		t.Errorf("slowest = %v", got)
	}
}

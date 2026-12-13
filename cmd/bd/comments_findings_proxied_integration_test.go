//go:build cgo

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestProxiedServerCommentsFindings checks that the review register answers
// the same on the proxied-server route as on the embedded one: records are
// validated client-side before the comment is sent, and --findings reads the
// bead's comments through the unit-of-work reader.
func TestProxiedServerCommentsFindings(t *testing.T) {
	requireSharedProxiedServer(t)
	t.Parallel()

	bd := buildEmbeddedBD(t)
	p := newSharedProxiedProject(t, bd, "cf")
	issue := bdProxiedCreate(t, bd, p.dir, "Work", "--type", "task")

	ok := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout, stderr)
		}
		return stdout
	}

	ok("comments", "add", issue.ID, "--kind", "review", "--author", "advisor",
		`{"round":1,"findings":[{"id":"R1-1","severity":"blocking","file":"a.go","line":4,"summary":"leak"},{"id":"R1-2","severity":"nit","summary":"typo"}]}`)
	ok("comments", "add", issue.ID, "--kind", "triage", "--author", "lead",
		`{"round":1,"decisions":[{"id":"R1-2","decision":"drop","reason":"style only"}]}`)

	out := ok("comments", issue.ID, "--findings", "--json")
	var rep findingsReport
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &rep); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if rep.IssueID != issue.ID || len(rep.Findings) != 2 || rep.Counts != (findingCounts{Open: 1, Dropped: 1}) || rep.OpenBlocking != 1 {
		t.Errorf("report = %+v", rep)
	}
	if f := rep.Findings[1]; f.ID != "R1-2" || f.Status != "dropped" || f.Reason != "style only" || f.DecidedBy != "lead" {
		t.Errorf("R1-2 = %+v", f)
	}

	stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, "comments", "add", issue.ID, "--kind", "review", "--author", "advisor",
		`{"findings":[{"id":"R1-3","severity":"major","summary":"x"}]}`)
	if err == nil || !strings.Contains(stdout+stderr, `invalid review record: finding R1-3: severity "major" (want blocking, should-fix or nit)`) {
		t.Errorf("a malformed record: err %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if again := ok("comments", issue.ID, "--findings", "--json"); strings.Contains(again, "R1-3") {
		t.Errorf("a refused record was stored:\n%s", again)
	}
}

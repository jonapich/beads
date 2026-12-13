//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEmbeddedCommentsFindings posts a review, a triage and a re-review as
// kinded comments, reads the register back with `bd comments --findings`, and
// checks that a malformed record is refused while prose of the same kinds is
// stored and ignored.
func TestEmbeddedCommentsFindings(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "fd")
	issue := bdCreate(t, bd, dir, "Work", "--type", "task")
	other := bdCreate(t, bd, dir, "Other", "--type", "task")

	report := func(id string) findingsReport {
		t.Helper()
		out := bdRunOK(t, bd, dir, "comments", id, "--findings", "--json")
		start := strings.Index(out, "{")
		if start < 0 {
			t.Fatalf("no JSON object in bd comments %s --findings --json:\n%s", id, out)
		}
		var rep findingsReport
		if err := json.Unmarshal([]byte(out[start:]), &rep); err != nil {
			t.Fatalf("unmarshal report: %v\n%s", err, out)
		}
		return rep
	}

	t.Run("an empty register exits 0 with empty arrays", func(t *testing.T) {
		rep := report(issue.ID)
		if rep.Findings == nil || rep.Rounds == nil || len(rep.Findings) != 0 || rep.OpenBlocking != 0 || rep.Counts != (findingCounts{}) {
			t.Errorf("empty register = %+v (arrays must be [], never null)", rep)
		}
	})

	t.Run("prose of the three kinds is stored and ignored", func(t *testing.T) {
		for _, kind := range []string{"review", "code-review", "triage"} {
			bdRunOK(t, bd, dir, "comments", "add", issue.ID, "--kind", kind, "--author", "advisor", "Looks fine to me, R1-1 fix.")
		}
		bdRunOK(t, bd, dir, "comments", "add", issue.ID, "--kind", "review", "--author", "advisor", `["R1-1"]`)
		rep := report(issue.ID)
		if rep.UnstructuredReviews != 3 || len(rep.Findings) != 0 {
			t.Errorf("unstructured %d, findings %+v", rep.UnstructuredReviews, rep.Findings)
		}
	})

	t.Run("a malformed record is refused and stores nothing", func(t *testing.T) {
		before := bdRunOK(t, bd, dir, "comments", issue.ID, "--json")
		stdout, stderr, code := bdTokensRun(t, bd, dir, nil, "", "comments", "add", issue.ID, "--kind", "review", "--author", "advisor",
			`{"findings":[{"id":"R1-3","severity":"major","summary":"x"}]}`)
		if code == 0 || !strings.Contains(stdout+stderr, `invalid review record: finding R1-3: severity "major" (want blocking, should-fix or nit)`) {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		_, stderr, code = bdTokensRun(t, bd, dir, nil, "", "comments", "add", issue.ID, "--kind", "triage", "--author", "lead",
			`{"decisions":[{"id":"R1-3","decision":"drop"}]}`)
		if code == 0 || !strings.Contains(stderr, "a drop needs a reason") {
			t.Errorf("drop without a reason: exit %d, stderr %q", code, stderr)
		}
		if after := bdRunOK(t, bd, dir, "comments", issue.ID, "--json"); after != before {
			t.Errorf("a refused record changed the comments:\nbefore %s\nafter  %s", before, after)
		}
	})

	t.Run("the shorthand and --json-file are validated the same way", func(t *testing.T) {
		_, stderr, code := bdTokensRun(t, bd, dir, nil, `{"round":0,"findings":[]}`, "comment", issue.ID, "--kind", "review", "--json-file", "-")
		if code == 0 || !strings.Contains(stderr, "round 0") {
			t.Errorf("bd comment: exit %d, stderr %q", code, stderr)
		}
	})

	t.Run("findings, triage and a re-review fold into the register", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "review.json")
		review := `{"round":1,"verdict":"CHANGES","findings":[` +
			`{"id":"R1-1","severity":"blocking","file":"cmd/bd/x.go","line":42,"summary":"leak","fix":"close it"},` +
			`{"id":"R1-2","severity":"nit","file":"docs/a.md","line":"3","summary":"typo"}]}`
		if err := os.WriteFile(file, []byte(review), 0o600); err != nil {
			t.Fatal(err)
		}
		bdRunOK(t, bd, dir, "comments", "add", issue.ID, "--kind", "review", "--author", "advisor", "--json-file", file)
		bdRunOK(t, bd, dir, "comments", "add", issue.ID, "--kind", "triage", "--author", "lead",
			`{"round":1,"decisions":[{"id":"R1-1","decision":"fix","reason":"real"},{"id":"R1-2","decision":"drop","reason":"style"}]}`)

		rep := report(issue.ID)
		if rep.IssueID != issue.ID || len(rep.Findings) != 2 || rep.OpenBlocking != 1 ||
			rep.Counts != (findingCounts{Open: 1, Dropped: 1}) || rep.UnstructuredReviews != 3 {
			t.Fatalf("after triage: %+v", rep)
		}
		if f := rep.Findings[1]; f.ID != "R1-2" || f.Status != "dropped" || f.Reason != "style" || f.Line != 3 || f.DecidedBy != "lead" {
			t.Errorf("R1-2 = %+v", f)
		}
		if f := rep.Findings[0]; f.Author != "advisor" || f.Kind != "review" || f.File != "cmd/bd/x.go" || f.Line != 42 || f.Fix != "close it" {
			t.Errorf("R1-1 = %+v", f)
		}

		bdRunOK(t, bd, dir, "comments", "add", issue.ID, "--kind", "code-review", "--author", "claude",
			`{"round":2,"findings":[{"id":"C2-1","severity":"should-fix","summary":"slow"}],"confirmed":["R1-1"]}`)
		rep = report(issue.ID)
		if rep.Counts != (findingCounts{Open: 1, Fixed: 1, Dropped: 1}) || rep.OpenBlocking != 1 || len(rep.Rounds) != 2 {
			t.Errorf("after the re-review: %+v", rep)
		}

		text := bdRunOK(t, bd, dir, "comments", issue.ID, "--findings")
		for _, want := range []string{issue.ID, "3 findings · 1 open (1 blocking/should-fix) · 1 fixed · 1 dropped", "Round 1", "Round 2",
			"R1-1", "cmd/bd/x.go:42", "(drop: style)", "C2-1", "should-fix"} {
			if !strings.Contains(text, want) {
				t.Errorf("text output lacks %q:\n%s", want, text)
			}
		}
	})

	t.Run("only that bead's own comments count", func(t *testing.T) {
		if got := report(other.ID); len(got.Findings) != 0 || got.IssueID != other.ID {
			t.Errorf("other bead = %+v", got)
		}
	})

	t.Run("--findings cannot be combined with --kind, --last or --tokens", func(t *testing.T) {
		for _, args := range [][]string{
			{"comments", issue.ID, "--findings", "--kind", "review"},
			{"comments", issue.ID, "--findings", "--last"},
			{"comments", issue.ID, "--findings", "--tokens"},
		} {
			_, stderr, code := bdTokensRun(t, bd, dir, nil, "", args...)
			if code == 0 || !strings.Contains(stderr, "cannot be combined") {
				t.Errorf("bd %s: exit %d, stderr %q", strings.Join(args, " "), code, stderr)
			}
		}
	})
}

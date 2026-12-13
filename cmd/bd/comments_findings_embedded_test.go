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
// checks that a malformed record, prose and an id that names no raised finding
// are refused, and that review.register-check none or warn stores them.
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

	t.Run("prose of the three kinds is refused and stores nothing", func(t *testing.T) {
		before := bdRunOK(t, bd, dir, "comments", issue.ID, "--json")
		for _, kind := range []string{"review", "code-review", "triage"} {
			_, stderr, code := bdTokensRun(t, bd, dir, nil, "", "comments", "add", issue.ID, "--kind", kind, "--author", "advisor", "Looks fine to me, R1-1 fix.")
			if code == 0 || !strings.Contains(stderr, "kind "+kind+" takes one JSON object (a register record); the body is not JSON: invalid character 'L' looking for beginning of value at line 1, column 1") {
				t.Errorf("%s prose: exit %d, stderr %q", kind, code, stderr)
			}
		}
		for body, want := range map[string]string{
			`["R1-1"]`:              "the body is a JSON array",
			`"ok"`:                  "the body is a JSON string",
			`{"verdict":"APPROVE"}`: `"findings": []`,
		} {
			_, stderr, code := bdTokensRun(t, bd, dir, nil, "", "comments", "add", issue.ID, "--kind", "review", "--author", "advisor", body)
			if code == 0 || !strings.Contains(stderr, want) {
				t.Errorf("review %s: exit %d, stderr %q", body, code, stderr)
			}
		}
		// A plain comment that starts with the header is the same comment.
		file := filepath.Join(t.TempDir(), "plain.txt")
		if err := os.WriteFile(file, []byte("bd-kind: review\nLooks fine to me"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, stderr, code := bdTokensRun(t, bd, dir, nil, "", "comments", "add", issue.ID, "--author", "advisor", "-f", file)
		if code == 0 || !strings.Contains(stderr, "kind review takes one JSON object") {
			t.Errorf("header in a plain file: exit %d, stderr %q", code, stderr)
		}
		// So is --json-file with text that is not JSON, with its position.
		_, stderr, code = bdTokensRun(t, bd, dir, nil, "{\n  \"findings\": oops\n}", "comments", "add", issue.ID, "--kind", "review", "--json-file", "-")
		if code == 0 || !strings.Contains(stderr, "is not valid JSON: invalid character 'o' looking for beginning of value") || !strings.Contains(stderr, "line 2") {
			t.Errorf("--json-file: exit %d, stderr %q", code, stderr)
		}
		if after := bdRunOK(t, bd, dir, "comments", issue.ID, "--json"); after != before {
			t.Errorf("a refused record changed the comments:\nbefore %s\nafter  %s", before, after)
		}
	})

	t.Run("review.register-check none stores prose and ignores it", func(t *testing.T) {
		none := []string{"BD_REVIEW_REGISTER_CHECK=none"}
		for _, kind := range []string{"review", "code-review", "triage"} {
			if _, stderr, code := bdTokensRun(t, bd, dir, none, "", "comments", "add", issue.ID, "--kind", kind, "--author", "advisor", "Looks fine to me, R1-1 fix."); code != 0 {
				t.Fatalf("%s prose with none: exit %d, stderr %q", kind, code, stderr)
			}
		}
		if _, stderr, code := bdTokensRun(t, bd, dir, none, "", "comments", "add", issue.ID, "--kind", "review", "--author", "advisor", `["R1-1"]`); code != 0 {
			t.Fatalf("JSON array with none: exit %d, stderr %q", code, stderr)
		}
		rep := report(issue.ID)
		if rep.UnstructuredReviews != 3 || len(rep.Findings) != 0 {
			t.Errorf("unstructured %d, findings %+v", rep.UnstructuredReviews, rep.Findings)
		}
	})

	t.Run("review.register-check warn stores and warns", func(t *testing.T) {
		warn := []string{"BD_REVIEW_REGISTER_CHECK=warn"}
		_, stderr, code := bdTokensRun(t, bd, dir, warn, "", "comments", "add", issue.ID, "--kind", "triage", "--author", "lead", "R1-1 fix")
		if code != 0 || !strings.Contains(stderr, "warning: kind triage takes one JSON object") || !strings.Contains(stderr, "stored anyway: review.register-check is warn") {
			t.Errorf("exit %d, stderr %q", code, stderr)
		}
		if _, stderr, code := bdTokensRun(t, bd, dir, warn, "", "comments", "add", issue.ID, "--kind", "review", "--author", "advisor", `{"findings":[{"id":"R1-3","severity":"major","summary":"x"}]}`); code == 0 {
			t.Errorf("warn must keep refusing a malformed record, stderr %q", stderr)
		}
	})

	t.Run("an id that names no raised finding is refused and stores nothing", func(t *testing.T) {
		before := bdRunOK(t, bd, dir, "comments", issue.ID, "--json")
		_, stderr, code := bdTokensRun(t, bd, dir, nil, "", "comments", "add", issue.ID, "--kind", "triage", "--author", "lead",
			`{"decisions":[{"id":"R7-7","decision":"fix"}]}`)
		if code == 0 || !strings.Contains(stderr, "invalid triage record: decision R7-7 names no finding raised on "+issue.ID+" (no finding is raised on "+issue.ID+" yet)") ||
			!strings.Contains(stderr, "3 review comments cannot be read as a register record") {
			t.Errorf("exit %d, stderr %q", code, stderr)
		}
		_, stderr, code = bdTokensRun(t, bd, dir, nil, "", "comment", issue.ID, "--kind", "review", "--author", "advisor",
			`{"confirmed":["R1-1 : le nom passe par _decode_name"]}`)
		if code == 0 || !strings.Contains(stderr, "invalid review record: confirmed #1") {
			t.Errorf("evidence in the id: exit %d, stderr %q", code, stderr)
		}
		if after := bdRunOK(t, bd, dir, "comments", issue.ID, "--json"); after != before {
			t.Errorf("a refused record changed the comments:\nbefore %s\nafter  %s", before, after)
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

package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

var findingsT0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// findingsComment builds a kinded comment by author, sec seconds after t0.
func findingsComment(sec int, kind, author, body string) findingComment {
	return findingComment{
		Text:      joinCommentKind(kind, body),
		Author:    author,
		CreatedAt: findingsT0.Add(time.Duration(sec) * time.Second),
	}
}

func TestValidateReviewRecord(t *testing.T) {
	const okFinding = `{"id":"R1-1","severity":"blocking","summary":"s"}`
	tests := []struct {
		name    string
		kind    string
		body    string
		wantErr string // "" = valid
	}{
		{"valid review", "review", `{"round":2,"verdict":"CHANGES","findings":[{"id":"R2-1","severity":"should-fix","file":"cmd/bd/x.go","line":42,"summary":"s","fix":"f","failure_scenario":"x"}],"confirmed":["R1-3"],"still_open":["R1-4",{"id":"R1-5","summary":"still"}]}`, ""},
		{"valid code-review", "code-review", `{"findings":[{"id":"C4","severity":"nit","summary":"s"}]}`, ""},
		{"valid triage", "triage", `{"round":1,"decisions":[{"id":"R1-3","decision":"fix","reason":"r"},{"id":"R1-5","decision":"drop","reason":"r"},{"id":"R1-6","decision":"fixed"}]}`, ""},
		{"line as a digit string", "review", `{"findings":[{"id":"R1-1","severity":"nit","summary":"s","line":"42"}]}`, ""},
		{"prose passes", "review", "looks good, two nits", ""},
		{"prose triage passes", "triage", "R1-3 fix, R1-5 drop", ""},
		{"non-object JSON passes", "review", `["R1-1"]`, ""},
		{"string JSON passes", "triage", `"ok"`, ""},
		{"object without record arrays passes", "review", `{"verdict":"APPROVE"}`, ""},
		{"null arrays are absent", "review", `{"findings":null,"confirmed":["R1-1"]}`, ""},
		{"triage object without decisions passes", "triage", `{"findings":[{"id":"bad id"}]}`, ""},
		{"other kinds untouched", "handoff", `{"findings":[{"id":"bad id"}]}`, ""},
		{"empty findings", "review", `{"round":1,"verdict":"APPROVE","findings":[]}`, ""},

		{"findings not an array", "review", `{"findings":{"id":"R1-1"}}`, "invalid review record: findings must be an array"},
		{"confirmed not an array", "code-review", `{"confirmed":"R1-1"}`, "invalid code-review record: confirmed must be an array"},
		{"still_open not an array", "review", `{"still_open":3}`, "still_open must be an array"},
		{"decisions not an array", "triage", `{"decisions":{}}`, "invalid triage record: decisions must be an array"},
		{"round zero", "review", `{"round":0,"findings":[]}`, "round 0 (want a whole number >= 1)"},
		{"round fraction", "triage", `{"round":1.5,"decisions":[]}`, "round 1.5"},
		{"round too large to fold", "review", `{"round":2147483648,"findings":[]}`, "round 2147483648"},
		{"round string", "review", `{"round":"2","findings":[]}`, `round "2"`},
		{"finding not an object", "review", `{"findings":["R1-1"]}`, "finding #1 is not an object"},
		{"finding without id", "review", `{"findings":[{"severity":"nit","summary":"s"}]}`, "finding #1: id is required"},
		{"finding id shape", "review", `{"findings":[{"id":"1-1","severity":"nit","summary":"s"}]}`, `finding #1: id "1-1"`},
		{"finding id with space", "review", `{"findings":[{"id":"R1 3","severity":"nit","summary":"s"}]}`, `id "R1 3"`},
		{"bad severity", "review", `{"findings":[{"id":"R1-3","severity":"major","summary":"s"}]}`, `invalid review record: finding R1-3: severity "major" (want blocking, should-fix or nit)`},
		{"missing severity", "review", `{"findings":[{"id":"R1-3","summary":"s"}]}`, "finding R1-3: severity is required"},
		{"non-string severity", "review", `{"findings":[{"id":"R1-3","severity":2,"summary":"s"}]}`, "finding R1-3: severity 2"},
		{"missing summary", "review", `{"findings":[{"id":"R1-3","severity":"nit"}]}`, "finding R1-3: summary is required"},
		{"blank summary", "review", `{"findings":[{"id":"R1-3","severity":"nit","summary":"  "}]}`, "finding R1-3: summary is required"},
		{"file not a string", "review", `{"findings":[{"id":"R1-3","severity":"nit","summary":"s","file":3}]}`, "finding R1-3: file must be a string"},
		{"line zero", "review", `{"findings":[{"id":"R1-3","severity":"nit","summary":"s","line":0}]}`, "finding R1-3: line 0"},
		{"line fraction", "review", `{"findings":[{"id":"R1-3","severity":"nit","summary":"s","line":4.5}]}`, "finding R1-3: line 4.5"},
		{"line not digits", "review", `{"findings":[{"id":"R1-3","severity":"nit","summary":"s","line":"4a"}]}`, `finding R1-3: line "4a"`},
		{"duplicate ids", "review", `{"findings":[` + okFinding + `,` + okFinding + `]}`, "finding R1-1: id is used twice in this record"},
		{"confirmed bad id", "review", `{"confirmed":["R1-1","nope"]}`, `confirmed #2: id "nope"`},
		{"still_open object without id", "review", `{"still_open":[{"summary":"s"}]}`, "still_open #1: id is required"},
		{"decision not an object", "triage", `{"decisions":["R1-1"]}`, "decision #1 is not an object"},
		{"decision bad id", "triage", `{"decisions":[{"id":"x","decision":"fix"}]}`, `decision #1: id "x"`},
		{"decision unknown", "triage", `{"decisions":[{"id":"R1-1","decision":"maybe"}]}`, `decision R1-1: decision "maybe" (want fix, drop or fixed)`},
		{"decision missing", "triage", `{"decisions":[{"id":"R1-1"}]}`, "decision R1-1: decision is required"},
		{"drop without reason", "triage", `{"decisions":[{"id":"R1-1","decision":"drop"}]}`, "decision R1-1: a drop needs a reason"},
		{"drop with blank reason", "triage", `{"decisions":[{"id":"R1-1","decision":"drop","reason":" "}]}`, "decision R1-1: a drop needs a reason"},
		{"reason not a string", "triage", `{"decisions":[{"id":"R1-1","decision":"fix","reason":4}]}`, "decision R1-1: reason must be a string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateReviewRecord(tt.kind, tt.body)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tt.wantErr != "" && err == nil:
				t.Errorf("want an error containing %q, got none", tt.wantErr)
			case tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr):
				t.Errorf("error %q lacks %q", err, tt.wantErr)
			}
		})
	}
}

// A comment kind may hold a hyphen (code-review); stages and link kinds may not.
func TestCommentKindAllowsAHyphen(t *testing.T) {
	kind, body := splitCommentKind(joinCommentKind("code-review", `{"findings":[]}`))
	if kind != "code-review" || body != `{"findings":[]}` {
		t.Errorf("split = %q, %q", kind, body)
	}
	for _, bad := range []string{"-review", "Code-review", "code review", ""} {
		if k, _ := splitCommentKind(joinCommentKind(bad, "x")); k != "" {
			t.Errorf("kind %q was accepted as %q", bad, k)
		}
	}
	if agentNameRe.MatchString("code-review") {
		t.Error("stage and link-kind names must not accept a hyphen")
	}
}

func TestFoldFindingsEmpty(t *testing.T) {
	rep := foldFindings("x-1", nil)
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"issue_id":"x-1","counts":{"open":0,"fixed":0,"dropped":0},"open_blocking":0,` +
		`"unstructured_reviews":0,"orphans":0,"rounds":[],"findings":[]}`
	if string(b) != want {
		t.Errorf("empty register:\n got %s\nwant %s", b, want)
	}
}

func TestFoldFindingsRaiseAndIgnoreOtherKinds(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "advisor", `{"round":1,"verdict":"CHANGES","findings":[`+
			`{"id":"R1-1","severity":"blocking","file":"a.go","line":42,"summary":"leak","fix":"close it","failure_scenario":"x"},`+
			`{"id":"R1-2","severity":"nit","summary":"typo","line":"7"}]}`),
		findingsComment(2, "handoff", "coder", `{"findings":[{"id":"H1-1","severity":"nit","summary":"not a record"}]}`),
		{Text: `{"findings":[{"id":"P1-1","severity":"nit","summary":"no kind header"}]}`, CreatedAt: findingsT0},
	})
	if len(rep.Findings) != 2 || rep.Counts != (findingCounts{Open: 2}) || rep.OpenBlocking != 1 {
		t.Fatalf("report = %+v", rep)
	}
	f := rep.Findings[0]
	if f.ID != "R1-1" || f.Round != 1 || f.Severity != "blocking" || f.File != "a.go" || f.Line != 42 || f.Summary != "leak" ||
		f.Fix != "close it" || f.Kind != "review" || f.Author != "advisor" || f.RaisedAt != "2026-12-12T10:00:01Z" || f.Status != "open" {
		t.Errorf("R1-1 = %+v", f)
	}
	if len(f.History) != 1 || f.History[0] != (findingEvent{At: "2026-12-12T10:00:01Z", Author: "advisor", Kind: "review", Event: "raised"}) {
		t.Errorf("history = %+v", f.History)
	}
	if rep.Findings[1].Line != 7 {
		t.Errorf("a digit-string line is normalised: %d", rep.Findings[1].Line)
	}
}

func TestFoldFindingsTriage(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "advisor", `{"round":1,"findings":[`+
			`{"id":"R1-1","severity":"blocking","summary":"a"},{"id":"R1-2","severity":"should-fix","summary":"b"},`+
			`{"id":"R1-3","severity":"nit","summary":"c"},{"id":"R1-4","severity":"nit","summary":"d"}]}`),
		findingsComment(2, "triage", "lead", `{"round":1,"decisions":[`+
			`{"id":"R1-1","decision":"fix","reason":"real"},{"id":"R1-2","decision":"fix","reason":"real"},`+
			`{"id":"R1-3","decision":"drop","reason":"style only"},{"id":"R1-4","decision":"fixed"}]}`),
	})
	status := map[string]string{}
	for _, f := range rep.Findings {
		status[f.ID] = f.Status
	}
	if status["R1-1"] != "open" || status["R1-2"] != "open" || status["R1-3"] != "dropped" || status["R1-4"] != "fixed" {
		t.Errorf("statuses = %v", status)
	}
	if rep.Counts != (findingCounts{Open: 2, Fixed: 1, Dropped: 1}) || rep.OpenBlocking != 2 {
		t.Errorf("counts = %+v, open_blocking %d", rep.Counts, rep.OpenBlocking)
	}
	drop := rep.Findings[2]
	if drop.Decision != "drop" || drop.Reason != "style only" || drop.DecidedBy != "lead" || drop.DecidedAt != "2026-12-12T10:00:02Z" {
		t.Errorf("R1-3 decision = %+v", drop)
	}
	if len(drop.History) != 2 || drop.History[1].Event != "drop" || drop.History[1].Kind != "triage" || drop.History[1].Note != "style only" {
		t.Errorf("R1-3 history = %+v", drop.History)
	}
}

func TestFoldFindingsConfirmedAndStillOpen(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "advisor", `{"round":1,"findings":[`+
			`{"id":"R1-1","severity":"blocking","summary":"a"},{"id":"R1-2","severity":"blocking","summary":"b"}]}`),
		findingsComment(2, "triage", "lead", `{"decisions":[{"id":"R1-1","decision":"fix"},{"id":"R1-2","decision":"fix"}]}`),
		// Round 2: R1-1 is confirmed fixed, R1-2 is still wrong, and a new finding is raised.
		findingsComment(3, "review", "advisor", `{"round":2,"confirmed":["R1-1"],"still_open":[{"id":"R1-2","summary":"still leaks"}],`+
			`"findings":[{"id":"R2-1","severity":"should-fix","summary":"new"}]}`),
	})
	by := map[string]reviewFinding{}
	for _, f := range rep.Findings {
		by[f.ID] = f
	}
	if by["R1-1"].Status != "fixed" || by["R1-1"].Decision != "fix" {
		t.Errorf("R1-1 = %+v, want fixed with its decision kept", by["R1-1"])
	}
	r2 := by["R1-2"]
	if r2.Status != "open" || r2.Decision != "fix" || r2.Round != 1 {
		t.Errorf("R1-2 = %+v, want open, decision kept, round 1", r2)
	}
	if last := r2.History[len(r2.History)-1]; last.Event != "still_open" || last.Note != "still leaks" {
		t.Errorf("R1-2 history = %+v", r2.History)
	}
	if by["R2-1"].Round != 2 {
		t.Errorf("R2-1 round = %d", by["R2-1"].Round)
	}
	if len(rep.Rounds) != 2 ||
		rep.Rounds[0] != (findingRound{Round: 1, findingCounts: findingCounts{Open: 1, Fixed: 1}}) ||
		rep.Rounds[1] != (findingRound{Round: 2, findingCounts: findingCounts{Open: 1}}) {
		t.Errorf("rounds = %+v", rep.Rounds)
	}
	if rep.OpenBlocking != 2 {
		t.Errorf("open_blocking = %d, want R1-2 and R2-1", rep.OpenBlocking)
	}
}

func TestFoldFindingsNewestEventWins(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "advisor", `{"findings":[{"id":"R1-1","severity":"nit","summary":"a"}]}`),
		findingsComment(2, "triage", "lead", `{"decisions":[{"id":"R1-1","decision":"drop","reason":"no"}]}`),
		findingsComment(3, "triage", "lead", `{"decisions":[{"id":"R1-1","decision":"fix","reason":"on second thought"}]}`),
	})
	f := rep.Findings[0]
	if f.Status != "open" || f.Decision != "fix" || f.Reason != "on second thought" {
		t.Errorf("a later fix reopens a drop: %+v", f)
	}
	// A confirmation after a drop is the newest event too.
	rep = foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "advisor", `{"findings":[{"id":"R1-1","severity":"nit","summary":"a"}]}`),
		findingsComment(2, "triage", "lead", `{"decisions":[{"id":"R1-1","decision":"drop","reason":"no"}]}`),
		findingsComment(3, "review", "advisor", `{"confirmed":["R1-1"]}`),
	})
	if got := rep.Findings[0].Status; got != "fixed" {
		t.Errorf("status = %s, want fixed", got)
	}
}

func TestFoldFindingsRepostUpdatesButKeepsRound(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "advisor", `{"round":1,"findings":[{"id":"R1-1","severity":"nit","file":"a.go","line":3,"summary":"old","fix":"f"}]}`),
		findingsComment(2, "code-review", "claude", `{"round":4,"findings":[{"id":"R1-1","severity":"blocking","summary":"new"}]}`),
	})
	if len(rep.Findings) != 1 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	f := rep.Findings[0]
	if f.Round != 1 || f.Severity != "blocking" || f.Summary != "new" || f.File != "a.go" || f.Line != 3 || f.Fix != "f" {
		t.Errorf("repost = %+v (newest wins, omitted fields kept, round stays 1)", f)
	}
	if f.Kind != "review" || f.Author != "advisor" || len(f.History) != 2 {
		t.Errorf("kind/author stay those of the first sight; history has both: %+v", f)
	}
}

func TestFoldFindingsRound(t *testing.T) {
	tests := []struct {
		name, body string
		want       int
	}{
		{"record round wins over the id", `{"round":3,"findings":[{"id":"R1-1","severity":"nit","summary":"s"}]}`, 3},
		{"digits of the id", `{"findings":[{"id":"R2-1","severity":"nit","summary":"s"}]}`, 2},
		{"prefix of several letters", `{"findings":[{"id":"CR5-2","severity":"nit","summary":"s"}]}`, 5},
		{"an id with one number names no round", `{"findings":[{"id":"C3","severity":"nit","summary":"s"}]}`, 1},
		{"round zero in the id falls back to 1", `{"findings":[{"id":"R0-4","severity":"nit","summary":"s"}]}`, 1},
		{"default", `{"findings":[{"id":"A7","severity":"nit","summary":"s"}]}`, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := foldFindings("x-1", []findingComment{findingsComment(1, "review", "a", tt.body)})
			if got := rep.Findings[0].Round; got != tt.want {
				t.Errorf("round = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestFoldFindingsOrderedByRoundThenFirstSeen(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "a", `{"round":2,"findings":[{"id":"R2-2","severity":"nit","summary":"s"},{"id":"R2-1","severity":"nit","summary":"s"}]}`),
		findingsComment(2, "code-review", "c", `{"findings":[{"id":"C1","severity":"nit","summary":"s"}]}`),
		findingsComment(3, "review", "a", `{"round":1,"findings":[{"id":"R1-1","severity":"nit","summary":"s"}]}`),
	})
	var ids []string
	for _, f := range rep.Findings {
		ids = append(ids, f.ID)
	}
	if got := strings.Join(ids, " "); got != "C1 R1-1 R2-2 R2-1" {
		t.Errorf("order = %s", got)
	}
}

func TestFoldFindingsOrphans(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "triage", "lead", `{"round":3,"decisions":[{"id":"R3-1","decision":"drop","reason":"r"},{"id":"R3-2","decision":"fix"}]}`),
		findingsComment(2, "review", "a", `{"confirmed":["R9-1"],"still_open":["R9-2"]}`),
	})
	if rep.Orphans != 4 || len(rep.Findings) != 4 {
		t.Fatalf("orphans %d, findings %+v", rep.Orphans, rep.Findings)
	}
	by := map[string]reviewFinding{}
	for _, f := range rep.Findings {
		by[f.ID] = f
	}
	if by["R3-1"].Status != "dropped" || by["R3-2"].Status != "open" || by["R9-1"].Status != "fixed" || by["R9-2"].Status != "open" {
		t.Errorf("statuses = %+v", by)
	}
	if o := by["R3-1"]; o.Summary != "" || o.Severity != "" || o.Round != 3 {
		t.Errorf("orphan = %+v", o)
	}
	if rep.Counts != (findingCounts{Open: 2, Fixed: 1, Dropped: 1}) {
		t.Errorf("counts = %+v", rep.Counts)
	}

	// Raised after its decision: the row stops being an orphan and keeps its status.
	rep = foldFindings("x-1", []findingComment{
		findingsComment(1, "triage", "lead", `{"decisions":[{"id":"R1-1","decision":"drop","reason":"r"}]}`),
		findingsComment(2, "review", "a", `{"findings":[{"id":"R1-1","severity":"nit","summary":"late"}]}`),
	})
	f := rep.Findings[0]
	if rep.Orphans != 0 || f.Status != "dropped" || f.Summary != "late" || f.Author != "a" {
		t.Errorf("late raise: orphans %d, %+v", rep.Orphans, f)
	}
}

func TestFoldFindingsProseIsCounted(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "advisor", "Findings: R1-1 blocking, some prose"),
		findingsComment(2, "code-review", "claude", `["not","an","object"]`),
		findingsComment(3, "review", "advisor", `{"verdict":"APPROVE"}`),
		findingsComment(4, "triage", "lead", "R1-1 fix"),
		findingsComment(5, "review", "advisor", `{"findings":[{"id":"R1-1","severity":"nit","summary":"s"}]}`),
	})
	if rep.UnstructuredReviews != 3 {
		t.Errorf("unstructured_reviews = %d, want 3 (prose triage is not counted)", rep.UnstructuredReviews)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].Status != "open" {
		t.Errorf("findings = %+v", rep.Findings)
	}
}

// TestFoldFindingsPongShapes folds the records the pong dispatcher already posts,
// verbatim: a review hand-off with failure_scenario and a numeric string line, a
// triage with decisions only, and a re-review with confirmed and still_open.
func TestFoldFindingsPongShapes(t *testing.T) {
	rep := foldFindings("pong-1", []findingComment{
		findingsComment(1, "review", "reviewer", `{"round":1,"verdict":"CHANGES","findings":[`+
			`{"id":"R1-1","severity":"blocking","file":"tools/dispatch.ps1","line":120,"summary":"races","failure_scenario":"two lanes","fix":"lock"},`+
			`{"id":"R1-2","severity":"should-fix","file":"tools/slice_log.ps1","line":"8","summary":"drops rows","failure_scenario":"x","fix":"keep"},`+
			`{"id":"R1-3","severity":"nit","file":"README.md","line":1,"summary":"wording","failure_scenario":"","fix":""}],`+
			`"confirmed":[],"still_open":[]}`),
		findingsComment(2, "triage", "lead", `{"round":1,"decisions":[`+
			`{"id":"R1-1","decision":"fix","reason":"real race"},`+
			`{"id":"R1-2","decision":"fix","reason":"yes"},`+
			`{"id":"R1-3","decision":"drop","reason":"not worth it"}]}`),
		findingsComment(3, "review", "reviewer", `{"round":2,"verdict":"CHANGES","findings":[],"confirmed":["R1-1"],"still_open":["R1-2"]}`),
		findingsComment(4, "review", "reviewer", `{"round":3,"verdict":"APPROVE","findings":[],"confirmed":["R1-2"],"still_open":[]}`),
	})
	if rep.Counts != (findingCounts{Fixed: 2, Dropped: 1}) || rep.OpenBlocking != 0 || rep.Orphans != 0 || rep.UnstructuredReviews != 0 {
		t.Errorf("report = %+v", rep)
	}
	if len(rep.Rounds) != 1 || rep.Rounds[0].Round != 1 {
		t.Errorf("rounds = %+v", rep.Rounds)
	}
	if got := rep.Findings[1].Line; got != 8 {
		t.Errorf("R1-2 line = %d", got)
	}
}

func TestFoldFindingsSkipsEntriesWithoutAnId(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "a", `{"findings":[{"severity":"nit","summary":"no id"},"x",{"id":"","summary":"blank"},{"id":"R1-1","severity":"nit","summary":"ok"}]}`),
		findingsComment(2, "triage", "a", `{"decisions":[{"decision":"fix"},{"id":"R1-1","decision":"later"}]}`),
	})
	if len(rep.Findings) != 1 || rep.Findings[0].Status != "open" || rep.Findings[0].Decision != "" {
		t.Errorf("findings = %+v", rep.Findings)
	}
}

func TestPrintFindingsReport(t *testing.T) {
	rep := foldFindings("x-1", []findingComment{
		findingsComment(1, "review", "a", `{"round":1,"findings":[`+
			`{"id":"R1-1","severity":"blocking","file":"cmd/bd/x.go","line":42,"summary":"leak"},`+
			`{"id":"R1-5","severity":"nit","file":"docs/a.md","line":3,"summary":"typo"}]}`),
		findingsComment(2, "triage", "lead", `{"decisions":[{"id":"R1-1","decision":"fixed"},{"id":"R1-5","decision":"drop","reason":"style"}]}`),
		findingsComment(3, "review", "a", `{"round":2,"findings":[{"id":"R2-1","severity":"should-fix","file":"cmd/bd/y.go","line":10,"summary":"slow"}]}`),
		findingsComment(4, "review", "a", "prose"),
	})
	out := captureStdout(t, func() error { printFindingsReport(rep); return nil })
	want := "x-1  3 findings · 1 open (1 blocking/should-fix) · 1 fixed · 1 dropped\n" +
		"Round 1\n" +
		"  R1-1  blocking    fixed    cmd/bd/x.go:42  leak\n" +
		"  R1-5  nit         dropped  docs/a.md:3     typo  (drop: style)\n" +
		"Round 2\n" +
		"  R2-1  should-fix  open     cmd/bd/y.go:10  slow\n" +
		"(1 review comment without structured findings)\n"
	if out != want {
		t.Errorf("text output:\n got:\n%s\nwant:\n%s", out, want)
	}
}

// A finding whose line is not a valid line number shows no line, as bv does
// (pkg/agentdesk/review.go revLine): the finding itself and the record stay.
func TestFoldFindingsDropsAnInvalidLine(t *testing.T) {
	tests := []struct {
		name string
		line string // the raw JSON value of "line"
		want int    // 0 = no line
	}{
		{"2^31", `2147483648`, 0},
		{"2^31-1", `2147483647`, 2147483647},
		{"zero", `0`, 0},
		{"negative", `-1`, 0},
		{"fraction", `1.5`, 0},
		{"digit string", `"12"`, 12},
		{"digit string 2^31-1", `"2147483647"`, 2147483647},
		{"digit string 2^31", `"2147483648"`, 0},
		{"non-digit string", `"4a"`, 0},
		{"whole float", `12.0`, 12},
		{"boolean", `true`, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := foldFindings("x-1", []findingComment{
				findingsComment(1, "review", "a", `{"round":1,"findings":[`+
					`{"id":"R1-1","severity":"blocking","file":"a.go","line":`+tt.line+`,"summary":"s"},`+
					`{"id":"R1-2","severity":"nit","summary":"other"}]}`),
			})
			if len(rep.Findings) != 2 {
				t.Fatalf("the finding must be kept: %+v", rep.Findings)
			}
			f := rep.Findings[0]
			if f.Line != tt.want || f.File != "a.go" || f.Summary != "s" || f.Status != "open" {
				t.Errorf("R1-1 = %+v, want line %d", f, tt.want)
			}
			b, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			if hasLine := strings.Contains(string(b), `"line"`); hasLine != (tt.want != 0) {
				t.Errorf("json %s: line present = %v, want %v", b, hasLine, tt.want != 0)
			}
			out := captureStdout(t, func() error { printFindingsReport(rep); return nil })
			wantLoc := "a.go"
			if tt.want != 0 {
				wantLoc += ":" + strconv.Itoa(tt.want)
			}
			if !strings.Contains(out, "  "+wantLoc+"  ") || (tt.want == 0 && strings.Contains(out, "a.go:")) {
				t.Errorf("text output lacks location %q:\n%s", wantLoc, out)
			}
		})
	}
}

package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

// The strict layer of the review register: checkRegisterBody, the ids check
// and registerPreflight (see comments_findings.go).

func TestCheckRegisterBody(t *testing.T) {
	tests := []struct {
		name    string
		kind    string
		body    string
		wantErr string // "" = accepted
	}{
		{"review record", "review", `{"findings":[{"id":"R1-1","severity":"nit","summary":"s"}]}`, ""},
		{"review with empty findings", "review", `{"round":1,"verdict":"APPROVE","findings":[]}`, ""},
		{"review with only confirmed", "code-review", `{"confirmed":["R1-1"]}`, ""},
		{"triage record", "triage", `{"decisions":[{"id":"R1-1","decision":"fix"}]}`, ""},
		{"surrounding whitespace", "review", "\n  {\"findings\":[]}\n", ""},

		{"prose review", "review", "Looks fine to me, R1-1 fix.", "kind review takes one JSON object (a register record); the body is not JSON: invalid character 'L' looking for beginning of value at line 1, column 1"},
		{"prose code-review", "code-review", "yaml: x", "kind code-review takes one JSON object"},
		{"prose triage", "triage", "R1-1 fix", "kind triage takes one JSON object (a register record); the body is not JSON"},
		{"array", "review", `["R1-1"]`, "the body is a JSON array"},
		{"string", "triage", `"x"`, "the body is a JSON string"},
		{"number", "review", `3`, "the body is a JSON number"},
		{"boolean", "code-review", `true`, "the body is a JSON boolean"},
		{"null", "review", `null`, "the body is a JSON null"},
		{"two objects", "review", `{"findings":[]} {"findings":[]}`, "the body is not JSON: invalid character '{' after top-level value at line 1, column 17"},
		{"broken object on line 3", "review", "{\n  \"findings\": [\n    {\"id\": R1-1}\n  ]\n}", "invalid character 'R' looking for beginning of value at line 3, column 12"},
		{"cut short", "review", "{\"findings\": [", "unexpected end of JSON input at line 1, column 15"},
		{"no record arrays", "review", `{"verdict":"APPROVE"}`, `kind review takes a register record: the object has none of findings, confirmed or still_open (a review with no findings says "findings": [])`},
		{"null arrays are absent", "code-review", `{"findings":null}`, `a code-review with no findings says "findings": []`},
		{"triage without decisions", "triage", `{"findings":[]}`, "kind triage takes a register record: the object has no decisions array"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkRegisterBody(tt.kind, tt.body)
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

func TestJSONSyntaxWhere(t *testing.T) {
	// A multi-byte character before the fault counts as one column.
	err := checkRegisterBody("review", `{"findings":"é", x}`)
	if err == nil || !strings.Contains(err.Error(), "at line 1, column 18") {
		t.Errorf("err = %v, want the column counted in characters", err)
	}
	if err := checkRegisterBody("review", ""); err == nil || !strings.Contains(err.Error(), "unexpected end of JSON input at line 1, column 1") {
		t.Errorf("empty body: %v", err)
	}
}

func TestJSONFileBody(t *testing.T) {
	// The position names the author's own line, blank lines at the top included.
	_, err := jsonFileBody("plan.json", "\n\n  {\n  \"findings\": oops\n}\n")
	if err == nil || !strings.Contains(err.Error(), "--json-file plan.json is not valid JSON: invalid character 'o' looking for beginning of value at line 4, column 15") {
		t.Errorf("err = %v, want line 4, column 15", err)
	}
	// A valid body comes back trimmed.
	body, err := jsonFileBody("plan.json", "\n\n {\"findings\":[]}\n\n")
	if err != nil || body != `{"findings":[]}` {
		t.Errorf("body %q, err %v", body, err)
	}
}

// refsComments is a bead's comments: a review that raised R1-1 and R1-2, a
// code-review that raised C1-1, prose, a triage and an orphan-only review.
func refsComments() []findingComment {
	return []findingComment{
		findingsComment(1, "review", "advisor", `{"round":1,"findings":[{"id":"R1-1","severity":"blocking","summary":"a"},{"id":"R1-2","severity":"nit","summary":"b"}]}`),
		findingsComment(2, "code-review", "claude", `{"findings":[{"id":"C1-1","severity":"nit","summary":"c"}]}`),
		findingsComment(3, "review", "advisor", "looks fine"),
		findingsComment(4, "triage", "lead", `{"decisions":[{"id":"R1-9","decision":"fix"}]}`),
		findingsComment(5, "review", "advisor", `{"still_open":["R2-4"]}`),
	}
}

func TestUnknownRefsError(t *testing.T) {
	tests := []struct {
		name     string
		kind     string
		body     string
		comments []findingComment
		want     []string // substrings; nil = accepted
	}{
		{"known confirmed and still_open", "review", `{"confirmed":["R1-1"],"still_open":[{"id":"R1-2","summary":"x"}]}`, refsComments(), nil},
		{"a review confirms a code-review finding", "review", `{"confirmed":["C1-1"]}`, refsComments(), nil},
		{"triage names R and C ids", "triage", `{"decisions":[{"id":"R1-1","decision":"fix"},{"id":"C1-1","decision":"drop","reason":"r"}]}`, refsComments(), nil},
		{"a pure raise has no refs", "review", `{"findings":[{"id":"R9-9","severity":"nit","summary":"s"}]}`, nil, nil},
		{"unknown confirmed and still_open", "review", `{"confirmed":["R1-7"],"still_open":["R2-3"]}`, refsComments(), []string{
			"invalid review record: confirmed R1-7, still_open R2-3 name no finding raised on bd-a1 (raised: R1-1, R1-2, C1-1)"}},
		{"unknown decision", "triage", `{"decisions":[{"id":"R1-9","decision":"fix"}]}`, refsComments(), []string{
			"invalid triage record: decision R1-9 names no finding raised on bd-a1 (raised: R1-1, R1-2, C1-1)"}},
		{"an id seen only in a triage or a still_open is not raised", "triage", `{"decisions":[{"id":"R2-4","decision":"fix"}]}`, refsComments(), []string{"decision R2-4 names no finding"}},
		{"its own findings do not satisfy its own confirmed", "review", `{"findings":[{"id":"R3-1","severity":"nit","summary":"s"}],"confirmed":["R3-1"]}`, refsComments(), []string{"confirmed R3-1 names no finding"}},
		{"each id once, in record order", "triage", `{"decisions":[{"id":"R5-2","decision":"fix"},{"id":"R5-1","decision":"fix"},{"id":"R5-2","decision":"fixed"}]}`, refsComments(), []string{
			"decision R5-2, decision R5-1 name no finding"}},
		{"no finding raised yet", "triage", `{"decisions":[{"id":"R1-1","decision":"fix"}]}`, nil, []string{"(no finding is raised on bd-a1 yet)"}},
		{"prose reviews are named when nothing is raised", "triage", `{"decisions":[{"id":"R1-1","decision":"fix"}]}`, []findingComment{
			findingsComment(1, "review", "advisor", "prose one"), findingsComment(2, "code-review", "claude", "prose two"), findingsComment(3, "triage", "lead", "prose three")},
			[]string{"(no finding is raised on bd-a1 yet); its 2 review comments cannot be read as a register record, so post the review again as a JSON record first"}},
		{"only some ids are listed", "review", `{"confirmed":["Z1-1"]}`, manyRaised(25), []string{"R1-20, ...)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := unknownRefsError(tt.kind, "bd-a1", registerRefs(tt.kind, tt.body), tt.comments)
			if tt.want == nil {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want an error containing %q, got none", tt.want)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

func manyRaised(n int) []findingComment {
	var items []string
	for i := 1; i <= n; i++ {
		items = append(items, `{"id":"R1-`+strconv.Itoa(i)+`","severity":"nit","summary":"s"}`)
	}
	return []findingComment{findingsComment(1, "review", "advisor", `{"findings":[`+strings.Join(items, ",")+`]}`)}
}

// fakeRegisterReader answers Get with the comments it holds and counts reads.
type fakeRegisterReader struct {
	issueops.Reader
	comments []*types.Comment
	missing  bool
	err      error
	gets     int
}

func (f *fakeRegisterReader) Get(_ context.Context, _ issueops.GetRequest) (*issueops.IssueDetails, error) {
	f.gets++
	if f.err != nil {
		return nil, f.err
	}
	if f.missing {
		return nil, nil
	}
	return &issueops.IssueDetails{Comments: f.comments}, nil
}

func typesComments(in []findingComment) []*types.Comment {
	out := make([]*types.Comment, 0, len(in))
	for _, c := range in {
		out = append(out, &types.Comment{Text: c.Text, Author: c.Author, CreatedAt: c.CreatedAt})
	}
	return out
}

func TestRegisterPreflight(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T, mode string) *fakeRegisterReader {
		t.Helper()
		initConfigForTest(t)
		if mode != "" {
			config.Set(cfgReviewRegisterCheck, mode)
		}
		return &fakeRegisterReader{comments: typesComments(refsComments())}
	}
	preflight := func(rd *fakeRegisterReader, text string) (string, error) {
		var err error
		out := captureStderr(t, func() {
			err = registerPreflight(ctx, func() (issueops.Reader, error) { return rd, nil }, "bd-a1", text)
		})
		return out, err
	}
	good := joinCommentKind("triage", `{"decisions":[{"id":"R1-1","decision":"fix"}]}`)
	prose := joinCommentKind("review", "Looks fine to me")
	unknown := joinCommentKind("triage", `{"decisions":[{"id":"R7-7","decision":"fix"}]}`)

	t.Run("other kinds and plain comments are not read", func(t *testing.T) {
		rd := setup(t, "")
		for _, text := range []string{"plain", joinCommentKind("handoff", "prose"), joinCommentKind("tokens", `{"findings":[{"id":"bad id"}]}`)} {
			if _, err := preflight(rd, text); err != nil {
				t.Errorf("%q: %v", text, err)
			}
		}
		if rd.gets != 0 {
			t.Errorf("reads = %d, want 0", rd.gets)
		}
	})

	t.Run("error mode accepts known ids and refuses the rest", func(t *testing.T) {
		rd := setup(t, "")
		if out, err := preflight(rd, good); err != nil || out != "" {
			t.Errorf("known id: err %v, stderr %q", err, out)
		}
		if _, err := preflight(rd, unknown); err == nil || !strings.Contains(err.Error(), "decision R7-7 names no finding raised on bd-a1") {
			t.Errorf("unknown id: %v", err)
		}
		if _, err := preflight(rd, prose); err == nil || !strings.Contains(err.Error(), "kind review takes one JSON object") {
			t.Errorf("prose: %v", err)
		}
		if _, err := preflight(rd, joinCommentKind("review", `{"verdict":"APPROVE"}`)); err == nil || !strings.Contains(err.Error(), `"findings": []`) {
			t.Errorf("bare verdict: %v", err)
		}
		// The structural check still runs, and first.
		if _, err := preflight(rd, joinCommentKind("review", `{"findings":[{"id":"R1-3","severity":"major","summary":"x"}]}`)); err == nil || !strings.Contains(err.Error(), `severity "major"`) {
			t.Errorf("structural: %v", err)
		}
	})

	t.Run("a pure raise reads nothing", func(t *testing.T) {
		rd := setup(t, "")
		if _, err := preflight(rd, joinCommentKind("review", `{"findings":[{"id":"R9-1","severity":"nit","summary":"s"}]}`)); err != nil {
			t.Error(err)
		}
		if rd.gets != 0 {
			t.Errorf("reads = %d, want 0", rd.gets)
		}
	})

	t.Run("a read failure and a missing bead are errors", func(t *testing.T) {
		rd := setup(t, "")
		rd.err = errors.New("boom")
		if _, err := preflight(rd, good); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Errorf("read failure: %v", err)
		}
		rd.err, rd.missing = nil, true
		if _, err := preflight(rd, good); err == nil || !strings.Contains(err.Error(), "bd-a1 not found") {
			t.Errorf("missing: %v", err)
		}
	})

	t.Run("warn stores and reports", func(t *testing.T) {
		rd := setup(t, "warn")
		for _, text := range []string{prose, unknown, joinCommentKind("review", `["R1-1"]`)} {
			out, err := preflight(rd, text)
			if err != nil || !strings.Contains(out, "warning: ") || !strings.Contains(out, "(stored anyway: review.register-check is warn)") {
				t.Errorf("%q: err %v, stderr %q", text, err, out)
			}
		}
		if out, err := preflight(rd, good); err != nil || out != "" {
			t.Errorf("good record: err %v, stderr %q", err, out)
		}
		// Field validation is not softened.
		if _, err := preflight(rd, joinCommentKind("review", `{"findings":[{"id":"R1-3","severity":"major","summary":"x"}]}`)); err == nil {
			t.Error("warn must keep refusing a malformed record")
		}
	})

	t.Run("none is the lenient behaviour", func(t *testing.T) {
		rd := setup(t, "none")
		for _, text := range []string{prose, unknown, joinCommentKind("review", `{"verdict":"APPROVE"}`)} {
			if out, err := preflight(rd, text); err != nil || out != "" {
				t.Errorf("%q: err %v, stderr %q", text, err, out)
			}
		}
		if rd.gets != 0 {
			t.Errorf("reads = %d, want 0", rd.gets)
		}
	})

	t.Run("an unknown value reads as error", func(t *testing.T) {
		rd := setup(t, " Bogus ")
		if _, err := preflight(rd, prose); err == nil {
			t.Error("want the strict default")
		}
	})
}

func TestReviewRegisterCheckMode(t *testing.T) {
	for mode, want := range map[string]string{"": "error", "error": "error", "WARN": "warn", " none ": "none", "x": "error"} {
		initConfigForTest(t)
		if mode != "" {
			config.Set(cfgReviewRegisterCheck, mode)
		}
		if got := reviewRegisterCheck(); got != want {
			t.Errorf("mode %q = %q, want %q", mode, got, want)
		}
	}
}

// The ids check and the register fold must agree on what is raised.
func TestRaisedFindingsMatchTheFold(t *testing.T) {
	comments := refsComments()
	ids, set, unreadable := raisedFindings(comments)
	rep := foldFindings("bd-a1", comments)
	var folded []string
	for _, f := range rep.Findings {
		if f.Kind != "" { // raised rows carry the kind of their raise; orphans do not
			folded = append(folded, f.ID)
		}
	}
	if len(ids) != len(folded) || len(set) != len(folded) {
		t.Fatalf("raised %v, folded raised rows %v", ids, folded)
	}
	for _, id := range folded {
		if !set[id] {
			t.Errorf("fold raised %s, the ids check did not", id)
		}
	}
	if unreadable != rep.UnstructuredReviews {
		t.Errorf("unreadable %d, unstructured_reviews %d", unreadable, rep.UnstructuredReviews)
	}
}

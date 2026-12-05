package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/config"
	storageissueops "github.com/steveyegge/beads/internal/storage/issueops"
	"github.com/steveyegge/beads/internal/types"
)

// choiceTestCmd is a command carrying the choice flags, parsed from args.
func choiceTestCmd(t *testing.T, clearable bool, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "x"}
	registerChoiceFlags(cmd, clearable)
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("ParseFlags(%v): %v", args, err)
	}
	return cmd
}

func TestChoiceFlagEdits(t *testing.T) {
	t.Run("choices with a recommended letter", func(t *testing.T) {
		cmd := choiceTestCmd(t, true, "--choice", " Keep the mask ", "--choice", "Drop it", "--recommended", "B")
		set, unset, touched, err := choiceFlagEdits(cmd)
		if err != nil || !touched {
			t.Fatalf("err %v touched %v", err, touched)
		}
		var got []issueChoice
		if err := json.Unmarshal(set[metaChoices], &got); err != nil {
			t.Fatal(err)
		}
		want := []issueChoice{{Key: "a", Text: "Keep the mask"}, {Key: "b", Text: "Drop it", Recommended: true}}
		if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("choices = %+v, want %+v", got, want)
		}
		if len(set) != 1 || len(unset) != 1 || unset[0] != metaFreeText {
			t.Errorf("set %v unset %v: writing choices must drop free_text", set, unset)
		}
	})
	t.Run("recommended as a number", func(t *testing.T) {
		cmd := choiceTestCmd(t, true, "--choice", "A1", "--choice", "B1", "--choice", "C1", "--recommended", "3")
		set, _, _, err := choiceFlagEdits(cmd)
		if err != nil {
			t.Fatal(err)
		}
		var got []issueChoice
		_ = json.Unmarshal(set[metaChoices], &got)
		if !got[2].Recommended || got[0].Recommended || got[1].Recommended {
			t.Errorf("choices = %+v, want only c recommended", got)
		}
	})
	t.Run("free text", func(t *testing.T) {
		set, unset, touched, err := choiceFlagEdits(choiceTestCmd(t, true, "--free-text"))
		if err != nil || !touched {
			t.Fatalf("err %v touched %v", err, touched)
		}
		if string(set[metaFreeText]) != "true" || len(set) != 1 || len(unset) != 1 || unset[0] != metaChoices {
			t.Errorf("set %v unset %v", set, unset)
		}
	})
	t.Run("clear", func(t *testing.T) {
		set, unset, touched, err := choiceFlagEdits(choiceTestCmd(t, true, "--clear-choices"))
		if err != nil || !touched || len(set) != 0 || len(unset) != 2 {
			t.Errorf("set %v unset %v touched %v err %v", set, unset, touched, err)
		}
	})
	t.Run("no flags", func(t *testing.T) {
		set, unset, touched, err := choiceFlagEdits(choiceTestCmd(t, true))
		if err != nil || touched || set != nil || unset != nil {
			t.Errorf("set %v unset %v touched %v err %v", set, unset, touched, err)
		}
	})
	t.Run("a command without --clear-choices", func(t *testing.T) {
		if _, _, touched, err := choiceFlagEdits(choiceTestCmd(t, false)); err != nil || touched {
			t.Errorf("touched %v err %v", touched, err)
		}
	})

	errCases := []struct {
		name string
		args []string
		want string
	}{
		{"one choice", []string{"--choice", "only"}, "at least two"},
		{"nine choices", []string{"--choice", "1", "--choice", "2", "--choice", "3", "--choice", "4", "--choice", "5", "--choice", "6", "--choice", "7", "--choice", "8", "--choice", "9"}, "at most 8"},
		{"blank choice", []string{"--choice", "ok", "--choice", "  "}, "cannot be empty"},
		{"recommended alone", []string{"--recommended", "a"}, "--recommended needs --choice in the same command"},
		{"recommended out of range", []string{"--choice", "x", "--choice", "y", "--recommended", "c"}, "names no choice"},
		{"recommended zero", []string{"--choice", "x", "--choice", "y", "--recommended", "0"}, "names no choice"},
		{"free text with choices", []string{"--free-text", "--choice", "x", "--choice", "y"}, "--free-text cannot be combined"},
		{"free text with recommended", []string{"--free-text", "--recommended", "a"}, "--free-text cannot be combined"},
		{"clear with choices", []string{"--clear-choices", "--choice", "x", "--choice", "y"}, "--clear-choices cannot be combined"},
		{"clear with free text", []string{"--clear-choices", "--free-text"}, "--clear-choices cannot be combined"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := choiceFlagEdits(choiceTestCmd(t, true, tc.args...))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

// TestRecommendedAloneErrorWording: only bd update can replace choices, so only
// its error says so.
func TestRecommendedAloneErrorWording(t *testing.T) {
	_, _, _, err := choiceFlagEdits(choiceTestCmd(t, false, "--recommended", "a"))
	if err == nil || !strings.Contains(err.Error(), "--recommended needs --choice in the same command") {
		t.Fatalf("create: err = %v", err)
	}
	if strings.Contains(err.Error(), "replaced") {
		t.Errorf("create error %q mentions replacing choices", err)
	}
	_, _, _, err = choiceFlagEdits(choiceTestCmd(t, true, "--recommended", "a"))
	if err == nil || !strings.Contains(err.Error(), "the choices are replaced as a whole") {
		t.Errorf("update: err = %v, want the replaced-as-a-whole clause", err)
	}
}

// TestApplyChoicesOnCreateDropsExclusiveKey: the choice flags unset the key they
// exclude, even when --metadata brought it in.
func TestApplyChoicesOnCreateDropsExclusiveKey(t *testing.T) {
	initConfigForTest(t)
	cases := []struct {
		name     string
		args     []string
		base     string
		wantKey  string
		wantGone string
	}{
		{"choices drop free_text", []string{"--choice", "x", "--choice", "y"}, `{"free_text":true,"other":1}`, metaChoices, metaFreeText},
		{"free text drops choices", []string{"--free-text"}, `{"choices":[{"key":"a","text":"x"},{"key":"b","text":"y"}],"other":1}`, metaFreeText, metaChoices},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := applyChoicesOnCreate(choiceTestCmd(t, false, tc.args...), "", nil, json.RawMessage(tc.base))
			if err != nil {
				t.Fatal(err)
			}
			m := metadataMap(got)
			if _, ok := m[tc.wantKey]; !ok {
				t.Errorf("metadata %s lacks %s", got, tc.wantKey)
			}
			if _, ok := m[tc.wantGone]; ok {
				t.Errorf("metadata %s still has %s", got, tc.wantGone)
			}
			if _, ok := m["other"]; !ok {
				t.Errorf("metadata %s lost an unrelated key", got)
			}
		})
	}
}

func TestIssueChoices(t *testing.T) {
	cases := []struct {
		name     string
		meta     string
		n        int
		freeText bool
	}{
		{"none", ``, 0, false},
		{"choices", `{"choices":[{"key":"a","text":"Yes"},{"key":"b","text":"No","recommended":true}]}`, 2, false},
		{"free text", `{"free_text":true}`, 0, true},
		{"both", `{"choices":[{"key":"a","text":"Yes"},{"key":"b","text":"No"}],"free_text":true}`, 2, true},
		{"one entry is absent", `{"choices":[{"key":"a","text":"Yes"}]}`, 0, false},
		{"nine entries are absent", `{"choices":[{"text":"1"},{"text":"2"},{"text":"3"},{"text":"4"},{"text":"5"},{"text":"6"},{"text":"7"},{"text":"8"},{"text":"9"}]}`, 0, false},
		{"blank text is absent", `{"choices":[{"text":"Yes"},{"text":" "}]}`, 0, false},
		{"not an array", `{"choices":"yes or no"}`, 0, false},
		{"free_text not a bool", `{"free_text":"yes"}`, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			choices, freeText := issueChoices(json.RawMessage(tc.meta))
			if len(choices) != tc.n || freeText != tc.freeText {
				t.Errorf("issueChoices(%s) = %d choices, free text %v; want %d, %v", tc.meta, len(choices), freeText, tc.n, tc.freeText)
			}
		})
	}
	choices, _ := issueChoices(json.RawMessage(`{"choices":[{"text":"Yes"},{"text":"No"}]}`))
	if choices[0].Key != "a" || choices[1].Key != "b" {
		t.Errorf("missing keys should default to letters: %+v", choices)
	}
}

func TestChoicesMissing(t *testing.T) {
	initConfigForTest(t)
	declared := json.RawMessage(`{"choices":[{"key":"a","text":"Yes"},{"key":"b","text":"No"}]}`)
	cases := []struct {
		name   string
		labels []string
		meta   json.RawMessage
		want   bool
	}{
		{"decision without answers", []string{"needs-decision"}, nil, true},
		{"decision with choices", []string{"needs-decision"}, declared, false},
		{"decision with free text", []string{"needs-decision"}, json.RawMessage(`{"free_text":true}`), false},
		{"other awaiting labels are not checked", []string{"needs-design", "needs-spec", "needs-playtest"}, nil, false},
		{"no label", []string{"bug"}, nil, false},
	}
	for _, tc := range cases {
		if got := choicesMissing(tc.labels, tc.meta); got != tc.want {
			t.Errorf("%s: choicesMissing = %v, want %v", tc.name, got, tc.want)
		}
	}

	config.Set(cfgChoicesLabels, []string{"needs-design"})
	if !choicesMissing([]string{"needs-design"}, nil) || choicesMissing([]string{"needs-decision"}, nil) {
		t.Error("choices.labels should replace the default needs-decision")
	}
}

func TestCheckChoicesModes(t *testing.T) {
	labels := []string{"needs-decision"}
	run := func(mode string) (string, error) {
		initConfigForTest(t)
		if mode != "" {
			config.Set(cfgChoicesOnMissing, mode)
		}
		var err error
		out := captureStderr(t, func() { err = checkChoices("bd-1", labels, nil) })
		return out, err
	}

	for _, mode := range []string{"", "warn", "bogus"} {
		out, err := run(mode)
		if err != nil {
			t.Errorf("mode %q: err = %v, want a warning only", mode, err)
		}
		for _, want := range []string{"warning: bd-1 carries needs-decision but has no --choice or --free-text", "choices.on-missing: error refuses this"} {
			if !strings.Contains(out, want) {
				t.Errorf("mode %q: stderr %q lacks %q", mode, out, want)
			}
		}
	}
	if out, err := run("error"); err == nil || !strings.Contains(err.Error(), "bd-1 carries needs-decision but has no --choice or --free-text") || out != "" {
		t.Errorf("error mode: err = %v, stderr %q", err, out)
	}
	if out, err := run("none"); err != nil || out != "" {
		t.Errorf("none mode: err = %v, stderr %q", err, out)
	}

	initConfigForTest(t)
	if out := captureStderr(t, func() { _ = checkChoices("", labels, nil) }); !strings.Contains(out, "warning: the new bead carries") {
		t.Errorf("a create has no id yet: %q", out)
	}
	prev := jsonOutput
	jsonOutput = true
	defer func() { jsonOutput = prev }()
	if out := captureStderr(t, func() { _ = checkChoices("bd-1", labels, nil) }); out != "" {
		t.Errorf("--json must stay quiet, got %q", out)
	}
}

func TestCheckChoicesOnUpdate(t *testing.T) {
	initConfigForTest(t)
	config.Set(cfgChoicesOnMissing, "error")
	declared := json.RawMessage(`{"choices":[{"key":"a","text":"Yes"},{"key":"b","text":"No"}]}`)
	two := choiceEdits{set: map[string]json.RawMessage{metaChoices: json.RawMessage(`[{"key":"a","text":"x"},{"key":"b","text":"y"}]`)}, unset: []string{metaFreeText}, touched: true}
	clearAll := choiceEdits{unset: []string{metaChoices, metaFreeText}, touched: true}
	setLabels := func(l ...string) *[]string { return &l }

	cases := []struct {
		name    string
		labels  []string
		meta    json.RawMessage
		add     []string
		remove  []string
		replace *[]string
		edits   choiceEdits
		wantErr bool
	}{
		{"unrelated edit of an old question never trips", []string{"needs-decision"}, nil, nil, nil, nil, choiceEdits{}, false},
		{"removing a label never trips", []string{"needs-decision", "x"}, nil, nil, []string{"x"}, nil, choiceEdits{}, false},
		{"adding the label without answers is refused", []string{"task"}, nil, []string{"needs-decision"}, nil, nil, choiceEdits{}, true},
		{"adding the label with choices is fine", []string{"task"}, nil, []string{"needs-decision"}, nil, nil, two, false},
		{"adding the label to a bead that already declares", []string{"task"}, declared, []string{"needs-decision"}, nil, nil, choiceEdits{}, false},
		{"setting the labels without answers is refused", []string{"task"}, nil, nil, nil, setLabels("needs-decision"), choiceEdits{}, true},
		{"setting labels that drop the question is fine", []string{"needs-decision"}, nil, nil, nil, setLabels("task"), choiceEdits{}, false},
		{"clearing the choices of a question is refused", []string{"needs-decision"}, declared, nil, nil, nil, clearAll, true},
		{"clearing the choices of a plain bead is fine", []string{"task"}, declared, nil, nil, nil, clearAll, false},
		{"replacing choices is fine", []string{"needs-decision"}, declared, nil, nil, nil, two, false},
		{"an unrelated label added to an old question is fine", []string{"needs-decision"}, nil, []string{"x"}, nil, nil, choiceEdits{}, false},
		{"re-adding the label an old question carries is fine", []string{"needs-decision"}, nil, []string{"needs-decision"}, nil, nil, choiceEdits{}, false},
		{"setting labels that keep an old question's label is fine", []string{"needs-decision"}, nil, nil, nil, setLabels("needs-decision", "other"), choiceEdits{}, false},
		{"add and remove in one command", []string{"needs-decision"}, declared, []string{"x"}, []string{"needs-decision"}, nil, choiceEdits{}, false},
	}
	for _, tc := range cases {
		err := checkChoicesOnUpdate("bd-1", tc.labels, tc.meta, tc.add, tc.remove, tc.replace, tc.edits)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, want error %v", tc.name, err, tc.wantErr)
		}
	}
}

// buildUpdatePatch ranges over a map, so two metadata edits that both write the
// patch's Set must merge rather than let the later case win.
func TestBuildUpdatePatchMergesMetadataSets(t *testing.T) {
	for i := 0; i < 50; i++ {
		patch, err := buildUpdatePatch(map[string]interface{}{
			storageissueops.OpSetMetadata: []string{"stage=code"},
			opSetMetadataRaw:              map[string]json.RawMessage{metaChoices: json.RawMessage(`[]`)},
			"title":                       "t",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := patch.Metadata.Set[metaChoices]; !ok || len(patch.Metadata.Set) != 2 || !patch.Title.Set {
			t.Fatalf("patch = %+v", patch)
		}
	}
	if _, err := buildUpdatePatch(map[string]interface{}{opSetMetadataRaw: "not a map"}); err == nil {
		t.Error("a raw metadata edit of the wrong type must be refused")
	}
}

func TestFormatChoicesBlock(t *testing.T) {
	withChoices := &types.Issue{Metadata: json.RawMessage(`{"choices":[{"key":"a","text":"Keep the mask","recommended":true},{"key":"b","text":"Drop it"}]}`)}
	got := formatChoicesBlock(withChoices)
	for _, want := range []string{"CHOICES:", "(a) Keep the mask  [recommended]", "(b) Drop it\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("block %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "(b) Drop it  [recommended]") {
		t.Errorf("only a is recommended: %q", got)
	}
	if got := formatChoicesBlock(&types.Issue{Metadata: json.RawMessage(`{"free_text":true}`)}); !strings.Contains(got, "ANSWER:") || !strings.Contains(got, "free text") {
		t.Errorf("free text block = %q", got)
	}
	for _, meta := range []string{``, `{"approval":"pending"}`, `{"choices":[{"text":"only"}]}`} {
		if got := formatChoicesBlock(&types.Issue{Metadata: json.RawMessage(meta)}); got != "" {
			t.Errorf("metadata %q rendered %q, want nothing", meta, got)
		}
	}
}

func TestRunLintFlagsQuestionsWithoutAnswers(t *testing.T) {
	initConfigForTest(t)
	prev := jsonOutput
	jsonOutput = true
	defer func() { jsonOutput = prev }()

	issues := []*types.Issue{
		{ID: "bd-1", Title: "no answers", IssueType: types.TypeChore, Labels: []string{"needs-decision"}},
		{ID: "bd-2", Title: "has choices", IssueType: types.TypeChore, Labels: []string{"needs-decision"}, Metadata: json.RawMessage(`{"choices":[{"key":"a","text":"x"},{"key":"b","text":"y"}]}`)},
		{ID: "bd-3", Title: "free text", IssueType: types.TypeChore, Labels: []string{"needs-decision"}, Metadata: json.RawMessage(`{"free_text":true}`)},
		{ID: "bd-4", Title: "not a question", IssueType: types.TypeChore},
	}
	// strict mode must not change what lint reports: it always warns.
	config.Set(cfgChoicesOnMissing, "none")
	out, err := captureStdoutWithError(t, func() error { return runLint(issues) })
	if err != nil {
		t.Fatalf("runLint with JSON output: %v", err)
	}
	var report struct {
		Total   int `json:"total"`
		Issues  int `json:"issues"`
		Results []LintResult
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decoding %q: %v", out, err)
	}
	if report.Issues != 1 || report.Total != 1 || len(report.Results) != 1 || report.Results[0].ID != "bd-1" {
		t.Fatalf("report = %+v", report)
	}
	if got := report.Results[0].Missing; len(got) != 1 || got[0] != lintChoicesHeading {
		t.Errorf("missing = %v", got)
	}
}

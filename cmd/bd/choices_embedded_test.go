//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestEmbeddedChoices drives --choice / --recommended / --free-text and the
// choices.on-missing check through the bd binary: create, update (replace, swap,
// clear), show, the context bundle and lint.
func TestEmbeddedChoices(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "ch")

	run := func(t *testing.T, args ...string) (string, string, error) {
		t.Helper()
		cmd := exec.Command(bd, args...)
		cmd.Dir = dir
		cmd.Env = bdEnv(dir)
		stdout, stderr, err := runCommandBuffers(t, cmd)
		return stdout.String(), stderr.String(), err
	}
	ok := func(t *testing.T, args ...string) string {
		t.Helper()
		out, errOut, err := run(t, args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, out, errOut)
		}
		return out
	}
	fails := func(t *testing.T, args ...string) string {
		t.Helper()
		out, errOut, err := run(t, args...)
		if err == nil {
			t.Fatalf("bd %s succeeded, want failure\nstdout:\n%s", strings.Join(args, " "), out)
		}
		return out + errOut
	}
	// metadataOf reads an issue's metadata object through bd show --json.
	metadataOf := func(t *testing.T, id string) map[string]json.RawMessage {
		t.Helper()
		raw := ok(t, "show", id, "--json")
		var list []struct {
			Metadata map[string]json.RawMessage `json:"metadata"`
		}
		if err := json.Unmarshal([]byte(raw[strings.IndexAny(raw, "[{"):]), &list); err != nil {
			var one struct {
				Metadata map[string]json.RawMessage `json:"metadata"`
			}
			if err2 := json.Unmarshal([]byte(raw[strings.IndexAny(raw, "[{"):]), &one); err2 != nil {
				t.Fatalf("decoding %q: %v", raw, err)
			}
			return one.Metadata
		}
		if len(list) != 1 {
			t.Fatalf("show %s --json = %d issues", id, len(list))
		}
		return list[0].Metadata
	}
	choicesOf := func(t *testing.T, id string) []issueChoice {
		t.Helper()
		raw, present := metadataOf(t, id)[metaChoices]
		if !present {
			return nil
		}
		var choices []issueChoice
		if err := json.Unmarshal(raw, &choices); err != nil {
			t.Fatalf("choices of %s = %s: %v", id, raw, err)
		}
		return choices
	}
	hasKey := func(t *testing.T, id, key string) bool {
		t.Helper()
		_, present := metadataOf(t, id)[key]
		return present
	}

	t.Run("create_with_choices", func(t *testing.T) {
		q := bdCreate(t, bd, dir, "Mask or no mask?", "--type", "task", "--label", "needs-decision",
			"--choice", "Keep the mask", "--choice", "Drop it", "--recommended", "a")
		choices := choicesOf(t, q.ID)
		if len(choices) != 2 || choices[0] != (issueChoice{Key: "a", Text: "Keep the mask", Recommended: true}) || choices[1] != (issueChoice{Key: "b", Text: "Drop it"}) {
			t.Errorf("choices = %+v", choices)
		}
		if hasKey(t, q.ID, metaFreeText) {
			t.Error("free_text written beside choices")
		}
		show := ok(t, "show", q.ID)
		for _, want := range []string{"CHOICES:", "(a) Keep the mask  [recommended]", "(b) Drop it"} {
			if !strings.Contains(show, want) {
				t.Errorf("bd show lacks %q:\n%s", want, show)
			}
		}
		var bundle struct {
			Choices  []issueChoice `json:"choices"`
			FreeText bool          `json:"free_text"`
			Metadata map[string]string
		}
		if err := json.Unmarshal([]byte(ok(t, "show", q.ID, "--context", "--json")), &bundle); err != nil {
			t.Fatal(err)
		}
		if len(bundle.Choices) != 2 || !bundle.Choices[0].Recommended || bundle.FreeText {
			t.Errorf("context choices = %+v free text %v", bundle.Choices, bundle.FreeText)
		}
		if _, dup := bundle.Metadata[metaChoices]; dup {
			t.Errorf("context repeats choices in its raw metadata: %v", bundle.Metadata)
		}
		if text := ok(t, "show", q.ID, "--context"); !strings.Contains(text, "## choices") || !strings.Contains(text, "(a) Keep the mask  [recommended]") {
			t.Errorf("context text lacks the choices:\n%s", text)
		}
	})

	t.Run("create_free_text", func(t *testing.T) {
		q := bdCreate(t, bd, dir, "Which name?", "--type", "task", "--label", "needs-decision", "--free-text")
		if raw := metadataOf(t, q.ID)[metaFreeText]; string(raw) != "true" {
			t.Errorf("free_text = %s", raw)
		}
		if len(choicesOf(t, q.ID)) != 0 {
			t.Error("choices written beside free_text")
		}
		if show := ok(t, "show", q.ID); !strings.Contains(show, "ANSWER:") || !strings.Contains(show, "free text") || strings.Contains(show, "CHOICES:") {
			t.Errorf("bd show:\n%s", show)
		}
	})

	t.Run("create_refusals", func(t *testing.T) {
		for _, bad := range [][]string{
			{"--choice", "only one"},
			{"--recommended", "a"},
			{"--free-text", "--choice", "x", "--choice", "y"},
			{"--choice", "x", "--choice", "y", "--recommended", "3"},
			{"--choice", "x", "--choice", ""},
		} {
			fails(t, append([]string{"create", "Bad", "--type", "task"}, bad...)...)
		}
		// The batch routes take their own per-issue fields.
		plan := t.TempDir() + "/plan.md"
		if err := os.WriteFile(plan, []byte("## One\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if out := fails(t, "create", "--file", plan, "--choice", "x", "--choice", "y"); !strings.Contains(out, "--choice is not valid with --file") {
			t.Errorf("--file with --choice: %s", out)
		}
	})

	t.Run("warns_and_errors_when_a_question_declares_nothing", func(t *testing.T) {
		// Default mode warns on stderr, still creates, and stays quiet under --json.
		out, errOut, err := run(t, "create", "Unstructured", "--type", "task", "--label", "needs-decision")
		if err != nil {
			t.Fatalf("create in warn mode failed: %v\n%s%s", err, out, errOut)
		}
		for _, want := range []string{"warning: the new bead carries needs-decision but has no --choice or --free-text", "choices.on-missing: error refuses this"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("stderr lacks %q:\n%s", want, errOut)
			}
		}
		if _, jsonErr, err := run(t, "create", "Unstructured json", "--type", "task", "--label", "needs-decision", "--json"); err != nil || strings.Contains(jsonErr, "warning:") {
			t.Errorf("--json create: err %v stderr %q", err, jsonErr)
		}
		// Only needs-decision is checked.
		if _, errOut, err := run(t, "create", "Design review", "--type", "task", "--label", "needs-design"); err != nil || strings.Contains(errOut, "warning:") {
			t.Errorf("needs-design: err %v stderr %q", err, errOut)
		}
		old := bdCreate(t, bd, dir, "Old question", "--type", "task", "--label", "needs-decision")

		ok(t, "config", "set", cfgChoicesOnMissing, "error")
		refused := fails(t, "create", "Strict", "--type", "task", "--label", "needs-decision")
		if !strings.Contains(refused, "has no --choice or --free-text") {
			t.Errorf("strict create refusal: %s", refused)
		}
		if listed := ok(t, "list", "--json", "--flat"); strings.Contains(listed, `"Strict"`) {
			t.Error("the refused create wrote a bead")
		}
		bdCreate(t, bd, dir, "Strict with choices", "--type", "task", "--label", "needs-decision", "--choice", "x", "--choice", "y")
		bdCreate(t, bd, dir, "Strict free text", "--type", "task", "--label", "needs-decision", "--free-text")
		bdCreate(t, bd, dir, "Strict plain", "--type", "task")

		// An unrelated edit of an old question never trips the check...
		ok(t, "update", old.ID, "--priority", "1")
		ok(t, "update", old.ID, "--status", "in_progress")
		// ...and neither does a label edit that keeps its label...
		ok(t, "update", old.ID, "--add-label", "needs-design")
		ok(t, "update", old.ID, "--add-label", "needs-decision")
		ok(t, "update", old.ID, "--set-labels", "needs-decision,other")
		// ...but touching its choices does, and nothing is written.
		fails(t, "update", old.ID, "--clear-choices")
		// So does bringing the label to a bead that did not carry it.
		bare := bdCreate(t, bd, dir, "Bare", "--type", "task")
		fails(t, "update", bare.ID, "--set-labels", "needs-decision")
		// Adding the label together with the answers is one valid command.
		plain := bdCreate(t, bd, dir, "Becomes a question", "--type", "task")
		fails(t, "update", plain.ID, "--add-label", "needs-decision")
		if hasLabel := ok(t, "show", plain.ID); strings.Contains(hasLabel, "needs-decision") {
			t.Error("the refused update added the label")
		}
		ok(t, "update", plain.ID, "--add-label", "needs-decision", "--choice", "x", "--choice", "y")
		if len(choicesOf(t, plain.ID)) != 2 {
			t.Errorf("choices after the combined update = %+v", choicesOf(t, plain.ID))
		}
		ok(t, "config", "set", cfgChoicesOnMissing, "none")
		ok(t, "create", "Silent", "--type", "task", "--label", "needs-decision")
		ok(t, "config", "set", cfgChoicesOnMissing, "warn")
	})

	t.Run("update_replaces_swaps_and_clears", func(t *testing.T) {
		q := bdCreate(t, bd, dir, "Pick one", "--type", "task", "--choice", "One", "--choice", "Two", "--choice", "Three", "--recommended", "2")
		ok(t, "update", q.ID, "--choice", "Alpha", "--choice", "Beta")
		choices := choicesOf(t, q.ID)
		if len(choices) != 2 || choices[0].Text != "Alpha" || choices[1].Text != "Beta" || choices[0].Recommended || choices[1].Recommended {
			t.Errorf("choices after replace = %+v", choices)
		}
		fails(t, "update", q.ID, "--recommended", "a")
		fails(t, "update", q.ID, "--choice", "solo")
		fails(t, "update", q.ID, "--metadata", `{"x":1}`, "--choice", "a", "--choice", "b")
		fails(t, "update", q.ID, "--clear-choices", "--free-text")

		ok(t, "update", q.ID, "--free-text")
		if hasKey(t, q.ID, metaChoices) || string(metadataOf(t, q.ID)[metaFreeText]) != "true" {
			t.Errorf("--free-text should swap the choices for free_text: %v", metadataOf(t, q.ID))
		}
		ok(t, "update", q.ID, "--choice", "Yes", "--choice", "No", "--recommended", "b", "--set-metadata", "team=core")
		if hasKey(t, q.ID, metaFreeText) || len(choicesOf(t, q.ID)) != 2 || !choicesOf(t, q.ID)[1].Recommended {
			t.Errorf("choices should swap the free_text away: %v", metadataOf(t, q.ID))
		}
		if got := metadataOf(t, q.ID)["team"]; string(got) != `"core"` {
			t.Errorf("--set-metadata beside --choice lost its key: %s", got)
		}
		ok(t, "update", q.ID, "--clear-choices")
		if hasKey(t, q.ID, metaChoices) || hasKey(t, q.ID, metaFreeText) {
			t.Errorf("--clear-choices left keys: %v", metadataOf(t, q.ID))
		}
		if show := ok(t, "show", q.ID); strings.Contains(show, "CHOICES:") || strings.Contains(show, "ANSWER:") {
			t.Errorf("show still prints the block:\n%s", show)
		}
	})

	t.Run("lint_reports_questions_without_answers", func(t *testing.T) {
		missing := bdCreate(t, bd, dir, "Lint me", "--type", "chore", "--label", "needs-decision")
		declared := bdCreate(t, bd, dir, "Lint me not", "--type", "chore", "--label", "needs-decision", "--free-text")
		ok(t, "config", "set", cfgChoicesOnMissing, "none")
		out, _, _ := run(t, "lint", missing.ID, declared.ID, "--json")
		var report struct {
			Results []LintResult
		}
		if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &report); err != nil {
			t.Fatalf("decoding %q: %v", out, err)
		}
		if len(report.Results) != 1 || report.Results[0].ID != missing.ID || len(report.Results[0].Missing) != 1 || report.Results[0].Missing[0] != lintChoicesHeading {
			t.Errorf("lint results = %+v", report.Results)
		}
		ok(t, "config", "set", cfgChoicesOnMissing, "warn")
	})
}

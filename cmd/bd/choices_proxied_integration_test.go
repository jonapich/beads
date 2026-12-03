//go:build cgo

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestProxiedServerChoices checks that --choice, --free-text and the
// choices.on-missing check answer on the proxied-server route as they do on the
// embedded one.
func TestProxiedServerChoices(t *testing.T) {
	requireSharedProxiedServer(t)
	t.Parallel()

	bd := buildEmbeddedBD(t)
	p := newSharedProxiedProject(t, bd, "pc")

	ok := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout, stderr)
		}
		return stdout
	}
	fails := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, args...)
		if err == nil {
			t.Fatalf("bd %s succeeded, want failure\nstdout:\n%s", strings.Join(args, " "), stdout)
		}
		return stdout + stderr
	}
	choicesOf := func(id string) []issueChoice {
		t.Helper()
		raw, _, err := bdProxiedRunBuffers(t, bd, p.dir, "show", id, "--field", "metadata.choices")
		if err != nil {
			return nil
		}
		var choices []issueChoice
		if err := json.Unmarshal([]byte(raw), &choices); err != nil {
			t.Fatalf("choices of %s = %q: %v", id, raw, err)
		}
		return choices
	}

	q := bdProxiedCreate(t, bd, p.dir, "Mask or no mask?", "--label", "needs-decision",
		"--choice", "Keep the mask", "--choice", "Drop it", "--recommended", "a")
	choices := choicesOf(q.ID)
	if len(choices) != 2 || choices[0] != (issueChoice{Key: "a", Text: "Keep the mask", Recommended: true}) {
		t.Errorf("choices = %+v", choices)
	}
	if show := ok("show", q.ID); !strings.Contains(show, "CHOICES:") || !strings.Contains(show, "(a) Keep the mask  [recommended]") {
		t.Errorf("bd show lacks the choices:\n%s", show)
	}

	// Update replaces the choices, --free-text swaps them out, --clear-choices
	// drops both keys, all without touching another metadata key.
	ok("update", q.ID, "--choice", "Alpha", "--choice", "Beta", "--set-metadata", "team=core")
	if choices := choicesOf(q.ID); len(choices) != 2 || choices[0].Text != "Alpha" || choices[0].Recommended {
		t.Errorf("choices after replace = %+v", choices)
	}
	if got := ok("show", q.ID, "--field", "metadata.team"); got != "core\n" {
		t.Errorf("--set-metadata beside --choice = %q", got)
	}
	ok("update", q.ID, "--free-text")
	if len(choicesOf(q.ID)) != 0 {
		t.Error("--free-text left the choices")
	}
	if got := ok("show", q.ID, "--field", "metadata.free_text"); got != "true\n" {
		t.Errorf("free_text = %q", got)
	}
	ok("update", q.ID, "--clear-choices")
	if _, _, err := bdProxiedRunBuffers(t, bd, p.dir, "show", q.ID, "--field", "metadata.free_text"); err == nil {
		t.Error("free_text survived --clear-choices")
	}
	fails("update", q.ID, "--choice", "solo")
	fails("update", q.ID, "--metadata", `{"x":1}`, "--choice", "a", "--choice", "b")

	// Warn by default, error when configured; an unrelated edit never trips it.
	_, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, "create", "Unstructured", "--label", "needs-decision")
	if err != nil || !strings.Contains(stderr, "warning: the new bead carries needs-decision but has no --choice or --free-text") {
		t.Errorf("warn-mode create: err %v stderr %q", err, stderr)
	}
	old := bdProxiedCreate(t, bd, p.dir, "Old question", "--label", "needs-decision")
	ok("config", "set", cfgChoicesOnMissing, "error")
	if out := fails("create", "Strict", "--label", "needs-decision"); !strings.Contains(out, "has no --choice or --free-text") {
		t.Errorf("strict create: %s", out)
	}
	ok("update", old.ID, "--priority", "1")
	fails("update", old.ID, "--clear-choices")
	ok("update", old.ID, "--set-labels", "needs-decision,other")
	ok("update", old.ID, "--add-label", "needs-decision")
	plain := bdProxiedCreate(t, bd, p.dir, "Plain")
	fails("update", plain.ID, "--add-label", "needs-decision")
	ok("update", plain.ID, "--add-label", "needs-decision", "--free-text")
	ok("config", "set", cfgChoicesOnMissing, "warn")
}

//go:build cgo

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bdFocusRun runs bd with extra environment entries (BEADS_FOCUS and friends)
// and returns stdout, stderr and the exit code without failing the test.
func bdFocusRun(t *testing.T, bd, dir string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bd, args...)
	cmd.Dir = dir
	cmd.Env = append(bdEnv(dir), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("bd %s: %v", strings.Join(args, " "), err)
		}
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

// focusCommentTexts returns the texts of the comments on id.
func focusCommentTexts(t *testing.T, bd, dir, id string) []string {
	t.Helper()
	out := bdRunOK(t, bd, dir, "comments", id, "--json")
	start := strings.Index(out, "[")
	if start < 0 {
		t.Fatalf("no JSON array in bd comments %s --json:\n%s", id, out)
	}
	var comments []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(out[start:]), &comments); err != nil {
		t.Fatalf("unmarshal comments of %s: %v\n%s", id, err, out)
	}
	texts := make([]string, 0, len(comments))
	for _, c := range comments {
		texts = append(texts, c.Text)
	}
	return texts
}

func hasText(texts []string, want string) bool {
	for _, tx := range texts {
		if strings.Contains(tx, want) {
			return true
		}
	}
	return false
}

// TestEmbeddedFocusComments drives `bd comments add` and `bd comment` with
// BEADS_FOCUS: unset keeps today's error for an omitted id; one id and several
// ids post to the primary; an explicit id wins; an unknown focus id is an error
// naming the variable; a kinded comment takes its body from --json-file with no
// positional at all.
func TestEmbeddedFocusComments(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "fc")
	a := bdCreate(t, bd, dir, "Primary", "--type", "task")
	b := bdCreate(t, bd, dir, "Second", "--type", "task")

	t.Run("unset: an omitted id is today's error", func(t *testing.T) {
		for _, args := range [][]string{{"comments", "add"}, {"comment"}} {
			_, stderr, code := bdFocusRun(t, bd, dir, nil, args...)
			if code == 0 || !strings.Contains(stderr, "requires at least 1 arg(s), only received 0") {
				t.Errorf("bd %s with no id and no focus: exit %d, stderr %q", strings.Join(args, " "), code, stderr)
			}
		}
	})

	t.Run("one focus id receives the comment", func(t *testing.T) {
		_, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=" + a.ID}, "comments", "add", "to the focus bead")
		if code != 0 {
			t.Fatalf("comments add with focus: exit %d: %s", code, stderr)
		}
		if !hasText(focusCommentTexts(t, bd, dir, a.ID), "to the focus bead") {
			t.Errorf("the comment did not land on %s", a.ID)
		}
		if hasText(focusCommentTexts(t, bd, dir, b.ID), "to the focus bead") {
			t.Errorf("the comment leaked onto %s", b.ID)
		}
	})

	t.Run("several focus ids post to the first", func(t *testing.T) {
		env := []string{"BEADS_FOCUS=" + a.ID + ", " + b.ID}
		_, stderr, code := bdFocusRun(t, bd, dir, env, "comments", "add", "to the primary of two")
		if code != 0 {
			t.Fatalf("comments add with two focus ids: exit %d: %s", code, stderr)
		}
		if !hasText(focusCommentTexts(t, bd, dir, a.ID), "to the primary of two") {
			t.Errorf("the comment did not land on the primary %s", a.ID)
		}
		if hasText(focusCommentTexts(t, bd, dir, b.ID), "to the primary of two") {
			t.Errorf("the comment landed on the secondary %s", b.ID)
		}
	})

	t.Run("an explicit id wins over the focus", func(t *testing.T) {
		_, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=" + a.ID}, "comments", "add", b.ID, "explicit target")
		if code != 0 {
			t.Fatalf("comments add with an explicit id: exit %d: %s", code, stderr)
		}
		if !hasText(focusCommentTexts(t, bd, dir, b.ID), "explicit target") {
			t.Errorf("the comment did not land on the named %s", b.ID)
		}
		if hasText(focusCommentTexts(t, bd, dir, a.ID), "explicit target") {
			t.Errorf("the comment landed on the focus bead %s despite a named id", a.ID)
		}
	})

	t.Run("an unknown focus id is an error naming the variable", func(t *testing.T) {
		for _, args := range [][]string{{"comments", "add", "text"}, {"comment", "text"}} {
			stdout, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=fc-doesnotexist"}, args...)
			if code == 0 || !strings.Contains(stdout+stderr, "BEADS_FOCUS names fc-doesnotexist") {
				t.Errorf("bd %s: exit %d, output %q %q", strings.Join(args, " "), code, stdout, stderr)
			}
		}
	})

	t.Run("a malformed focus is refused naming the variable", func(t *testing.T) {
		_, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=x'y"}, "comments", "add", a.ID, "text")
		if code == 0 || !strings.Contains(stderr, `BEADS_FOCUS: "x'y" is not an issue id`) {
			t.Errorf("exit %d, stderr %q", code, stderr)
		}
	})

	t.Run("a kinded comment with --json-file and no positional", func(t *testing.T) {
		body := filepath.Join(t.TempDir(), "tokens.json")
		if err := os.WriteFile(body, []byte(`{"input_tokens":42}`), 0o600); err != nil {
			t.Fatal(err)
		}
		_, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=" + b.ID}, "comments", "add", "--kind", "tokens", "--json-file", body)
		if code != 0 {
			t.Fatalf("kinded comments add with focus: exit %d: %s", code, stderr)
		}
		if !hasText(focusCommentTexts(t, bd, dir, b.ID), "input_tokens") {
			t.Errorf("the kinded comment did not land on %s", b.ID)
		}
	})

	t.Run("bd comment follows the same rules", func(t *testing.T) {
		env := []string{"BEADS_FOCUS=" + b.ID + " " + a.ID}
		_, stderr, code := bdFocusRun(t, bd, dir, env, "comment", "singular", "to", "the", "focus")
		if code != 0 {
			t.Fatalf("comment with focus: exit %d: %s", code, stderr)
		}
		if !hasText(focusCommentTexts(t, bd, dir, b.ID), "singular to the focus") {
			t.Errorf("the comment did not land on the primary %s", b.ID)
		}
		_, _, code = bdFocusRun(t, bd, dir, env, "comment", a.ID, "singular explicit")
		if code != 0 || !hasText(focusCommentTexts(t, bd, dir, a.ID), "singular explicit") {
			t.Errorf("an explicit id did not win for bd comment (exit %d)", code)
		}
	})
}

// TestEmbeddedFocusHeartbeat drives `bd heartbeat` with no id: it refreshes the
// held ids, skips one that is not held (and still exits 0), fails when none is
// held or an id is unknown, prints an array under --json, and leaves the
// explicit-id output exactly as it was.
func TestEmbeddedFocusHeartbeat(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "fh")
	held := bdCreate(t, bd, dir, "Held", "--type", "task")
	held2 := bdCreate(t, bd, dir, "Held too", "--type", "task")
	idle := bdCreate(t, bd, dir, "Never claimed", "--type", "task")
	bdUpdate(t, bd, dir, held.ID, "--claim", "--actor", "worker")
	bdUpdate(t, bd, dir, held2.ID, "--claim", "--actor", "worker")

	t.Run("unset: no id is today's error", func(t *testing.T) {
		_, stderr, code := bdFocusRun(t, bd, dir, nil, "heartbeat", "--actor", "worker")
		if code == 0 || !strings.Contains(stderr, "accepts 1 arg(s), received 0") {
			t.Errorf("exit %d, stderr %q", code, stderr)
		}
	})

	t.Run("one held id", func(t *testing.T) {
		stdout, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=" + held.ID}, "heartbeat", "--actor", "worker")
		if code != 0 || !strings.Contains(stdout, "Heartbeat "+held.ID) {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})

	t.Run("several ids, one not held: exit 0 with the skip named", func(t *testing.T) {
		env := []string{"BEADS_FOCUS=" + held.ID + " " + idle.ID + "," + held2.ID}
		stdout, stderr, code := bdFocusRun(t, bd, dir, env, "heartbeat", "--actor", "worker")
		if code != 0 {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		for _, want := range []string{"Heartbeat " + held.ID, "Heartbeat " + held2.ID, idle.ID + " skipped (not held)"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout is missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("none held: non-zero", func(t *testing.T) {
		stdout, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=" + idle.ID}, "heartbeat", "--actor", "worker")
		if code == 0 || !strings.Contains(stderr, "BEADS_FOCUS") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})

	t.Run("an unknown id fails the run", func(t *testing.T) {
		env := []string{"BEADS_FOCUS=" + held.ID + " fh-doesnotexist"}
		stdout, stderr, code := bdFocusRun(t, bd, dir, env, "heartbeat", "--actor", "worker")
		if code == 0 || !strings.Contains(stderr, "fh-doesnotexist") || !strings.Contains(stderr, "BEADS_FOCUS") { // the per-id line is on stderr
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})

	t.Run("an id held by someone else fails, it is not skipped", func(t *testing.T) {
		stdout, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=" + held.ID}, "heartbeat", "--actor", "intruder")
		if code == 0 {
			t.Errorf("exit 0 for a lease held by another actor; stdout %q, stderr %q", stdout, stderr)
		}
	})

	t.Run("--json is always an array", func(t *testing.T) {
		parse := func(t *testing.T, stdout string) []map[string]any {
			t.Helper()
			start := strings.Index(stdout, "[")
			if start < 0 {
				t.Fatalf("no JSON array in:\n%s", stdout)
			}
			var got []map[string]any
			if err := json.Unmarshal([]byte(stdout[start:]), &got); err != nil {
				t.Fatalf("parse: %v\n%s", err, stdout)
			}
			return got
		}

		stdout, stderr, code := bdFocusRun(t, bd, dir, []string{"BEADS_FOCUS=" + held.ID}, "heartbeat", "--actor", "worker", "--json")
		if code != 0 {
			t.Fatalf("one id: exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		one := parse(t, stdout)
		if len(one) != 1 || one[0]["id"] != held.ID || one[0]["status"] != "heartbeat" || one[0]["owner"] != "worker" {
			t.Errorf("one id: got %v", one)
		}

		env := []string{"BEADS_FOCUS=" + held.ID + " " + idle.ID}
		stdout, stderr, code = bdFocusRun(t, bd, dir, env, "heartbeat", "--actor", "worker", "--json")
		if code != 0 {
			t.Fatalf("two ids: exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		two := parse(t, stdout)
		if len(two) != 2 || two[1]["id"] != idle.ID || two[1]["status"] != "skipped" || two[1]["reason"] != "not held" {
			t.Errorf("two ids: got %v", two)
		}

		env = []string{"BEADS_FOCUS=fh-doesnotexist"}
		stdout, _, code = bdFocusRun(t, bd, dir, env, "heartbeat", "--actor", "worker", "--json")
		if code == 0 {
			t.Errorf("an unknown id exited 0")
		}
		bad := parse(t, stdout)
		if len(bad) != 1 || bad[0]["status"] != "error" || bad[0]["error"] == "" {
			t.Errorf("unknown id: got %v", bad)
		}
	})

	t.Run("an explicit id keeps its object output, with or without focus", func(t *testing.T) {
		for _, env := range [][]string{nil, {"BEADS_FOCUS=" + held2.ID}} {
			stdout, stderr, code := bdFocusRun(t, bd, dir, env, "heartbeat", held.ID, "--actor", "worker", "--json")
			if code != 0 {
				t.Fatalf("env %v: exit %d, stdout %q, stderr %q", env, code, stdout, stderr)
			}
			start := strings.Index(stdout, "{")
			if start < 0 || strings.Contains(stdout[:start], "[") {
				t.Fatalf("env %v: not a JSON object:\n%s", env, stdout)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(stdout[start:]), &got); err != nil {
				t.Fatalf("env %v: parse: %v\n%s", env, err, stdout)
			}
			if got["id"] != held.ID || got["status"] != "heartbeat" || got["owner"] != "worker" {
				t.Errorf("env %v: got %v", env, got)
			}
		}
	})
}

// TestEmbeddedFocusShowCurrent drives `bd show --current`: the focus primary
// outranks the actor's in-progress issue, and an unknown primary is an error
// naming the variable rather than a fall-through.
func TestEmbeddedFocusShowCurrent(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "fs")
	working := bdCreate(t, bd, dir, "In progress for the actor", "--type", "task")
	focused := bdCreate(t, bd, dir, "Named by the focus", "--type", "task")
	bdUpdate(t, bd, dir, working.ID, "--claim", "--actor", "worker")

	showCurrent := func(t *testing.T, env []string) (string, string, int) {
		t.Helper()
		return bdFocusRun(t, bd, dir, env, "show", "--current", "--actor", "worker", "--json")
	}

	t.Run("unset: the in-progress issue", func(t *testing.T) {
		stdout, stderr, code := showCurrent(t, nil)
		if code != 0 || !strings.Contains(stdout, working.ID) {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})

	t.Run("the focus primary outranks in-progress", func(t *testing.T) {
		stdout, stderr, code := showCurrent(t, []string{"BEADS_FOCUS=" + focused.ID + " " + working.ID})
		if code != 0 || !strings.Contains(stdout, focused.ID) || strings.Contains(stdout, working.ID) {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})

	t.Run("an unknown primary is an error naming the variable", func(t *testing.T) {
		stdout, stderr, code := showCurrent(t, []string{"BEADS_FOCUS=fs-doesnotexist " + working.ID})
		if code == 0 || !strings.Contains(stdout+stderr, "BEADS_FOCUS names fs-doesnotexist") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		if strings.Contains(stdout, working.ID) && !strings.Contains(stdout, "error") {
			t.Errorf("fell through to another issue: %q", stdout)
		}
	})
}

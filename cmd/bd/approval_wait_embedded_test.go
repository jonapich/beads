//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEmbeddedApprovalReviseWait drives bd approval --revise --wait-on end to
// end: the flag validation, the recorded wait, and the way back to pending when
// the named artifact is linked (and every case where it must not come back).
func TestEmbeddedApprovalReviseWait(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "rw")

	run := func(args ...string) (string, string, error) {
		cmd := exec.Command(bd, args...)
		cmd.Dir = dir
		cmd.Env = bdEnv(dir)
		stdout, stderr, err := runCommandBuffers(t, cmd)
		return stdout.String(), stderr.String(), err
	}
	ok := func(args ...string) string {
		t.Helper()
		out, errOut, err := run(args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, out, errOut)
		}
		return out
	}
	fails := func(args ...string) string {
		t.Helper()
		out, errOut, err := run(args...)
		if err == nil {
			t.Fatalf("bd %s succeeded, want failure\nstdout:\n%s", strings.Join(args, " "), out)
		}
		return out + errOut
	}
	field := func(id, name string) string {
		t.Helper()
		out, _, err := run("show", id, "--field", name)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	state := func(id string) string { return field(id, "metadata.approval") }
	hasLabel := func(id string) bool { return strings.Contains(field(id, "labels"), "needs-approval") }
	jsonPart := func(s string) string {
		if i := strings.IndexAny(s, "[{"); i >= 0 {
			return s[i:]
		}
		return s
	}
	shot := func(name string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte("png"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// revised sends a fresh bead back, waiting on a capture.
	revised := func(title string, extra ...string) string {
		t.Helper()
		b := bdCreate(t, bd, dir, title)
		args := append([]string{"approval", b.ID, "--revise", "--note", "need a capture to decide", "--wait-on", "capture"}, extra...)
		ok(args...)
		return b.ID
	}
	// stillWaiting checks the bead is held and the wait is exactly as the revise left it.
	stillWaiting := func(id string) {
		t.Helper()
		if state(id) != "changes_requested" || !hasLabel(id) || field(id, "metadata.wait") != "capture" ||
			field(id, "metadata.approval_wait") != "capture" {
			t.Errorf("%s: state %q label %t wait %q approval_wait %q, want the revise's wait kept", id,
				state(id), hasLabel(id), field(id, "metadata.wait"), field(id, "metadata.approval_wait"))
		}
	}

	ok("config", "set", "approval.required", "true")

	// Flag validation.
	a := bdCreate(t, bd, dir, "Validation")
	if out := fails("approval", a.ID, "--approve", "--wait-on", "capture"); !strings.Contains(out, "apply to --revise") {
		t.Errorf("--wait-on without --revise: %s", out)
	}
	if out := fails("approval", a.ID, "--revise", "--note", "x", "--wait-note", "n"); !strings.Contains(out, "--wait-note needs --wait-on") {
		t.Errorf("--wait-note alone: %s", out)
	}
	if out := fails("approval", a.ID, "--revise", "--note", "x", "--wait-on", "bogus"); !strings.Contains(out, "invalid link kind") {
		t.Errorf("bad kind: %s", out)
	}
	if state(a.ID) != "pending" {
		t.Fatalf("a refused --revise changed the state to %q", state(a.ID))
	}

	// The revise records the wait, and says so in every surface.
	var results []approvalResult
	out := ok("--actor", "the-user", "approval", a.ID, "--revise", "--note", "need a capture to decide",
		"--wait-on", "capture", "--wait-note", "dark theme", "--json")
	if err := json.Unmarshal([]byte(jsonPart(out)), &results); err != nil || len(results) != 1 ||
		results[0].Approval != "changes_requested" || results[0].Wait != "capture" || results[0].Error != "" {
		t.Fatalf("revise --json = %+v (%v)", results, err)
	}
	stillWaiting(a.ID)
	if field(a.ID, "metadata.wait_note") != "dark theme" || field(a.ID, "metadata.wait_by") != "the-user" {
		t.Errorf("wait note %q by %q", field(a.ID, "metadata.wait_note"), field(a.ID, "metadata.wait_by"))
	}
	if show := ok("show", a.ID); !strings.Contains(show, "changes_requested (need a capture to decide) — waiting on capture: dark theme") {
		t.Errorf("show lacks the wait:\n%s", show)
	}
	if out := fails("update", a.ID, "--claim"); !strings.Contains(out, "waits on a capture") ||
		!strings.Contains(out, "bd link add "+a.ID+" --kind capture") {
		t.Errorf("claim refusal = %s", out)
	}
	if text := ok("approval", a.ID, "--revise", "--note", "need a capture to decide", "--wait-on", "capture"); !strings.Contains(text, "returns to the user's queue when a capture is linked") {
		t.Errorf("revise text = %s", text)
	}

	// Linking the capture last is the hand-back: pending, wait gone, label kept.
	text := ok("link", "add", a.ID, "--file", shot("a.png"))
	if !strings.Contains(text, "no longer waiting on capture") || !strings.Contains(text, a.ID+" is back in the user's approval queue") {
		t.Errorf("link add text = %s", text)
	}
	if state(a.ID) != "pending" || !hasLabel(a.ID) {
		t.Errorf("after link: state %q label %t", state(a.ID), hasLabel(a.ID))
	}
	for _, k := range []string{"wait", "wait_note", "wait_at", "wait_by", "approval_wait", "approval_note"} {
		if v := field(a.ID, "metadata."+k); v != "" {
			t.Errorf("metadata.%s = %q after the hand-back", k, v)
		}
	}
	if links := ok("link", "list", a.ID, "--kind", "capture"); !strings.Contains(links, "capture") {
		t.Errorf("the capture is not linked: %s", links)
	}

	// --json says it too (a --url link this time).
	j := revised("Json hand-back")
	var linked map[string]any
	if err := json.Unmarshal([]byte(jsonPart(ok("link", "add", j, "--kind", "capture", "--url", "captures/x.png", "--json"))), &linked); err != nil ||
		linked["approval"] != "pending" || linked["wait_cleared"] != true {
		t.Errorf("link add --json = %v (%v)", linked, err)
	}

	// A bare revise: linking changes nothing about the approval.
	b := bdCreate(t, bd, dir, "Bare revise")
	ok("approval", b.ID, "--revise", "--note", "rework")
	ok("link", "add", b.ID, "--kind", "capture", "--url", "captures/b.png")
	if state(b.ID) != "changes_requested" {
		t.Errorf("bare revise returned on a link: state %q", state(b.ID))
	}

	// The agent's own wait on a sent-back bead does not return it either.
	own := bdCreate(t, bd, dir, "Agent wait")
	ok("approval", own.ID, "--revise", "--note", "rework")
	ok("update", own.ID, "--wait-on", "build")
	ok("link", "add", own.ID, "--kind", "build", "--url", "https://example.com/b")
	if state(own.ID) != "changes_requested" || field(own.ID, "metadata.wait") != "" {
		t.Errorf("agent wait: state %q wait %q", state(own.ID), field(own.ID, "metadata.wait"))
	}

	// The wait was cleared by hand: the stale marker is inert.
	c := revised("Cleared wait")
	ok("update", c, "--clear-wait")
	ok("link", "add", c, "--kind", "capture", "--url", "captures/c.png")
	if state(c) != "changes_requested" {
		t.Errorf("cleared wait returned on a link: state %q", state(c))
	}

	// The wait moved to another kind: linking the revise's kind does nothing.
	m := revised("Moved wait")
	ok("update", m, "--wait-on", "build")
	ok("link", "add", m, "--kind", "capture", "--url", "captures/m.png")
	if state(m) != "changes_requested" || field(m, "metadata.wait") != "build" {
		t.Errorf("moved wait: state %q wait %q", state(m), field(m, "metadata.wait"))
	}

	// Another kind than the one waited on: nothing returns, the wait is kept.
	o := revised("Other kind")
	ok("link", "add", o, "--kind", "mock", "--url", "https://example.com/m.png")
	stillWaiting(o)

	// A closed bead stays where it is.
	cl := revised("Closed")
	ok("close", cl, "--force")
	ok("link", "add", cl, "--kind", "capture", "--url", "captures/cl.png")
	if state(cl) != "changes_requested" {
		t.Errorf("closed bead returned: state %q", state(cl))
	}

	// --request, --approve and another revise drop the revise's wait.
	r := revised("Requested")
	ok("approval", r, "--request")
	if state(r) != "pending" || field(r, "metadata.wait") != "" || field(r, "metadata.approval_wait") != "" {
		t.Errorf("after --request: state %q wait %q approval_wait %q", state(r), field(r, "metadata.wait"), field(r, "metadata.approval_wait"))
	}
	ap := revised("Approved")
	ok("approval", ap, "--approve")
	if state(ap) != "approved" || field(ap, "metadata.wait") != "" || field(ap, "metadata.approval_wait") != "" {
		t.Errorf("after --approve: state %q wait %q approval_wait %q", state(ap), field(ap, "metadata.wait"), field(ap, "metadata.approval_wait"))
	}
	again := revised("Revised twice")
	ok("approval", again, "--revise", "--note", "never mind the capture")
	if state(again) != "changes_requested" || field(again, "metadata.wait") != "" || field(again, "metadata.approval_wait") != "" {
		t.Errorf("after a bare second revise: state %q wait %q approval_wait %q", state(again), field(again, "metadata.wait"), field(again, "metadata.approval_wait"))
	}
	swap := revised("Swapped")
	ok("approval", swap, "--revise", "--note", "a build instead", "--wait-on", "build")
	if field(swap, "metadata.wait") != "build" || field(swap, "metadata.approval_wait") != "build" {
		t.Errorf("second revise wait %q approval_wait %q", field(swap, "metadata.wait"), field(swap, "metadata.approval_wait"))
	}
}

//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProxiedServerAgentSurface checks that the agent-memory surface answers
// the same on the proxied-server route as on the embedded one.
func TestProxiedServerAgentSurface(t *testing.T) {
	requireSharedProxiedServer(t)
	t.Parallel()

	bd := buildEmbeddedBD(t)
	p := newSharedProxiedProject(t, bd, "ap")
	parent := bdProxiedCreate(t, bd, p.dir, "Epic")
	issue := bdProxiedCreate(t, bd, p.dir, "Slice")

	ok := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout, stderr)
		}
		return stdout
	}
	jsonPart := func(s string) string {
		if i := strings.IndexAny(s, "[{"); i >= 0 {
			return s[i:]
		}
		return s
	}

	ok("update", parent.ID, "--notes", "## Decisions\n- keep it small")
	ok("update", issue.ID, "--parent", parent.ID, "--design", "## Step A\naaa\n## Step B\nbbb", "--stage", "plan")
	if got := ok("show", issue.ID, "--section", "Step B"); got != "## Step B\nbbb\n" {
		t.Errorf("--section Step B = %q", got)
	}
	if got := ok("show", issue.ID, "--field", "stage"); got != "plan\n" {
		t.Errorf("--field stage = %q", got)
	}

	ok("link", "add", issue.ID, "--kind", "artifact", "--url", "https://x/a.html")
	var links []typedLink
	if err := json.Unmarshal([]byte(jsonPart(ok("link", "list", issue.ID, "--json"))), &links); err != nil || len(links) != 1 || links[0].Kind != "artifact" {
		t.Errorf("link list = %+v (%v)", links, err)
	}

	ok("comments", "add", issue.ID, "--kind", "handoff", "--author", "tester", `{"summary":"done"}`)
	var last kindedComment
	if err := json.Unmarshal([]byte(jsonPart(ok("comments", issue.ID, "--kind", "handoff", "--last", "--json"))), &last); err != nil || last.Author != "tester" {
		t.Errorf("comments --kind handoff --last = %+v (%v)", last, err)
	}

	ctx := ok("show", issue.ID, "--context")
	for _, want := range []string{"stage: plan", "keep it small", "artifact https://x/a.html", "tester [handoff]"} {
		if !strings.Contains(ctx, want) {
			t.Errorf("context lacks %q:\n%s", want, ctx)
		}
	}

	var rows []struct{ ID string }
	if err := json.Unmarshal([]byte(jsonPart(ok("list", "--stage", "plan", "--has-link", "artifact", "--json", "--flat"))), &rows); err != nil || len(rows) != 1 || rows[0].ID != issue.ID {
		t.Errorf("list --stage plan --has-link artifact = %+v (%v)", rows, err)
	}

	// Waits: --wait-on writes the four keys in one patch, a link of another kind
	// leaves them, a link of the same kind (or --clear-wait) removes them.
	for _, bad := range [][]string{
		{"update", issue.ID, "--wait-on", "bogus"},
		{"update", issue.ID, "--wait-note", "no kind"},
		{"update", issue.ID, "--clear-wait", "--wait-on", "mock"},
	} {
		if stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, bad...); err == nil {
			t.Errorf("bd %s succeeded, want failure\nstdout:\n%s\nstderr:\n%s", strings.Join(bad, " "), stdout, stderr)
		}
	}
	ok("update", issue.ID, "--wait-on", "capture", "--wait-note", "lane 4 at 60 fps")
	for key, want := range map[string]string{"wait": "capture\n", "wait_note": "lane 4 at 60 fps\n"} {
		if got := ok("show", issue.ID, "--field", "metadata."+key); got != want {
			t.Errorf("metadata.%s = %q, want %q", key, got, want)
		}
	}
	for _, key := range []string{"wait_at", "wait_by"} {
		if got := ok("show", issue.ID, "--field", "metadata."+key); strings.TrimSpace(got) == "" {
			t.Errorf("metadata.%s is empty", key)
		}
	}
	if ctx := ok("show", issue.ID, "--context"); !strings.Contains(ctx, "waiting on: capture (lane 4 at 60 fps) since 20") {
		t.Errorf("context lacks the wait:\n%s", ctx)
	}
	var added map[string]interface{}
	if err := json.Unmarshal([]byte(jsonPart(ok("link", "add", issue.ID, "--kind", "doc", "--url", "https://x/d.md", "--json"))), &added); err != nil || added["wait_cleared"] != nil {
		t.Errorf("link add of another kind: %v (%v)", added, err)
	}
	if err := json.Unmarshal([]byte(jsonPart(ok("link", "add", issue.ID, "--kind", "capture", "--url", "https://x/c.mp4", "--json"))), &added); err != nil || added["wait_cleared"] != true {
		t.Errorf("link add of the awaited kind: %v (%v)", added, err)
	}
	if _, _, err := bdProxiedRunBuffers(t, bd, p.dir, "show", issue.ID, "--field", "metadata.wait"); err == nil {
		t.Error("metadata.wait survived the matching link")
	}
	ok("update", issue.ID, "--wait-on", "build")
	ok("update", issue.ID, "--clear-wait")
	for _, key := range []string{"wait", "wait_note", "wait_at", "wait_by"} {
		if _, _, err := bdProxiedRunBuffers(t, bd, p.dir, "show", issue.ID, "--field", "metadata."+key); err == nil {
			t.Errorf("metadata.%s survived --clear-wait", key)
		}
	}

	// Sign-off: close with a summary, list it, dispute it.
	ok("comments", "add", issue.ID, "--kind", "signoff", `{"what_changed":"x","calls_made":["y"]}`)
	ok("close", issue.ID, "--signoff-needed")
	if got := ok("show", issue.ID, "--field", "metadata.signoff"); got != "pending\n" {
		t.Errorf("signoff after close = %q", got)
	}
	if show := ok("show", issue.ID); !strings.Contains(show, "SIGN-OFF") {
		t.Errorf("show lacks SIGN-OFF:\n%s", show)
	}
	var disputed struct{ Signoff, Followup string }
	if err := json.Unmarshal([]byte(jsonPart(ok("signoff", issue.ID, "--dispute", "redo it", "--json"))), &disputed); err != nil || disputed.Signoff != "handed_off" || disputed.Followup == "" {
		t.Errorf("dispute = %+v (%v)", disputed, err)
	}
	if got := ok("show", issue.ID, "--field", "status"); got != "closed\n" {
		t.Errorf("disputed issue status = %q", got)
	}

	// The follow-up carries the dispute, so bd close refuses it without a
	// sign-off of its own on this route too; --signoff-file closes it pending.
	if stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, "close", disputed.Followup); err == nil || !strings.Contains(stdout+stderr, "carries the disputed sign-off of "+issue.ID) {
		t.Errorf("plain close of the follow-up: err %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	summary := filepath.Join(t.TempDir(), "summary.json")
	if err := os.WriteFile(summary, []byte(`{"what_changed":"x","calls_made":["y"],"removed_or_renamed":[],"where_to_see":"z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ok("close", disputed.Followup, "--signoff-file", summary)
	if got := ok("show", disputed.Followup, "--field", "metadata.signoff"); got != "pending\n" {
		t.Errorf("follow-up signoff after close = %q", got)
	}

	// --hand-off re-points the sign-off, and running it again changes nothing.
	resolver := bdProxiedCreate(t, bd, p.dir, "Other resolver")
	ok("signoff", issue.ID, "--hand-off", resolver.ID)
	ok("signoff", issue.ID, "--hand-off", resolver.ID)
	if got := ok("show", issue.ID, "--field", "metadata.signoff_resolved_by"); got != resolver.ID+"\n" {
		t.Errorf("signoff_resolved_by after hand-off = %q, want %q", got, resolver.ID)
	}
	if n := strings.Count(ok("comments", issue.ID), "Sign-off handed off to "+resolver.ID); n != 1 {
		t.Errorf("hand-off run twice left %d comments, want 1", n)
	}
}

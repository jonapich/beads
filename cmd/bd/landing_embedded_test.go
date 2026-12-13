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

// TestEmbeddedCloseCommitAndUnmerged drives bd close --commit and
// bd orphans --unmerged through the bd binary: a lane closes its bead before the
// merge, the report flags it, and the merge clears it.
func TestEmbeddedCloseCommitAndUnmerged(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "cc")

	run := func(t *testing.T, cwd string, args ...string) (string, string, error) {
		t.Helper()
		cmd := exec.Command(bd, args...)
		cmd.Dir = cwd
		cmd.Env = bdEnv(dir)
		stdout, stderr, err := runCommandBuffers(t, cmd)
		return stdout.String(), stderr.String(), err
	}
	ok := func(t *testing.T, cwd string, args ...string) string {
		t.Helper()
		out, errOut, err := run(t, cwd, args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, out, errOut)
		}
		return out
	}
	fails := func(t *testing.T, cwd string, args ...string) string {
		t.Helper()
		out, errOut, err := run(t, cwd, args...)
		if err == nil {
			t.Fatalf("bd %s succeeded, want failure\nstdout:\n%s", strings.Join(args, " "), out)
		}
		return out + errOut
	}
	links := func(t *testing.T, id string) []typedLink {
		t.Helper()
		var got []typedLink
		if err := json.Unmarshal([]byte(ok(t, dir, "link", "list", id, "--kind", "commit", "--json")), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	unmerged := func(t *testing.T, args ...string) []unmergedIssueOutput {
		t.Helper()
		var got []unmergedIssueOutput
		out := ok(t, dir, append([]string{"orphans", "--unmerged", "--json"}, args...)...)
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("orphans --unmerged --json: %v\n%s", err, out)
		}
		return got
	}
	isClosed := func(t *testing.T, id string) bool {
		t.Helper()
		out := strings.NewReplacer(" ", "", "\n", "", "\t", "").Replace(ok(t, dir, "show", id, "--json"))
		return strings.Contains(out, `"status":"closed"`)
	}

	runGitForWorktreeTest(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	runGitForWorktreeTest(t, dir, "branch", "-M", "main")
	lane := filepath.Join(t.TempDir(), "lane2")
	runGitForWorktreeTest(t, dir, "worktree", "add", "-q", lane, "-b", "lane2")
	runGitForWorktreeTest(t, lane, "commit", "-q", "--allow-empty", "-m", "lane work")
	laneSHA := landingRun(t, lane, "rev-parse", "HEAD")

	issue := bdCreate(t, bd, dir, "Closed from a lane", "--type", "task")

	t.Run("flag misuse", func(t *testing.T) {
		if out := fails(t, dir, "close", issue.ID, "--branch", "x"); !strings.Contains(out, "--commit") {
			t.Errorf("--branch without --commit: %s", out)
		}
		if out := fails(t, dir, "close", issue.ID, "--commit-repo", "x"); !strings.Contains(out, "--commit") {
			t.Errorf("--commit-repo without --commit: %s", out)
		}
		if out := fails(t, dir, "orphans", "--unmerged", "--fix"); !strings.Contains(out, "--unmerged") {
			t.Errorf("--fix with --unmerged: %s", out)
		}
		if out := fails(t, dir, "orphans", "--unmerged", "--details"); !strings.Contains(out, "--details") {
			t.Errorf("--details with --unmerged: %s", out)
		}
		if out := fails(t, dir, "close", issue.ID, "--commit", "HEAD", "--commit-repo", "no-such-dir"); !strings.Contains(out, "not a git repository") {
			t.Errorf("missing --commit-repo: %s", out)
		}
		if out := fails(t, dir, "orphans", "--merged-into", "main"); !strings.Contains(out, "--unmerged") {
			t.Errorf("--merged-into without --unmerged: %s", out)
		}
	})

	t.Run("a bad revision closes nothing", func(t *testing.T) {
		if out := fails(t, dir, "close", issue.ID, "--commit", "no-such-ref"); !strings.Contains(out, "nothing was closed") {
			t.Errorf("bad --commit: %s", out)
		}
		if isClosed(t, issue.ID) {
			t.Error("the bead was closed, want it left open")
		}
		if got := links(t, issue.ID); len(got) != 0 {
			t.Errorf("links = %+v, want none", got)
		}
	})

	t.Run("closed from the lane is flagged until the merge", func(t *testing.T) {
		out := ok(t, lane, "close", issue.ID, "--commit", "HEAD", "--reason", "done on the lane")
		if !strings.Contains(out, "Closed") {
			t.Errorf("close output: %s", out)
		}
		if !isClosed(t, issue.ID) {
			t.Error("the bead is not closed")
		}
		got := links(t, issue.ID)
		if len(got) != 1 || got[0].URL != laneSHA || got[0].Branch != "lane2" || got[0].Repo != "" {
			t.Fatalf("links = %+v, want one commit link %s on lane2 with no repo", got, laneSHA)
		}

		found := unmerged(t)
		if len(found) != 1 || found[0].IssueID != issue.ID || len(found[0].Commits) != 1 {
			t.Fatalf("unmerged = %+v, want %s", found, issue.ID)
		}
		c := found[0].Commits[0]
		if c.SHA != laneSHA || c.Branch != "lane2" || c.State != "not_on_main" || c.MainRef != "main" {
			t.Errorf("commit = %+v, want the lane commit not on main", c)
		}
		text := ok(t, dir, "orphans", "--unmerged")
		if !strings.Contains(text, issue.ID) || !strings.Contains(text, "on lane2") || !strings.Contains(text, "not on main") {
			t.Errorf("text report: %s", text)
		}

		// --merged-into: the lane commit is on lane2 itself.
		if got := unmerged(t, "--merged-into", "lane2"); len(got) != 0 {
			t.Errorf("--merged-into lane2 = %+v, want none", got)
		}

		// Merging the lane into main clears it, with no bd write.
		runGitForWorktreeTest(t, dir, "merge", "-q", "--no-ff", "-m", "merge lane2", "lane2")
		if got := unmerged(t); len(got) != 0 {
			t.Errorf("after the merge = %+v, want none", got)
		}
		if text := ok(t, dir, "orphans", "--unmerged"); !strings.Contains(text, "No closed issues with commits off main") {
			t.Errorf("empty text report: %s", text)
		}
	})

	t.Run("re-close adds a commit, link add keeps the facts", func(t *testing.T) {
		runGitForWorktreeTest(t, lane, "commit", "-q", "--allow-empty", "-m", "more lane work")
		second := landingRun(t, lane, "rev-parse", "HEAD")

		// The bead is already closed: closing again with --commit attaches a second one.
		var closed []closedIssueJSON
		out := ok(t, lane, "close", issue.ID, "--commit", "HEAD", "--json")
		if err := json.Unmarshal([]byte(out), &closed); err != nil || len(closed) != 1 {
			t.Fatalf("close --json: %v\n%s", err, out)
		}
		if closed[0].Commit == nil || closed[0].Commit.URL != second || closed[0].Commit.Branch != "lane2" {
			t.Errorf("close --json commit = %+v, want %s on lane2", closed[0].Commit, second)
		}
		if got := links(t, issue.ID); len(got) != 2 {
			t.Fatalf("links = %+v, want two commit links", got)
		}

		// Re-adding the same hash through bd link add must not wipe branch or repo.
		ok(t, dir, "link", "add", issue.ID, "--kind", "commit", "--url", second, "--note", "second")
		for _, l := range links(t, issue.ID) {
			if l.URL == second && (l.Branch != "lane2" || l.Note != "second") {
				t.Errorf("link add dropped the facts: %+v", l)
			}
		}
		if found := unmerged(t); len(found) != 1 || len(found[0].Commits) != 1 || found[0].Commits[0].SHA != second {
			t.Errorf("unmerged = %+v, want only the second commit", found)
		}
	})

	t.Run("a commit in a missing repo is counted, not flagged", func(t *testing.T) {
		child := filepath.Join(dir, "child")
		if err := os.MkdirAll(child, 0o755); err != nil {
			t.Fatal(err)
		}
		landingRun(t, child, "init", "-q", "-b", "main")
		landingRun(t, child, "commit", "-q", "--allow-empty", "-m", "child work")
		other := bdCreate(t, bd, dir, "Child repo work", "--type", "task")
		ok(t, dir, "close", other.ID, "--commit", "HEAD", "--commit-repo", "child")

		var got []typedLink
		if err := json.Unmarshal([]byte(ok(t, dir, "link", "list", other.ID, "--json")), &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Repo != "child" {
			t.Fatalf("links = %+v, want one commit link in repo child", got)
		}

		if err := os.RemoveAll(child); err != nil {
			t.Fatal(err)
		}
		outStr, errStr, err := run(t, dir, "orphans", "--unmerged", "--json")
		if err != nil {
			t.Fatalf("orphans --unmerged: %v\n%s\n%s", err, outStr, errStr)
		}
		var found []unmergedIssueOutput
		if err := json.Unmarshal([]byte(outStr), &found); err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			if f.IssueID == other.ID {
				t.Errorf("the missing-repo commit was flagged: %+v", f)
			}
		}
		if !strings.Contains(errStr, "not checked") || !strings.Contains(errStr, "child") {
			t.Errorf("stderr = %q, want the count of commits not checked", errStr)
		}
	})
}

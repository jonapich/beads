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

// TestEmbeddedLinkAddFile drives `bd link add --file` end to end through the bd
// binary: from the main checkout and from a linked git worktree.
func TestEmbeddedLinkAddFile(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, beadsDir, _ := bdInit(t, bd, "--prefix", "cp")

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
	links := func(t *testing.T, cwd, id string) []typedLink {
		t.Helper()
		var got []typedLink
		if err := json.Unmarshal([]byte(ok(t, cwd, "link", "list", id, "--json")), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	hasWait := func(t *testing.T, cwd, id string) bool {
		t.Helper()
		_, _, err := run(t, cwd, "show", id, "--field", "metadata.wait")
		return err == nil
	}
	write := func(t *testing.T, path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("main_checkout", func(t *testing.T) {
		issue := bdCreate(t, bd, dir, "Main checkout", "--type", "task")
		ok(t, dir, "update", issue.ID, "--wait-on", "capture", "--wait-note", "lane 4")
		if !hasWait(t, dir, issue.ID) {
			t.Fatal("fixture: the wait was not set")
		}
		src := filepath.Join(t.TempDir(), "shot.png")
		write(t, src, "v1")

		out := ok(t, dir, "link", "add", issue.ID, "--file", src, "--note", "A) dark theme")
		if !strings.Contains(out, "stored ") || !strings.Contains(out, "no longer waiting on capture") {
			t.Errorf("text output lacks the stored line or the wait line:\n%s", out)
		}
		dst := filepath.Join(beadsDir, "captures", issue.ID, "shot.png")
		if body, err := os.ReadFile(dst); err != nil || string(body) != "v1" {
			t.Fatalf("capture at %s = %q, %v", dst, body, err)
		}
		got := links(t, dir, issue.ID)
		wantURL := ".beads/captures/" + issue.ID + "/shot.png"
		if len(got) != 1 || got[0].Kind != "capture" || got[0].URL != wantURL || got[0].Note != "A) dark theme" {
			t.Fatalf("links = %+v, want one capture %s with the note", got, wantURL)
		}
		if hasWait(t, dir, issue.ID) {
			t.Error("the capture link did not end the wait")
		}

		// Same file, new note: one link, note updated, nothing copied.
		var again struct {
			Status string `json:"status"`
			File   struct {
				Path   string `json:"path"`
				Copied bool   `json:"copied"`
			} `json:"file"`
		}
		if err := json.Unmarshal([]byte(ok(t, dir, "link", "add", issue.ID, "--file", src, "--note", "B) light theme", "--json")), &again); err != nil {
			t.Fatal(err)
		}
		if again.Status != "updated" || again.File.Copied || again.File.Path == "" {
			t.Errorf("re-run --json = %+v, want status updated and copied=false", again)
		}
		got = links(t, dir, issue.ID)
		if len(got) != 1 || got[0].Note != "B) light theme" {
			t.Errorf("links after re-run = %+v, want one link with the new note", got)
		}

		// Same name, other bytes: refused, then replaced with --force.
		write(t, src, "v2 longer")
		if out := fails(t, dir, "link", "add", issue.ID, "--file", src); !strings.Contains(out, "--force") {
			t.Errorf("collision error should name --force: %s", out)
		}
		if body, _ := os.ReadFile(dst); string(body) != "v1" {
			t.Errorf("a refused collision changed the capture to %q", body)
		}
		ok(t, dir, "link", "add", issue.ID, "--file", src, "--force")
		if body, _ := os.ReadFile(dst); string(body) != "v2 longer" {
			t.Errorf("--force left %q", body)
		}
		if got = links(t, dir, issue.ID); len(got) != 1 || got[0].Note != "B) light theme" {
			t.Errorf("links after --force = %+v, want the note kept", got)
		}
	})

	t.Run("flag_conflicts", func(t *testing.T) {
		issue := bdCreate(t, bd, dir, "Flag conflicts", "--type", "task")
		src := filepath.Join(t.TempDir(), "x.png")
		write(t, src, "x")
		if out := fails(t, dir, "link", "add", issue.ID, "--file", src, "--url", "https://x/y"); !strings.Contains(out, "not both") {
			t.Errorf("--file with --url: %s", out)
		}
		if out := fails(t, dir, "link", "add", issue.ID, "--file", src, "--kind", "mock"); !strings.Contains(out, "captures only") {
			t.Errorf("--file with --kind mock: %s", out)
		}
		if out := fails(t, dir, "link", "add", issue.ID, "--kind", "mock", "--url", "https://x/y", "--force"); !strings.Contains(out, "--file") {
			t.Errorf("--force without --file: %s", out)
		}
		fails(t, dir, "link", "add", issue.ID, "--file", filepath.Join(t.TempDir(), "missing.png"))
		if got := links(t, dir, issue.ID); len(got) != 0 {
			t.Errorf("failed calls left links behind: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(beadsDir, "captures", issue.ID)); err == nil {
			entries, _ := os.ReadDir(filepath.Join(beadsDir, "captures", issue.ID))
			if len(entries) != 0 {
				t.Errorf("failed calls left capture files behind: %v", entries)
			}
		}
	})

	t.Run("linked_worktree", func(t *testing.T) {
		issue := bdCreate(t, bd, dir, "From a lane", "--type", "task")
		ok(t, dir, "update", issue.ID, "--wait-on", "capture")

		runGitForWorktreeTest(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
		lane := filepath.Join(t.TempDir(), "lane")
		runGitForWorktreeTest(t, dir, "worktree", "add", "-q", lane, "-b", "lane")
		write(t, filepath.Join(lane, "out", "lane shot.png"), "lane pixels")

		// A relative --file resolves against the lane, the caller's cwd.
		ok(t, lane, "link", "add", issue.ID, "--file", filepath.Join("out", "lane shot.png"), "--note", "A) from the lane")

		dst := filepath.Join(beadsDir, "captures", issue.ID, "lane shot.png")
		if body, err := os.ReadFile(dst); err != nil || string(body) != "lane pixels" {
			t.Fatalf("main checkout's capture %s = %q, %v", dst, body, err)
		}
		if _, err := os.Stat(filepath.Join(lane, ".beads", "captures")); err == nil {
			t.Error("the capture was written under the lane")
		}
		got := links(t, dir, issue.ID)
		wantURL := ".beads/captures/" + issue.ID + "/lane shot.png"
		if len(got) != 1 || got[0].Kind != "capture" || got[0].URL != wantURL || got[0].Note != "A) from the lane" {
			t.Fatalf("links = %+v, want one capture %s with the note", got, wantURL)
		}
		if hasWait(t, dir, issue.ID) {
			t.Error("the lane's capture link did not end the wait")
		}
	})
}

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/steveyegge/beads/internal/gitenv"
)

// exportCopyFixture is a main checkout with a .beads dir and one linked
// worktree of it, both on disk under a temp dir.
type exportCopyFixture struct {
	main     string
	worktree string
}

func newExportCopyFixture(t *testing.T) exportCopyFixture {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, home)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := exportCopyFixture{main: filepath.Join(root, "main"), worktree: filepath.Join(root, "lane")}
	if err := os.MkdirAll(filepath.Join(f.main, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	// FindBeadsDir only accepts a .beads dir that holds project files.
	if err := os.WriteFile(filepath.Join(f.main, ".beads", "config.yaml"), []byte("prefix: t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := gitCommand(args...)
		cmd.Dir, cmd.Env = dir, gitenv.ScrubRouting(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(f.main, "init", "--quiet")
	run(f.main, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test",
		"-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "seed")
	run(f.main, "worktree", "add", "--detach", f.worktree)
	return f
}

func TestExportWorktreeCopyWarning(t *testing.T) {
	f := newExportCopyFixture(t)
	tracker := filepath.Join(f.main, ".beads", "issues.jsonl")

	mainTop, ok := gitTopLevel(filepath.Join(f.main, ".beads"))
	if !ok {
		t.Fatal("gitTopLevel(main/.beads) failed")
	}
	laneTop, ok := gitTopLevel(f.worktree)
	if !ok {
		t.Fatal("gitTopLevel(lane) failed")
	}

	t.Run("same checkout does not warn", func(t *testing.T) {
		if msg := exportWorktreeCopyWarning(tracker, tracker, mainTop, mainTop); msg != "" {
			t.Errorf("unexpected warning: %s", msg)
		}
	})

	t.Run("linked worktree copy warns", func(t *testing.T) {
		laneCopy := filepath.Join(f.worktree, ".beads", "issues.jsonl")
		msg := exportWorktreeCopyWarning(laneCopy, tracker, laneTop, mainTop)
		if msg == "" {
			t.Fatal("expected a warning for the worktree's copy")
		}
		for _, want := range []string{"warning:", laneCopy, tracker, "Use -o " + tracker} {
			if !strings.Contains(msg, want) {
				t.Errorf("warning %q lacks %q", msg, want)
			}
		}
	})

	t.Run("relative -o resolving to the worktree copy warns", func(t *testing.T) {
		t.Chdir(f.worktree)
		if msg := exportWorktreeCopyWarning(filepath.Join(".beads", "issues.jsonl"), tracker, laneTop, mainTop); msg == "" {
			t.Error("expected a warning for a relative path into the worktree's copy")
		}
	})

	t.Run("path through a dotdot segment still warns", func(t *testing.T) {
		laneCopy := filepath.Join(f.worktree, "sub", "..", ".beads", "issues.jsonl")
		if msg := exportWorktreeCopyWarning(laneCopy, tracker, laneTop, mainTop); msg == "" {
			t.Error("expected a warning once the path is cleaned")
		}
	})

	t.Run("case differences only matter off windows", func(t *testing.T) {
		upper := filepath.Join(f.worktree, ".BEADS", "ISSUES.JSONL")
		msg := exportWorktreeCopyWarning(upper, tracker, laneTop, mainTop)
		if runtime.GOOS == "windows" && msg == "" {
			t.Error("expected a case-insensitive match on windows")
		}
		if runtime.GOOS == "linux" && msg != "" {
			t.Errorf("unexpected case-insensitive match: %s", msg)
		}
	})

	t.Run("unrelated -o in a linked worktree does not warn", func(t *testing.T) {
		for _, out := range []string{
			filepath.Join(f.worktree, "out.jsonl"),
			filepath.Join(f.worktree, ".beads", "other.jsonl"),
			filepath.Join(f.main, ".beads", "issues.jsonl"),
			filepath.Join(t.TempDir(), "issues.jsonl"),
		} {
			if msg := exportWorktreeCopyWarning(out, tracker, laneTop, mainTop); msg != "" {
				t.Errorf("-o %s: unexpected warning: %s", out, msg)
			}
		}
	})

	t.Run("tracker outside the checkout does not warn", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "issues.jsonl")
		laneCopy := filepath.Join(f.worktree, ".beads", "issues.jsonl")
		if msg := exportWorktreeCopyWarning(laneCopy, elsewhere, laneTop, mainTop); msg != "" {
			t.Errorf("unexpected warning: %s", msg)
		}
	})

	t.Run("missing inputs do not warn", func(t *testing.T) {
		laneCopy := filepath.Join(f.worktree, ".beads", "issues.jsonl")
		if msg := exportWorktreeCopyWarning("", tracker, laneTop, mainTop); msg != "" {
			t.Errorf("empty output: %s", msg)
		}
		if msg := exportWorktreeCopyWarning(laneCopy, tracker, "", mainTop); msg != "" {
			t.Errorf("empty worktree root: %s", msg)
		}
	})
}

// TestWarnExportIntoWorktreeCopy drives the whole resolution (beads dir, export
// path, both git top levels) from inside a real linked worktree.
func TestWarnExportIntoWorktreeCopy(t *testing.T) {
	f := newExportCopyFixture(t)
	t.Setenv("BEADS_DIR", filepath.Join(f.main, ".beads"))
	t.Chdir(f.worktree)

	laneCopy := filepath.Join(f.worktree, ".beads", "issues.jsonl")
	var buf bytes.Buffer
	warnExportIntoWorktreeCopy(&buf, laneCopy)
	got := buf.String()
	if !strings.Contains(got, "warning: writing") || !strings.Contains(got, filepath.Join(f.main, ".beads", "issues.jsonl")) {
		t.Errorf("expected the worktree-copy warning naming the tracker export, got %q", got)
	}

	buf.Reset()
	warnExportIntoWorktreeCopy(&buf, filepath.Join(f.worktree, "elsewhere.jsonl"))
	warnExportIntoWorktreeCopy(&buf, "")
	if buf.Len() != 0 {
		t.Errorf("unexpected output for an unrelated or empty -o: %q", buf.String())
	}

	t.Chdir(f.main)
	warnExportIntoWorktreeCopy(&buf, filepath.Join(f.main, ".beads", "issues.jsonl"))
	if buf.Len() != 0 {
		t.Errorf("unexpected warning from the main checkout: %q", buf.String())
	}
}

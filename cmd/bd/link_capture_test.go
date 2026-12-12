package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steveyegge/beads/internal/beads"
)

func TestCaptureURL(t *testing.T) {
	tests := []struct {
		name     string
		beadsDir string
		id       string
		file     string
		want     string
	}{
		{"dot-beads", filepath.Join("repo", ".beads"), "bd-1", "shot.png", ".beads/captures/bd-1/shot.png"},
		{"dot-beads with trailing separator", filepath.Join("repo", ".beads") + string(filepath.Separator), "bd-1", "shot.png", ".beads/captures/bd-1/shot.png"},
		{"underscore beads", filepath.Join("repo", "_beads"), "bd-1", "shot.png", "_beads/captures/bd-1/shot.png"},
		{"windows-style tracker dir", `D:\trackers\pong`, "pg-2", "a.png", "captures/pg-2/a.png"},
		{"posix-style tracker dir", "/srv/tracker", "pg-2", "a.png", "captures/pg-2/a.png"},
		{"name with spaces", filepath.Join("repo", ".beads"), "bd-1", "dark theme 2.png", ".beads/captures/bd-1/dark theme 2.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := captureURL(tt.beadsDir, tt.id, tt.file); got != tt.want {
				t.Errorf("captureURL(%q, %q, %q) = %q, want %q", tt.beadsDir, tt.id, tt.file, got, tt.want)
			}
		})
	}
}

// writeCaptureSource writes a source file in a fresh temp dir and returns its path.
func writeCaptureSource(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStoreCapture(t *testing.T) {
	newBeadsDir := func(t *testing.T) string {
		t.Helper()
		return filepath.Join(t.TempDir(), ".beads")
	}

	t.Run("fresh copy", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		src := writeCaptureSource(t, "shot one.png", "pixels")
		got, err := storeCapture(beadsDir, "bd-1", src, false)
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(beadsDir, "captures", "bd-1", "shot one.png")
		if got.Path != want || !got.Copied || got.URL != ".beads/captures/bd-1/shot one.png" {
			t.Errorf("storeCapture = %+v, want path %s copied, url .beads/captures/bd-1/shot one.png", got, want)
		}
		if body, err := os.ReadFile(want); err != nil || string(body) != "pixels" {
			t.Errorf("destination = %q, %v", body, err)
		}
		if _, err := os.Stat(src); err != nil {
			t.Errorf("source must stay in place (copy, not move): %v", err)
		}
		entries, _ := os.ReadDir(filepath.Dir(want))
		if len(entries) != 1 {
			t.Errorf("captures/bd-1 holds %d entries, want only the capture (no temp file left)", len(entries))
		}
	})

	t.Run("same bytes again is a no-op", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		src := writeCaptureSource(t, "shot.png", "pixels")
		if _, err := storeCapture(beadsDir, "bd-1", src, false); err != nil {
			t.Fatal(err)
		}
		// A second source with the same name and bytes, from another directory.
		again := writeCaptureSource(t, "shot.png", "pixels")
		got, err := storeCapture(beadsDir, "bd-1", again, false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Copied || got.created {
			t.Errorf("same bytes: %+v, want Copied=false", got)
		}
	})

	t.Run("same size but different bytes is refused", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		if _, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "shot.png", "aaaa"), false); err != nil {
			t.Fatal(err)
		}
		_, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "shot.png", "bbbb"), false)
		if err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("different bytes: err = %v, want one naming --force", err)
		}
		dst := filepath.Join(beadsDir, "captures", "bd-1", "shot.png")
		if body, _ := os.ReadFile(dst); string(body) != "aaaa" {
			t.Errorf("refused copy changed the destination to %q", body)
		}
	})

	t.Run("force replaces", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		if _, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "shot.png", "old image"), false); err != nil {
			t.Fatal(err)
		}
		got, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "shot.png", "new"), true)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Copied || got.created {
			t.Errorf("force: %+v, want Copied=true and created=false (the file pre-existed)", got)
		}
		if body, _ := os.ReadFile(got.Path); string(body) != "new" {
			t.Errorf("destination after --force = %q, want new", body)
		}
		entries, _ := os.ReadDir(filepath.Dir(got.Path))
		if len(entries) != 1 {
			t.Errorf("captures/bd-1 holds %d entries, want 1 (no temp file left)", len(entries))
		}
	})

	t.Run("empty file", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		src := writeCaptureSource(t, "empty.txt", "")
		if got, err := storeCapture(beadsDir, "bd-1", src, false); err != nil || !got.Copied {
			t.Fatalf("empty file: %+v, %v", got, err)
		}
		if got, err := storeCapture(beadsDir, "bd-1", src, false); err != nil || got.Copied {
			t.Fatalf("empty file again: %+v, %v", got, err)
		}
	})

	t.Run("large identical and differing files", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		big := strings.Repeat("0123456789abcdef", 20_000)
		if _, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "big.bin", big), false); err != nil {
			t.Fatal(err)
		}
		if got, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "big.bin", big), false); err != nil || got.Copied {
			t.Fatalf("identical large file: %+v, %v", got, err)
		}
		last := []byte(big)
		last[len(last)-1] = 'X'
		if _, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "big.bin", string(last)), false); err == nil {
			t.Fatal("a large file differing in its last byte was treated as identical")
		}
	})

	t.Run("missing source", func(t *testing.T) {
		_, err := storeCapture(newBeadsDir(t), "bd-1", filepath.Join(t.TempDir(), "nope.png"), false)
		if err == nil || !strings.Contains(err.Error(), "no such file") {
			t.Errorf("missing source: err = %v", err)
		}
	})

	t.Run("source is a directory", func(t *testing.T) {
		_, err := storeCapture(newBeadsDir(t), "bd-1", t.TempDir(), false)
		if err == nil || !strings.Contains(err.Error(), "is a directory") {
			t.Errorf("directory source: err = %v", err)
		}
	})

	t.Run("source already at the destination", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		dst := filepath.Join(beadsDir, "captures", "bd-1", "shot.png")
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte("pixels"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := storeCapture(beadsDir, "bd-1", dst, false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Copied || got.created || got.URL != ".beads/captures/bd-1/shot.png" {
			t.Errorf("in-place source: %+v, want Copied=false and the usual url", got)
		}
		if body, _ := os.ReadFile(dst); string(body) != "pixels" {
			t.Errorf("in-place source was changed to %q", body)
		}
		// Even with --force: it must not truncate itself.
		if _, err := storeCapture(beadsDir, "bd-1", dst, true); err != nil {
			t.Fatal(err)
		}
		if body, _ := os.ReadFile(dst); string(body) != "pixels" {
			t.Errorf("in-place source with --force was changed to %q", body)
		}
	})

	t.Run("bad ids and names are refused", func(t *testing.T) {
		beadsDir := newBeadsDir(t)
		src := writeCaptureSource(t, "shot.png", "pixels")
		for _, id := range []string{"", ".", "..", "a/b", `a\b`, "a:b", "../x"} {
			if _, err := storeCapture(beadsDir, id, src, false); err == nil {
				t.Errorf("issue id %q was accepted", id)
			}
		}
		if _, err := os.Stat(filepath.Join(beadsDir, "x")); err == nil {
			t.Error("a refused id still created a directory outside captures/<id>/")
		}
		if _, err := storeCapture(beadsDir, "bd-1", writeCaptureSource(t, "a;b.png", "x"), false); err != nil {
			t.Errorf("a plain name with punctuation was refused: %v", err)
		}
		if _, err := storeCapture("", "bd-1", src, false); err == nil {
			t.Error("an empty beads dir was accepted")
		}
	})
}

// TestStoreCaptureFromLinkedWorktree builds a real `git worktree add` fixture:
// from inside the lane, the beads dir resolves to the main checkout's and the
// capture lands there, with a url bv resolves against the main checkout.
func TestStoreCaptureFromLinkedWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	primary := filepath.Join(root, "main")
	primaryBeads := filepath.Join(primary, ".beads")
	writeFileForWorktreeTest(t, filepath.Join(primaryBeads, "metadata.json"), []byte("{}\n"))
	runGitForWorktreeTest(t, primary, "init", "-q", "-b", "main")
	runGitForWorktreeTest(t, primary, "config", "user.email", "test@example.com")
	runGitForWorktreeTest(t, primary, "config", "user.name", "test")
	runGitForWorktreeTest(t, primary, "commit", "-q", "--allow-empty", "-m", "init")
	lane := filepath.Join(root, "lane")
	runGitForWorktreeTest(t, primary, "worktree", "add", "-q", lane, "-b", "lane")

	t.Setenv("BEADS_DIR", "")
	t.Setenv("BEADS_DB", "")
	t.Chdir(lane)
	// The lead writes the capture inside the lane (a relative --file path).
	writeFileForWorktreeTest(t, filepath.Join(lane, "out", "shot.png"), []byte("lane pixels"))

	beadsDir := beads.FindBeadsDir()
	if beadsDir == "" {
		t.Skip("beads dir discovery found nothing from the linked worktree in this environment")
	}
	if !samePathForTest(t, beadsDir, primaryBeads) {
		t.Fatalf("FindBeadsDir from the lane = %q, want the main checkout's %q", beadsDir, primaryBeads)
	}
	src, err := filepath.Abs(filepath.Join("out", "shot.png"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := storeCapture(beadsDir, "bd-1", src, false)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(primaryBeads, "captures", "bd-1", "shot.png")
	if !samePathForTest(t, got.Path, want) || got.URL != ".beads/captures/bd-1/shot.png" || !got.Copied {
		t.Errorf("storeCapture = %+v, want %s copied", got, want)
	}
	if body, err := os.ReadFile(want); err != nil || !bytes.Equal(body, []byte("lane pixels")) {
		t.Errorf("main checkout's capture = %q, %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(lane, ".beads", "captures")); err == nil {
		t.Error("the capture was also written under the lane")
	}
}

// samePathForTest compares two paths by file identity, so 8.3 names, symlinks
// and case differences do not matter.
func samePathForTest(t *testing.T, a, b string) bool {
	t.Helper()
	ai, err := os.Stat(a)
	if err != nil {
		t.Fatalf("stat %s: %v", a, err)
	}
	bi, err := os.Stat(b)
	if err != nil {
		t.Fatalf("stat %s: %v", b, err)
	}
	return os.SameFile(ai, bi)
}

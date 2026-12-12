package main

// link_capture.go: `bd link add <id> --file <path>` stores a capture file in
// the tracker's own captures directory and links it, so a lead working in a
// linked git worktree (a lane) lands its screenshots where the main checkout's
// viewer looks. See link_typed.go for the command itself.
//
// The file goes to <beadsDir>/captures/<id>/<name>, where beadsDir is the
// resolved beads directory (a linked worktree resolves to the main checkout's,
// and a .beads/redirect is followed). The link url is relative to the
// directory bv resolves capture paths against.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// capturesDirName is the directory under the beads dir that holds captures.
const capturesDirName = "captures"

// capturedFile is what storing one capture did.
type capturedFile struct {
	// URL is the link url: "/"-separated and relative to the directory bv
	// resolves capture paths against, never absolute.
	URL string `json:"-"`
	// Path is the absolute destination.
	Path string `json:"path"`
	// Copied is false when the destination already held these bytes.
	Copied bool `json:"copied"`
	// created is true when this call made the destination file (it did not
	// exist before), so a failed link write can remove it again.
	created bool
}

// captureURL returns the link url for captures/<id>/<name> under beadsDir.
// bv resolves capture paths against the beads dir's parent when the dir is
// named .beads or _beads, and against the beads dir itself otherwise (a
// redirect or BEADS_DIR to a dir with another name), so the url carries the
// ".beads/" prefix only in the first case.
func captureURL(beadsDir, issueID, name string) string {
	prefix := ""
	if base := filepath.Base(filepath.Clean(beadsDir)); base == ".beads" || base == "_beads" {
		prefix = base + "/"
	}
	return prefix + capturesDirName + "/" + issueID + "/" + name
}

// validateCaptureSegment refuses a name that could leave captures/<id>/ or that
// bv reports as invalid.
func validateCaptureSegment(what, s string) error {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\:`) || strings.ContainsRune(s, 0) {
		return fmt.Errorf("invalid %s %q for a capture path (no / \\ : and not . or ..)", what, s)
	}
	return nil
}

// storeCapture copies src into <beadsDir>/captures/<issueID>/ under its own
// base name.
//
//   - A destination that already holds the same bytes is left alone
//     (Copied=false), as is a source that already is the destination.
//   - A destination with different bytes is refused unless force is set.
//   - The copy is written to a temp name and renamed into place, so a watcher
//     never sees a half-written file.
//
// Every write goes through an os.Root on <beadsDir>/captures, which is what
// keeps it from escaping that directory.
func storeCapture(beadsDir, issueID, src string, force bool) (capturedFile, error) {
	var out capturedFile
	if beadsDir == "" {
		return out, errors.New("no beads directory")
	}
	if err := validateCaptureSegment("issue id", issueID); err != nil {
		return out, err
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, fmt.Errorf("--file %s: no such file", src)
		}
		return out, fmt.Errorf("--file %s: %w", src, err)
	}
	if srcInfo.IsDir() {
		return out, fmt.Errorf("--file %s: is a directory", src)
	}
	name := filepath.Base(src)
	if err := validateCaptureSegment("file name", name); err != nil {
		return out, err
	}

	capturesDir := filepath.Join(beadsDir, capturesDirName)
	if err := os.MkdirAll(capturesDir, 0o755); err != nil {
		return out, fmt.Errorf("create %s: %w", capturesDir, err)
	}
	root, err := os.OpenRoot(capturesDir)
	if err != nil {
		return out, fmt.Errorf("open %s: %w", capturesDir, err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(issueID, 0o755); err != nil {
		return out, fmt.Errorf("create %s: %w", filepath.Join(capturesDir, issueID), err)
	}

	rel := filepath.Join(issueID, name)
	out.Path = filepath.Join(capturesDir, rel)
	out.URL = captureURL(beadsDir, issueID, name)

	dstInfo, err := root.Stat(rel)
	switch {
	case err == nil:
		if dstInfo.IsDir() {
			return out, fmt.Errorf("%s is a directory", out.Path)
		}
		if os.SameFile(srcInfo, dstInfo) {
			return out, nil
		}
		same, cerr := sameContent(src, srcInfo, root, rel, dstInfo)
		if cerr != nil {
			return out, cerr
		}
		if same {
			return out, nil
		}
		if !force {
			return out, fmt.Errorf("%s/%s/%s already exists with different content; rerun with --force to replace it, or rename the source",
				capturesDirName, issueID, name)
		}
	case errors.Is(err, fs.ErrNotExist):
		out.created = true
	default:
		return out, fmt.Errorf("stat %s: %w", out.Path, err)
	}

	if err := copyIntoRoot(src, root, rel); err != nil {
		out.created = false
		return out, err
	}
	out.Copied = true
	return out, nil
}

// copyIntoRoot writes src to rel inside root through a temp name.
func copyIntoRoot(src string, root *os.Root, rel string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("--file %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	var tmp string
	var f *os.File
	for i := 0; ; i++ {
		tmp = fmt.Sprintf("%s.tmp-%d-%d", rel, os.Getpid(), i)
		f, err = root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || i > 100 {
			return fmt.Errorf("write %s: %w", rel, err)
		}
	}
	defer func() {
		if err != nil {
			_ = root.Remove(tmp)
		}
	}()
	if _, err = io.Copy(f, in); err != nil {
		_ = f.Close()
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", rel, err)
	}
	if err = root.Rename(tmp, rel); err != nil {
		// Some platforms refuse to rename onto an existing file.
		if rmErr := root.Remove(rel); rmErr == nil || errors.Is(rmErr, fs.ErrNotExist) {
			err = root.Rename(tmp, rel)
		}
		if err != nil {
			return fmt.Errorf("replace %s: %w", rel, err)
		}
	}
	return nil
}

// sameContent reports whether src and root/rel hold the same bytes, comparing
// sizes first and then fixed-size chunks.
func sameContent(src string, srcInfo fs.FileInfo, root *os.Root, rel string, dstInfo fs.FileInfo) (bool, error) {
	if srcInfo.Size() != dstInfo.Size() {
		return false, nil
	}
	a, err := os.Open(src)
	if err != nil {
		return false, fmt.Errorf("--file %s: %w", src, err)
	}
	defer func() { _ = a.Close() }()
	b, err := root.Open(rel)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", rel, err)
	}
	defer func() { _ = b.Close() }()
	bufA, bufB := make([]byte, 64*1024), make([]byte, 64*1024)
	for {
		na, errA := io.ReadFull(a, bufA)
		nb, errB := io.ReadFull(b, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		aDone := errors.Is(errA, io.EOF) || errors.Is(errA, io.ErrUnexpectedEOF)
		bDone := errors.Is(errB, io.EOF) || errors.Is(errB, io.ErrUnexpectedEOF)
		if errA != nil && !aDone {
			return false, errA
		}
		if errB != nil && !bDone {
			return false, errB
		}
		if aDone || bDone {
			return aDone == bDone, nil
		}
	}
}

package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/steveyegge/beads/internal/beads"
	"github.com/steveyegge/beads/internal/utils"
)

// warnExportIntoWorktreeCopy prints a warning to w when `bd export -o output`
// from a linked git worktree would write that worktree's own tracked copy of
// the tracker's export file. In a linked worktree bd resolves the beads dir to
// the main checkout, so auto-export writes main's .beads/issues.jsonl; an
// explicit -o resolves against the cwd and lands on the worktree's copy
// instead, which then conflicts when the worktree merges. The write still goes
// to output: this only tells the caller.
func warnExportIntoWorktreeCopy(w io.Writer, output string) {
	if output == "" {
		return
	}
	beadsDir := beads.FindBeadsDir()
	if beadsDir == "" {
		return
	}
	trackerExport := autoExportFilePath(beadsDir)
	worktreeRoot, ok := gitTopLevel("")
	if !ok {
		return
	}
	checkoutRoot, ok := gitTopLevel(beadsDir)
	if !ok {
		return
	}
	if msg := exportWorktreeCopyWarning(output, trackerExport, worktreeRoot, checkoutRoot); msg != "" {
		fmt.Fprintln(w, msg)
	}
}

// gitTopLevel returns the work tree top level of dir ("" means the current
// directory), or false when dir is not inside a work tree. Git's routing
// environment is scrubbed so an inherited GIT_DIR cannot answer for dir.
func gitTopLevel(dir string) (string, bool) {
	out, err := initArtifactGitCommand(dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", false
	}
	top := strings.TrimSpace(string(out))
	if top == "" {
		return "", false
	}
	return filepath.FromSlash(top), true
}

// exportWorktreeCopyWarning returns the warning for an export written to
// output, or "" when there is nothing to warn about. trackerExport is the
// absolute path of the export file inside the resolved beads dir, checkoutRoot
// is the work tree that holds that beads dir, and worktreeRoot is the work tree
// of the current directory. It warns only when the two work trees differ and
// output is the same file as trackerExport would be inside worktreeRoot.
// Comparison is case-insensitive where the filesystem is, after cleaning.
func exportWorktreeCopyWarning(output, trackerExport, worktreeRoot, checkoutRoot string) string {
	if output == "" || trackerExport == "" || worktreeRoot == "" || checkoutRoot == "" {
		return ""
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return ""
	}
	absTracker, err := filepath.Abs(trackerExport)
	if err != nil {
		return ""
	}
	if utils.PathsEqual(worktreeRoot, checkoutRoot) {
		return ""
	}
	rel, err := filepath.Rel(utils.CanonicalizePath(checkoutRoot), canonicalFilePath(absTracker))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// The tracker's export is not inside the checkout (BEADS_DIR elsewhere).
		return ""
	}
	worktreeCopy := filepath.Join(utils.CanonicalizePath(worktreeRoot), rel)
	if utils.NormalizePathForComparison(canonicalFilePath(absOutput)) != utils.NormalizePathForComparison(worktreeCopy) {
		return ""
	}
	return fmt.Sprintf("warning: writing %s, this worktree's copy of the export; the tracker's export is %s. "+
		"It will conflict when this worktree merges. Use -o %s, or drop -o to use the auto-export.",
		absOutput, absTracker, absTracker)
}

// canonicalFilePath resolves symlinks in the directory of path, which exists
// even when the file itself does not yet, and keeps the file name as given.
func canonicalFilePath(path string) string {
	return filepath.Join(utils.CanonicalizePath(filepath.Dir(path)), filepath.Base(path))
}

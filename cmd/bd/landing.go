package main

// landing.go: has a closed bead's commit reached the main branch?
//
// `bd close --commit <rev>` records the commit as a typed commit link (metadata
// link.commit, see link_typed.go) with two extra facts, the branch it was made
// on and the git repo it lives in. `bd orphans --unmerged` answers the reverse
// of the usual orphan report: closed beads whose commit is not reachable from
// the main branch yet (a lane closed its bead before the merge).
//
// Only facts are stored (sha, branch, repo). Reachability changes when a lane is
// merged, with no bd write involved, so it is computed whenever it is asked for.
// Everything here is local git: bd never fetches and never pushes.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/beads"
	"github.com/steveyegge/beads/issueops"
)

// linkKindCommit is the typed link kind a recorded commit is stored under.
const linkKindCommit = "commit"

// commitSHARe matches the url of a commit link this check can use: a hex hash of
// 7 to 64 characters (SHA-1 or SHA-256). Other urls ("owner/repo sha" text,
// GitHub URLs) are left alone.
var commitSHARe = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// landing states of one recorded commit.
const (
	landingOnMain    = "on_main"
	landingNotOnMain = "not_on_main"
	landingUnknown   = "unknown"
)

// landingGit runs git in dir and returns its trimmed stdout, git's exit code
// (0 on success, -1 when git could not be run at all) and, on failure, an error
// carrying git's first line of stderr. Hooks and templates are off (gitCmdInDir),
// replace refs are ignored, and exit codes are the caller's to read, as
// verifyWorktreeContainment does: exit 1 of merge-base --is-ancestor means "no".
func landingGit(ctx context.Context, dir string, args ...string) (string, int, error) {
	cmd := gitCmdInDir(ctx, dir, append([]string{"--no-replace-objects"}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	if err == nil {
		return out, 0, nil
	}
	msg := strings.TrimSpace(stderr.String())
	if first, _, _ := strings.Cut(msg, "\n"); first != "" {
		msg = first
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if msg == "" {
			msg = err.Error()
		}
		return out, exitErr.ExitCode(), errors.New(msg)
	}
	return out, -1, err
}

// trackerProjectDir is the directory the tracker belongs to: the parent of its
// beads directory, which from a linked git worktree is the main checkout's (the
// same lookup bd link add --file uses). "" when no tracker is found.
func trackerProjectDir() string {
	dir := beads.FindBeadsDir()
	if dir == "" {
		return ""
	}
	return filepath.Dir(dir)
}

// normalizeLandingPath makes two spellings of one directory comparable.
func normalizeLandingPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func sameLandingPath(a, b string) bool {
	a, b = normalizeLandingPath(a), normalizeLandingPath(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// gitRepoRoot returns the root of the git repository dir belongs to. A linked
// worktree maps to its main checkout, because the shared git directory is what
// names the repository.
func gitRepoRoot(ctx context.Context, dir string) (string, bool) {
	common, _, err := landingGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || common == "" {
		return "", false
	}
	common = filepath.FromSlash(common)
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common), true
	}
	// A bare repository is its own root; a submodule's git directory lives under
	// the superproject, so ask git for its work tree instead.
	if top, _, err := landingGit(ctx, dir, "rev-parse", "--show-toplevel"); err == nil && top != "" {
		return filepath.FromSlash(top), true
	}
	return common, true
}

// commitRepoField is the "repo" a commit link records: the repository root
// relative to the tracker's project directory, with forward slashes, and "" for
// the tracker's own repository (a linked lane included).
func commitRepoField(ctx context.Context, projectDir, repoDir string) string {
	root, ok := gitRepoRoot(ctx, repoDir)
	if !ok || projectDir == "" {
		return ""
	}
	if own, ok := gitRepoRoot(ctx, projectDir); ok && sameLandingPath(own, root) {
		return ""
	}
	rel, err := filepath.Rel(normalizeLandingPath(projectDir), normalizeLandingPath(root))
	if err != nil {
		// Another drive: only the absolute path can name it.
		return filepath.ToSlash(normalizeLandingPath(root))
	}
	if rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// resolveCommitLink validates --commit and turns it into the typed link to record,
// before anything is closed. rev is resolved in repoDir ("" means the current
// directory) to the full lowercase commit hash: the url is the link's dedupe key,
// so "c930826" and the full hash must not become two links. branch, when empty,
// is the current branch, kept only when it contains the commit (closing from the
// main checkout with a lane's hash must not record "main"); a detached HEAD has
// none.
func resolveCommitLink(ctx context.Context, projectDir, repoDir, rev, branch string) (typedLink, error) {
	if repoDir == "" {
		repoDir = "."
	}
	where := repoDir
	if abs, absErr := filepath.Abs(repoDir); absErr == nil {
		where = abs
	}
	if info, statErr := os.Stat(repoDir); statErr != nil || !info.IsDir() {
		return typedLink{}, fmt.Errorf("--commit-repo %s: not a git repository; nothing was closed", where)
	}
	if _, _, gitErr := landingGit(ctx, repoDir, "rev-parse", "--git-dir"); gitErr != nil {
		return typedLink{}, fmt.Errorf("--commit-repo %s: not a git repository; nothing was closed", where)
	}
	sha, _, err := landingGit(ctx, repoDir, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil || !commitSHARe.MatchString(sha) {
		return typedLink{}, fmt.Errorf("--commit %s: not a commit in %s; nothing was closed", rev, where)
	}
	sha = strings.ToLower(sha)
	if branch == "" {
		if name, _, err := landingGit(ctx, repoDir, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && name != "" {
			if _, code, _ := landingGit(ctx, repoDir, "merge-base", "--is-ancestor", sha, "HEAD"); code == 0 {
				branch = name
			}
		}
	}
	return typedLink{
		URL:    sha,
		Branch: branch,
		Repo:   commitRepoField(ctx, projectDir, repoDir),
	}, nil
}

// closeCommit is what bd close --commit records: the link, and the flags that
// repeat the same call (for the retry hint when a link write fails).
type closeCommit struct {
	Link       typedLink
	RetryFlags string // e.g. " --commit <hash> --branch lane2 --commit-repo ../app"
}

// retryFlagValue quotes a flag value for the retry hint when it needs it.
func retryFlagValue(v string) string {
	if strings.ContainsAny(v, " \t\"'") {
		return strconv.Quote(v)
	}
	return v
}

// closeCommitFromFlags reads --commit, --branch and --commit-repo of bd close. It
// returns nil when --commit is not given, and refuses --branch or --commit-repo
// without it. A bad revision is an error here, ahead of the close, so nothing is
// closed.
func closeCommitFromFlags(ctx context.Context, cmd *cobra.Command) (*closeCommit, error) {
	rev, _ := cmd.Flags().GetString("commit")
	branch, _ := cmd.Flags().GetString("branch")
	repo, _ := cmd.Flags().GetString("commit-repo")
	rev, branch, repo = strings.TrimSpace(rev), strings.TrimSpace(branch), strings.TrimSpace(repo)
	if !cmd.Flags().Changed("commit") {
		if branch != "" || repo != "" {
			return nil, errors.New("--branch and --commit-repo only apply with --commit")
		}
		return nil, nil
	}
	if rev == "" {
		return nil, errors.New("--commit needs a revision (for example --commit HEAD)")
	}
	if err := validateLinkKind(linkKindCommit); err != nil {
		return nil, fmt.Errorf("--commit: %v; nothing was closed", err)
	}
	link, err := resolveCommitLink(ctx, trackerProjectDir(), repo, rev, branch)
	if err != nil {
		return nil, err
	}
	link.At = time.Now().UTC().Format(time.RFC3339)
	link.By = currentActor()
	retry := " --commit " + link.URL
	if link.Branch != "" {
		retry += " --branch " + retryFlagValue(link.Branch)
	}
	if repo != "" {
		retry += " --commit-repo " + retryFlagValue(repo)
	}
	return &closeCommit{Link: link, RetryFlags: retry}, nil
}

// recordCloseCommit writes the commit link on every id that settled closed
// (a real close or an already-closed no-op: re-closing is how a second commit, or
// a commit from another repo, is attached). It is quiet on success. A write that
// fails after the close is a warning naming the retry, and a closeIDFailure so the
// command exits non-zero.
func recordCloseCommit(ctx context.Context, ids []string, commit *closeCommit) []closeIDFailure {
	link := commit.Link
	var failures []closeIDFailure
	seen := map[string]bool{}
	for _, raw := range ids {
		if seen[raw] {
			continue
		}
		seen[raw] = true
		if err := recordCommitLink(ctx, raw, link); err != nil {
			fmt.Fprintf(os.Stderr, "warning: closed %s but did not record commit %s: %v; run bd close %s%s again\n",
				printedIssueID(raw), shortSHA(link.URL), err, printedIssueID(raw), commit.RetryFlags)
			failures = append(failures, closeIDFailure{ID: raw, Error: fmt.Sprintf("did not record commit %s: %v", shortSHA(link.URL), err)})
		}
	}
	return failures
}

func recordCommitLink(ctx context.Context, rawID string, link typedLink) error {
	id, meta, _, err := readIssueMetadataForLinks(ctx, rawID)
	if err != nil {
		return err
	}
	links, _, _ := upsertLink(linksOfKind(meta, linkKindCommit), link, true)
	return writeLinkKinds(ctx, id, map[string][]typedLink{linkKindCommit: links}, issueops.IssuePatch{})
}

// withCloseCommit sets the commit on each closed-issue entry whose link was
// recorded (not in failed).
func withCloseCommit(entries []closedIssueJSON, commit *closeCommit, failed []closeIDFailure) {
	if commit == nil {
		return
	}
	skip := map[string]bool{}
	for _, f := range failed {
		skip[f.ID] = true
	}
	shown := commit.Link
	shown.Kind = linkKindCommit
	for i := range entries {
		if entries[i].Issue == nil || skip[entries[i].ID] {
			continue
		}
		c := shown
		entries[i].Commit = &c
	}
}

func shortSHA(sha string) string {
	if len(sha) > 9 {
		return sha[:9]
	}
	return sha
}

// describeCommitLink spells a commit link for people: "<sha9> on <branch> (<repo>)",
// without the parts that are empty.
func describeCommitLink(l typedLink) string {
	s := shortSHA(l.URL)
	if l.Branch != "" {
		s += " on " + l.Branch
	}
	if l.Repo != "" {
		s += " (" + l.Repo + ")"
	}
	return s
}

// mainRefResult is the main branch of one repository, or why there is none.
type mainRefResult struct {
	Name string // short name for people: main, origin/main, or the --merged-into value
	OID  string
	Err  string // "" when Name and OID are set
}

// resolveMainRef finds the commit "main" means in dir, from local refs only.
// override (--merged-into) wins. Otherwise git's own default branch:
// refs/remotes/origin/HEAD names it, and the local branch of that name comes
// before the remote-tracking one, so a lane merged by hand but not pushed yet
// counts as landed. Without origin/HEAD: refs/heads/main, then refs/heads/master.
func resolveMainRef(ctx context.Context, dir, override string) mainRefResult {
	if _, _, err := landingGit(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return mainRefResult{Err: "not a git repository"}
	}
	verify := func(ref string) (string, bool) {
		oid, _, err := landingGit(ctx, dir, "rev-parse", "--verify", "-q", "--end-of-options", ref+"^{commit}")
		return oid, err == nil && oid != ""
	}
	if override != "" {
		oid, ok := verify(override)
		if !ok {
			return mainRefResult{Err: fmt.Sprintf("--merged-into %s is not a commit here", override)}
		}
		return mainRefResult{Name: override, OID: oid}
	}
	var candidates []string
	if head, _, err := landingGit(ctx, dir, "symbolic-ref", "-q", "refs/remotes/origin/HEAD"); err == nil {
		if name, ok := strings.CutPrefix(head, "refs/remotes/origin/"); ok && name != "" {
			candidates = append(candidates, "refs/heads/"+name, "refs/remotes/origin/"+name)
		}
	}
	candidates = append(candidates, "refs/heads/main", "refs/heads/master")
	for _, ref := range candidates {
		if oid, ok := verify(ref); ok {
			name := strings.TrimPrefix(ref, "refs/heads/")
			name = strings.TrimPrefix(name, "refs/remotes/")
			return mainRefResult{Name: name, OID: oid}
		}
	}
	return mainRefResult{Err: "no main branch"}
}

// landingCommit is one recorded commit and where it stands against main.
type landingCommit struct {
	SHA     string `json:"sha"`
	Branch  string `json:"branch,omitempty"`
	Repo    string `json:"repo,omitempty"`
	MainRef string `json:"main_ref,omitempty"`
	State   string `json:"state"`
	Reason  string `json:"-"` // why the state is unknown
}

// landingChecker decides, per recorded commit, whether main contains it. The main
// ref is resolved once per repository directory.
type landingChecker struct {
	projectDir string
	mergedInto string
	mains      map[string]mainRefResult
}

func newLandingChecker(projectDir, mergedInto string) *landingChecker {
	return &landingChecker{projectDir: projectDir, mergedInto: mergedInto, mains: map[string]mainRefResult{}}
}

// repoDir is the directory a commit link's git commands run in: the tracker's
// project directory joined with its recorded repo ("" is the tracker's own).
func (c *landingChecker) repoDir(repo string) string {
	switch {
	case repo == "":
		if c.projectDir == "" {
			return "."
		}
		return c.projectDir
	case filepath.IsAbs(filepath.FromSlash(repo)):
		return filepath.FromSlash(repo)
	default:
		return filepath.Join(c.projectDir, filepath.FromSlash(repo))
	}
}

func (c *landingChecker) check(ctx context.Context, l typedLink) landingCommit {
	out := landingCommit{SHA: strings.ToLower(l.URL), Branch: l.Branch, Repo: l.Repo, State: landingUnknown}
	dir := c.repoDir(l.Repo)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		out.Reason = "repository directory not found"
		return out
	}
	main, ok := c.mains[dir]
	if !ok {
		main = resolveMainRef(ctx, dir, c.mergedInto)
		c.mains[dir] = main
	}
	if main.Err != "" {
		out.Reason = main.Err
		return out
	}
	out.MainRef = main.Name
	if _, _, err := landingGit(ctx, dir, "cat-file", "-e", out.SHA+"^{commit}"); err != nil {
		out.Reason = "commit not found in the repository"
		return out
	}
	_, code, err := landingGit(ctx, dir, "merge-base", "--is-ancestor", out.SHA, main.OID)
	switch {
	case code == 0:
		out.State = landingOnMain
	case code == 1:
		out.State = landingNotOnMain
	default:
		out.Reason = fmt.Sprintf("could not compare with %s: %v", main.Name, err)
	}
	return out
}

// unmergedIssueOutput is one finding of bd orphans --unmerged --json.
type unmergedIssueOutput struct {
	IssueID  string          `json:"issue_id"`
	Title    string          `json:"title"`
	Status   string          `json:"status"`
	ClosedAt *time.Time      `json:"closed_at,omitempty"`
	Commits  []landingCommit `json:"commits"`
}

// notCheckedSummary names the commits that could not be checked, grouped by repo
// and reason, or "" when every commit was checked.
func notCheckedSummary(unknown []landingCommit) string {
	if len(unknown) == 0 {
		return ""
	}
	groups := map[string]bool{}
	for _, u := range unknown {
		repo := u.Repo
		if repo == "" {
			repo = "."
		}
		groups[repo+": "+u.Reason] = true
	}
	names := make([]string, 0, len(groups))
	for g := range groups {
		names = append(names, g)
	}
	sort.Strings(names)
	return fmt.Sprintf("%d commit(s) not checked: %s", len(unknown), strings.Join(names, "; "))
}

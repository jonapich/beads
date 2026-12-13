package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/types"
)

// landingRun runs git in dir for a fixture, with an identity and no signing so
// the host's configuration cannot change the outcome.
func landingRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.name=Landing Test", "-c", "user.email=landing@example.com",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=",
	}, args...)
	cmd := gitCommand(full...)
	cmd.Dir = dir
	cmd.Env = scrubGitHookEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// newLandingRepo makes a repo on branch main with one commit.
func newLandingRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	landingRun(t, dir, "init", "-q", "-b", "main")
	landingCommitFile(t, dir, "one.txt", "one")
	return dir
}

// landingCommitFile commits a file in dir and returns the new commit's hash.
func landingCommitFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	landingRun(t, dir, "add", name)
	landingRun(t, dir, "commit", "-q", "-m", "add "+name)
	return landingRun(t, dir, "rev-parse", "HEAD")
}

func TestResolveCommitLinkFullHash(t *testing.T) {
	repo := newLandingRepo(t)
	head := landingRun(t, repo, "rev-parse", "HEAD")

	link, err := resolveCommitLink(context.Background(), repo, repo, "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	if link.URL != head || len(link.URL) < 40 {
		t.Errorf("URL = %q, want the full hash %q", link.URL, head)
	}
	if link.Branch != "main" {
		t.Errorf("Branch = %q, want main (HEAD is on main and contains itself)", link.Branch)
	}
	if link.Repo != "" {
		t.Errorf("Repo = %q, want empty for the tracker's own repo", link.Repo)
	}

	// An abbreviated hash lands on the same url, so the dedupe key is the same.
	short, err := resolveCommitLink(context.Background(), repo, repo, head[:9], "")
	if err != nil {
		t.Fatal(err)
	}
	if short.URL != head {
		t.Errorf("short rev resolved to %q, want %q", short.URL, head)
	}
}

func TestResolveCommitLinkBranchOnlyWhenReachable(t *testing.T) {
	repo := newLandingRepo(t)
	landingRun(t, repo, "checkout", "-q", "-b", "lane2")
	laneSHA := landingCommitFile(t, repo, "lane.txt", "lane")

	t.Run("on the lane", func(t *testing.T) {
		link, err := resolveCommitLink(context.Background(), repo, repo, "HEAD", "")
		if err != nil {
			t.Fatal(err)
		}
		if link.Branch != "lane2" {
			t.Errorf("Branch = %q, want lane2", link.Branch)
		}
	})

	t.Run("lane hash closed from main", func(t *testing.T) {
		landingRun(t, repo, "checkout", "-q", "main")
		link, err := resolveCommitLink(context.Background(), repo, repo, laneSHA, "")
		if err != nil {
			t.Fatal(err)
		}
		if link.Branch != "" {
			t.Errorf("Branch = %q, want empty: main does not contain the lane's commit", link.Branch)
		}
	})

	t.Run("explicit branch wins", func(t *testing.T) {
		link, err := resolveCommitLink(context.Background(), repo, repo, laneSHA, "lane2")
		if err != nil {
			t.Fatal(err)
		}
		if link.Branch != "lane2" {
			t.Errorf("Branch = %q, want lane2", link.Branch)
		}
	})

	t.Run("detached head", func(t *testing.T) {
		landingRun(t, repo, "checkout", "-q", "--detach", laneSHA)
		link, err := resolveCommitLink(context.Background(), repo, repo, "HEAD", "")
		if err != nil {
			t.Fatal(err)
		}
		if link.Branch != "" {
			t.Errorf("Branch = %q, want empty on a detached HEAD", link.Branch)
		}
	})
}

func TestResolveCommitLinkBadRevision(t *testing.T) {
	repo := newLandingRepo(t)
	_, err := resolveCommitLink(context.Background(), repo, repo, "no-such-ref", "")
	if err == nil {
		t.Fatal("a bad revision resolved")
	}
	if !strings.Contains(err.Error(), "not a commit") || !strings.Contains(err.Error(), "nothing was closed") {
		t.Errorf("error = %v, want it to say the revision is not a commit and nothing was closed", err)
	}
	// A revision that looks like a flag is a revision, never an option.
	if _, err := resolveCommitLink(context.Background(), repo, repo, "--all", ""); err == nil {
		t.Error("--all resolved as a revision")
	}
	// A directory that is not a repository is the same refusal.
	if _, err := resolveCommitLink(context.Background(), repo, t.TempDir(), "HEAD", ""); err == nil {
		t.Error("a revision resolved outside any repository")
	}
}

func TestResolveCommitLinkRepoField(t *testing.T) {
	t.Run("linked worktree maps to the tracker's own repo", func(t *testing.T) {
		repo := newLandingRepo(t)
		lane := filepath.Join(t.TempDir(), "lane")
		landingRun(t, repo, "worktree", "add", "-q", lane, "-b", "lane")
		landingCommitFile(t, lane, "lane.txt", "lane")

		// The tracker's project dir is the main checkout's, also from the lane.
		link, err := resolveCommitLink(context.Background(), repo, lane, "HEAD", "")
		if err != nil {
			t.Fatal(err)
		}
		if link.Repo != "" {
			t.Errorf("Repo = %q, want empty from a linked worktree", link.Repo)
		}
		if link.Branch != "lane" {
			t.Errorf("Branch = %q, want lane", link.Branch)
		}
	})

	t.Run("child repo", func(t *testing.T) {
		root := t.TempDir()
		child := filepath.Join(root, "beads")
		if err := os.MkdirAll(child, 0o755); err != nil {
			t.Fatal(err)
		}
		landingRun(t, child, "init", "-q", "-b", "main")
		landingCommitFile(t, child, "a.txt", "a")

		link, err := resolveCommitLink(context.Background(), root, child, "HEAD", "")
		if err != nil {
			t.Fatal(err)
		}
		if link.Repo != "beads" {
			t.Errorf("Repo = %q, want beads", link.Repo)
		}
		// Resolved from a subdirectory of the child, it is the same repo.
		sub := filepath.Join(child, "pkg")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		link, err = resolveCommitLink(context.Background(), root, sub, "HEAD", "")
		if err != nil {
			t.Fatal(err)
		}
		if link.Repo != "beads" {
			t.Errorf("Repo from a subdirectory = %q, want beads", link.Repo)
		}
	})

	t.Run("tracker in a subdirectory of its repo", func(t *testing.T) {
		repo := newLandingRepo(t)
		project := filepath.Join(repo, "tracker")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatal(err)
		}
		link, err := resolveCommitLink(context.Background(), project, repo, "HEAD", "")
		if err != nil {
			t.Fatal(err)
		}
		if link.Repo != "" {
			t.Errorf("Repo = %q, want empty: the tracker lives in this repo", link.Repo)
		}
	})
}

func TestUpsertLinkKeepsCommitFacts(t *testing.T) {
	sha := strings.Repeat("a", 40)
	links := []typedLink{{URL: sha, Branch: "lane2", Repo: "beads", Note: "first"}}

	// Re-adding the same commit with no branch or repo keeps both, and the note
	// when asked to.
	got, entry, status := upsertLink(links, typedLink{URL: sha, At: "now"}, true)
	if status != "updated" || len(got) != 1 {
		t.Fatalf("status = %q, links = %+v, want one updated link", status, got)
	}
	if entry.Branch != "lane2" || entry.Repo != "beads" || entry.Note != "first" {
		t.Errorf("entry = %+v, want branch, repo and note kept", entry)
	}

	// A new branch replaces the old one; an empty repo still keeps the old.
	got, entry, _ = upsertLink(got, typedLink{URL: sha, Branch: "main"}, true)
	if entry.Branch != "main" || entry.Repo != "beads" {
		t.Errorf("entry = %+v, want branch main and repo beads", entry)
	}

	// A different url is a second link.
	got, _, status = upsertLink(got, typedLink{URL: strings.Repeat("b", 40), Repo: "app"}, true)
	if status != "added" || len(got) != 2 {
		t.Errorf("status = %q, links = %d, want a second link added", status, len(got))
	}
}

func TestTypedLinkRoundTripKeepsBranchAndRepo(t *testing.T) {
	in := []typedLink{{URL: strings.Repeat("c", 40), Branch: "lane2", Repo: "beads", By: "me"}}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	meta := map[string]json.RawMessage{metaLinkPrefix + linkKindCommit: raw}
	out := linksOfKind(meta, linkKindCommit)
	if len(out) != 1 || out[0].Branch != "lane2" || out[0].Repo != "beads" {
		t.Errorf("round trip = %+v, want branch and repo kept", out)
	}
	if !strings.Contains(string(raw), `"branch":"lane2"`) || !strings.Contains(string(raw), `"repo":"beads"`) {
		t.Errorf("stored entry = %s, want branch and repo keys", raw)
	}
}

func TestDescribeCommitLink(t *testing.T) {
	sha := "c930826cb" + strings.Repeat("0", 31)
	tests := []struct {
		l    typedLink
		want string
	}{
		{typedLink{URL: sha}, "c930826cb"},
		{typedLink{URL: sha, Branch: "lane2"}, "c930826cb on lane2"},
		{typedLink{URL: sha, Branch: "lane2", Repo: "beads"}, "c930826cb on lane2 (beads)"},
		{typedLink{URL: sha, Repo: "beads"}, "c930826cb (beads)"},
		{typedLink{URL: "abc1234"}, "abc1234"},
	}
	for _, tt := range tests {
		if got := describeCommitLink(tt.l); got != tt.want {
			t.Errorf("describeCommitLink(%+v) = %q, want %q", tt.l, got, tt.want)
		}
	}
}

func TestResolveMainRef(t *testing.T) {
	ctx := context.Background()

	t.Run("main", func(t *testing.T) {
		repo := newLandingRepo(t)
		got := resolveMainRef(ctx, repo, "")
		if got.Err != "" || got.Name != "main" || got.OID != landingRun(t, repo, "rev-parse", "main") {
			t.Errorf("resolveMainRef = %+v, want main at its tip", got)
		}
	})

	t.Run("master when there is no main", func(t *testing.T) {
		repo := newLandingRepo(t)
		landingRun(t, repo, "branch", "-m", "main", "master")
		if got := resolveMainRef(ctx, repo, ""); got.Err != "" || got.Name != "master" {
			t.Errorf("resolveMainRef = %+v, want master", got)
		}
	})

	t.Run("no main branch", func(t *testing.T) {
		repo := newLandingRepo(t)
		landingRun(t, repo, "branch", "-m", "main", "trunk")
		if got := resolveMainRef(ctx, repo, ""); got.Err != "no main branch" {
			t.Errorf("resolveMainRef = %+v, want the no main branch reason", got)
		}
	})

	t.Run("override", func(t *testing.T) {
		repo := newLandingRepo(t)
		landingRun(t, repo, "branch", "release")
		if got := resolveMainRef(ctx, repo, "release"); got.Err != "" || got.Name != "release" {
			t.Errorf("resolveMainRef(release) = %+v, want release", got)
		}
		if got := resolveMainRef(ctx, repo, "nope"); got.Err == "" {
			t.Errorf("resolveMainRef(nope) = %+v, want an error", got)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		if got := resolveMainRef(ctx, t.TempDir(), ""); got.Err != "not a git repository" {
			t.Errorf("resolveMainRef = %+v, want not a git repository", got)
		}
	})

	t.Run("origin default branch with a local copy wins", func(t *testing.T) {
		// origin/HEAD names develop; the local develop is ahead of origin/develop
		// (a lane merged by hand, not pushed), and it is the one that counts.
		origin := newLandingRepo(t)
		landingRun(t, origin, "branch", "-m", "main", "develop")
		clone := filepath.Join(t.TempDir(), "clone")
		landingRun(t, filepath.Dir(clone), "clone", "-q", origin, clone)
		local := landingCommitFile(t, clone, "local.txt", "local")
		got := resolveMainRef(ctx, clone, "")
		if got.Err != "" || got.Name != "develop" || got.OID != local {
			t.Errorf("resolveMainRef = %+v, want local develop at %s", got, local)
		}
	})
}

func TestLandingChecker(t *testing.T) {
	ctx := context.Background()
	repo := newLandingRepo(t)
	landingRun(t, repo, "checkout", "-q", "-b", "lane2")
	laneSHA := landingCommitFile(t, repo, "lane.txt", "lane")
	landingRun(t, repo, "checkout", "-q", "main")
	mainSHA := landingRun(t, repo, "rev-parse", "main")

	check := func(c *landingChecker, l typedLink) landingCommit {
		t.Helper()
		return c.check(ctx, l)
	}

	got := check(newLandingChecker(repo, ""), typedLink{URL: laneSHA, Branch: "lane2"})
	if got.State != landingNotOnMain || got.MainRef != "main" || got.Branch != "lane2" {
		t.Errorf("lane commit = %+v, want not_on_main against main", got)
	}
	if got := check(newLandingChecker(repo, ""), typedLink{URL: mainSHA}); got.State != landingOnMain {
		t.Errorf("main commit = %+v, want on_main", got)
	}

	// --merged-into: the lane is on itself, and main is not on the lane's parent
	// side, so checking against lane2 flips the lane commit.
	if got := check(newLandingChecker(repo, "lane2"), typedLink{URL: laneSHA}); got.State != landingOnMain || got.MainRef != "lane2" {
		t.Errorf("lane commit against lane2 = %+v, want on_main", got)
	}

	// Merging the lane flips it, with no change to the link.
	landingRun(t, repo, "merge", "-q", "--no-ff", "-m", "merge lane2", "lane2")
	if got := check(newLandingChecker(repo, ""), typedLink{URL: laneSHA}); got.State != landingOnMain {
		t.Errorf("after the merge = %+v, want on_main", got)
	}

	// Unknown: the repo directory is missing, the hash is not in the repo, or
	// there is no main branch. None is ever flagged.
	for name, tc := range map[string]struct {
		checker *landingChecker
		link    typedLink
		reason  string
	}{
		"missing repo":  {newLandingChecker(repo, ""), typedLink{URL: laneSHA, Repo: "gone"}, "directory not found"},
		"unknown hash":  {newLandingChecker(repo, ""), typedLink{URL: strings.Repeat("1", 40)}, "not found"},
		"bad override":  {newLandingChecker(repo, "nope"), typedLink{URL: laneSHA}, "--merged-into nope"},
		"not a git dir": {newLandingChecker(t.TempDir(), ""), typedLink{URL: laneSHA}, "not a git repository"},
	} {
		got := check(tc.checker, tc.link)
		if got.State != landingUnknown || !strings.Contains(got.Reason, tc.reason) {
			t.Errorf("%s = %+v, want unknown with %q", name, got, tc.reason)
		}
	}
}

func commitIssue(id, title string, status types.Status, links ...typedLink) *types.Issue {
	raw, _ := json.Marshal(links)
	meta, _ := json.Marshal(map[string]json.RawMessage{metaLinkPrefix + linkKindCommit: raw})
	return &types.Issue{ID: id, Title: title, Status: status, Metadata: meta}
}

func TestFindUnmergedIssues(t *testing.T) {
	ctx := context.Background()
	repo := newLandingRepo(t)
	landingRun(t, repo, "checkout", "-q", "-b", "lane2")
	laneSHA := landingCommitFile(t, repo, "lane.txt", "lane")
	landingRun(t, repo, "checkout", "-q", "main")
	mainSHA := landingRun(t, repo, "rev-parse", "main")

	issues := []*types.Issue{
		commitIssue("bd-3", "landed", types.StatusClosed, typedLink{URL: mainSHA}),
		commitIssue("bd-2", "lane work", types.StatusClosed, typedLink{URL: laneSHA, Branch: "lane2"}, typedLink{URL: mainSHA}),
		commitIssue("bd-1", "lane and a missing repo", types.StatusClosed,
			typedLink{URL: laneSHA, Branch: "lane2"}, typedLink{URL: laneSHA, Repo: "gone"}),
		commitIssue("bd-4", "free text url", types.StatusClosed, typedLink{URL: "owner/repo " + laneSHA}),
		commitIssue("bd-5", "still open", types.StatusOpen, typedLink{URL: laneSHA}),
	}
	found, unknown := findUnmergedIssues(ctx, issues, newLandingChecker(repo, ""))

	if len(found) != 2 || found[0].IssueID != "bd-1" || found[1].IssueID != "bd-2" {
		t.Fatalf("found = %+v, want bd-1 and bd-2 in id order", found)
	}
	// Only the commits that are off main are listed.
	if len(found[1].Commits) != 1 || found[1].Commits[0].SHA != laneSHA || found[1].Commits[0].State != landingNotOnMain {
		t.Errorf("bd-2 commits = %+v, want the lane commit only", found[1].Commits)
	}
	if len(unknown) != 1 || unknown[0].Repo != "gone" {
		t.Fatalf("unknown = %+v, want the one commit in the missing repo", unknown)
	}
	if got, want := notCheckedSummary(unknown), "1 commit(s) not checked: gone: repository directory not found"; got != want {
		t.Errorf("notCheckedSummary = %q, want %q", got, want)
	}

	// The JSON shape of one finding.
	raw, err := json.Marshal(found[1])
	if err != nil {
		t.Fatal(err)
	}
	var shape map[string]any
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"issue_id", "title", "status", "commits"} {
		if _, ok := shape[key]; !ok {
			t.Errorf("finding lacks %q: %s", key, raw)
		}
	}
	commit := shape["commits"].([]any)[0].(map[string]any)
	for _, key := range []string{"sha", "branch", "main_ref", "state"} {
		if _, ok := commit[key]; !ok {
			t.Errorf("commit lacks %q: %s", key, raw)
		}
	}
	if commit["state"] != "not_on_main" || commit["main_ref"] != "main" || commit["branch"] != "lane2" {
		t.Errorf("commit = %v, want state not_on_main, main_ref main, branch lane2", commit)
	}
	if _, ok := commit["reason"]; ok {
		t.Errorf("commit exposes its internal reason: %s", raw)
	}

	// Merging the lane clears it.
	landingRun(t, repo, "merge", "-q", "--no-ff", "-m", "merge lane2", "lane2")
	found, _ = findUnmergedIssues(ctx, issues, newLandingChecker(repo, ""))
	if len(found) != 0 {
		t.Errorf("after the merge found = %+v, want none", found)
	}
}

func TestCloseCommitFromFlags(t *testing.T) {
	newCmd := func() *cobra.Command {
		c := &cobra.Command{Use: "close"}
		c.Flags().String("commit", "", "")
		c.Flags().String("branch", "", "")
		c.Flags().String("commit-repo", "", "")
		return c
	}
	ctx := context.Background()

	t.Run("no commit is nil", func(t *testing.T) {
		link, err := closeCommitFromFlags(ctx, newCmd())
		if err != nil || link != nil {
			t.Errorf("= %+v, %v, want nil, nil", link, err)
		}
	})

	t.Run("branch or repo alone is an error", func(t *testing.T) {
		for _, flag := range []string{"branch", "commit-repo"} {
			c := newCmd()
			if err := c.Flags().Set(flag, "x"); err != nil {
				t.Fatal(err)
			}
			if _, err := closeCommitFromFlags(ctx, c); err == nil || !strings.Contains(err.Error(), "--commit") {
				t.Errorf("--%s alone: err = %v, want it to name --commit", flag, err)
			}
		}
	})

	t.Run("empty commit is an error", func(t *testing.T) {
		c := newCmd()
		if err := c.Flags().Set("commit", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := closeCommitFromFlags(ctx, c); err == nil {
			t.Error("an empty --commit was accepted")
		}
	})

	t.Run("bad revision", func(t *testing.T) {
		repo := newLandingRepo(t)
		c := newCmd()
		_ = c.Flags().Set("commit", "no-such-ref")
		_ = c.Flags().Set("commit-repo", repo)
		if _, err := closeCommitFromFlags(ctx, c); err == nil || !strings.Contains(err.Error(), "nothing was closed") {
			t.Errorf("err = %v, want nothing was closed", err)
		}
	})

	t.Run("resolves in the named repo", func(t *testing.T) {
		repo := newLandingRepo(t)
		head := landingRun(t, repo, "rev-parse", "HEAD")
		c := newCmd()
		_ = c.Flags().Set("commit", "HEAD")
		_ = c.Flags().Set("commit-repo", repo)
		link, err := closeCommitFromFlags(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		if link == nil || link.Link.URL != head || link.Link.At == "" {
			t.Errorf("link = %+v, want the full hash and a timestamp", link)
		}
		// The retry hint repeats the call: the full hash, the branch, and the
		// --commit-repo exactly as typed.
		want := " --commit " + head + " --branch main --commit-repo " + repo
		if link != nil && link.RetryFlags != want {
			t.Errorf("RetryFlags = %q, want %q", link.RetryFlags, want)
		}
	})

	t.Run("missing or non-repository commit-repo", func(t *testing.T) {
		for name, dir := range map[string]string{
			"missing":        filepath.Join(t.TempDir(), "gone"),
			"not a git repo": t.TempDir(),
		} {
			c := newCmd()
			_ = c.Flags().Set("commit", "HEAD")
			_ = c.Flags().Set("commit-repo", dir)
			_, err := closeCommitFromFlags(ctx, c)
			if err == nil || !strings.Contains(err.Error(), "--commit-repo") || !strings.Contains(err.Error(), "not a git repository") || !strings.Contains(err.Error(), "nothing was closed") {
				t.Errorf("%s: err = %v, want a --commit-repo not a git repository refusal", name, err)
			}
		}
	})
}

// TestReportCloseOutcomeCommitFailures: a closed issue whose commit link was not
// written is reported apart from the close refusals.
func TestReportCloseOutcomeCommitFailures(t *testing.T) {
	capture := func(t *testing.T, jsonOut bool, failures, commitFailures []closeIDFailure, total int) (string, error) {
		t.Helper()
		var err error
		out := captureStderr(t, func() {
			err = reportCloseOutcome(failures, commitFailures, "c930826cb", total, "", jsonOut)
		})
		return out, err
	}
	commitOnly := []closeIDFailure{{ID: "bd-2", Error: "did not record commit c930826cb: boom"}}
	refused := []closeIDFailure{{ID: "bd-1", Error: "refused"}}

	t.Run("commit failures only, text", func(t *testing.T) {
		out, err := capture(t, false, nil, commitOnly, 2)
		if err == nil {
			t.Error("want a non-zero exit")
		}
		if !strings.Contains(out, "commit c930826cb not recorded on 1 of 2 closed issues") || strings.Contains(out, "failed to close") {
			t.Errorf("stderr = %q", out)
		}
	})

	t.Run("both, text", func(t *testing.T) {
		out, _ := capture(t, false, refused, commitOnly, 3)
		if !strings.Contains(out, "1 of 3 issues failed to close; commit c930826cb not recorded on 1") {
			t.Errorf("stderr = %q", out)
		}
	})

	t.Run("one id stays quiet", func(t *testing.T) {
		out, err := capture(t, false, nil, commitOnly, 1)
		if err == nil || out != "" {
			t.Errorf("err = %v, stderr = %q, want a non-zero exit and no summary", err, out)
		}
	})

	t.Run("json keeps the closed id out of failed", func(t *testing.T) {
		out, err := capture(t, true, nil, commitOnly, 2)
		if err == nil {
			t.Error("want a non-zero exit")
		}
		var payload struct {
			Error             string           `json:"error"`
			Failed            []closeIDFailure `json:"failed"`
			CommitNotRecorded []closeIDFailure `json:"commit_not_recorded"`
		}
		if jsonErr := json.Unmarshal([]byte(out), &payload); jsonErr != nil {
			t.Fatalf("stderr is not one JSON document: %v\n%s", jsonErr, out)
		}
		if !strings.Contains(out, `"failed":[]`) {
			t.Errorf("failed must be present and empty: %s", out)
		}
		if len(payload.Failed) != 0 || len(payload.CommitNotRecorded) != 1 || payload.CommitNotRecorded[0].ID != "bd-2" {
			t.Errorf("payload = %+v, want bd-2 only under commit_not_recorded", payload)
		}
	})
}

package main

// orphans_unmerged.go: bd orphans --unmerged, the closed-but-not-landed report.
// See landing.go for what is recorded and how a commit is checked.

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/ui"
)

// runOrphansUnmerged lists the closed issues with a commit link whose commit is
// not reachable from the main branch of its repo.
func runOrphansUnmerged(ctx context.Context, labels, labelsAny []string, mergedInto string) error {
	var (
		issues []*types.Issue
		err    error
	)
	if usesProxiedServer() {
		issues, err = closedCommitIssuesProxied(ctx, labels, labelsAny)
	} else {
		issues, err = closedCommitIssues(ctx, labels, labelsAny)
	}
	if err != nil {
		return HandleErrorRespectJSON("unable to list closed issues: %v", err)
	}
	found, unknown := findUnmergedIssues(ctx, issues, newLandingChecker(trackerProjectDir(), mergedInto))
	return reportUnmerged(found, unknown)
}

// findUnmergedIssues checks every commit link of every issue. An issue is
// reported when any of its commits is not on main; only those commits are listed.
// A commit that cannot be checked is returned apart and never reported.
func findUnmergedIssues(ctx context.Context, issues []*types.Issue, checker *landingChecker) ([]unmergedIssueOutput, []landingCommit) {
	found := []unmergedIssueOutput{}
	var unknown []landingCommit
	for _, issue := range issues {
		if issue == nil || issue.Status != types.StatusClosed {
			continue
		}
		var off []landingCommit
		for _, l := range linksOfKind(metadataMap(issue.Metadata), linkKindCommit) {
			if !commitSHARe.MatchString(l.URL) {
				continue
			}
			c := checker.check(ctx, l)
			switch c.State {
			case landingNotOnMain:
				off = append(off, c)
			case landingUnknown:
				unknown = append(unknown, c)
			}
		}
		if len(off) == 0 {
			continue
		}
		found = append(found, unmergedIssueOutput{
			IssueID:  issue.ID,
			Title:    issue.Title,
			Status:   string(issue.Status),
			ClosedAt: issue.ClosedAt,
			Commits:  off,
		})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].IssueID < found[j].IssueID })
	return found, unknown
}

func reportUnmerged(found []unmergedIssueOutput, unknown []landingCommit) error {
	// The count of what could not be checked ends the report, on stderr.
	defer func() {
		if summary := notCheckedSummary(unknown); summary != "" {
			fmt.Fprintln(os.Stderr, summary)
		}
	}()
	if jsonOutput {
		return outputJSON(found)
	}
	if len(found) == 0 {
		fmt.Printf("%s No closed issues with commits off main\n", ui.RenderPass("✓"))
		return nil
	}
	for _, f := range found {
		descs := make([]string, 0, len(f.Commits))
		for _, c := range f.Commits {
			descs = append(descs, describeCommitLink(typedLink{URL: c.SHA, Branch: c.Branch, Repo: c.Repo})+" not on main")
		}
		fmt.Printf("%s: %s  %s\n", ui.RenderID(f.IssueID), f.Title, strings.Join(descs, ", "))
	}
	return nil
}

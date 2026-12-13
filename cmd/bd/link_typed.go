package main

// link_typed.go: typed links on an issue (mocks, artifacts, captures, builds,
// commits, docs), stored as metadata link.<kind> arrays (see agent_surface.go).
//
//	bd link add  <id> --kind mock --url <u> [--note "..."]
//	bd link add  <id> --file <path> [--note "..."] [--force]   (capture; see link_capture.go)
//	bd link list <id> [--kind mock]
//	bd link rm   <id> --url <u> [--kind mock]
//
// The plain `bd link <id1> <id2>` dependency shorthand is unchanged: cobra
// picks a subcommand only when the first argument names one.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/beads"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/ui"
	"github.com/steveyegge/beads/issueops"
)

var linkAddCmd = &cobra.Command{
	Use:   "add <id> (--url <url> | --file <path>) [--kind <kind>] [--note <text>]",
	Short: "Attach a typed link (mock, artifact, capture, build, commit, doc) to an issue",
	Long: `Attach a typed link to an issue.

Links are stored in the issue's metadata as link.<kind> arrays. Allowed kinds
come from config link.kinds (default: mock, artifact, capture, build, commit,
doc). Adding a URL that is already linked under the same kind updates its note.

When the issue waits on this kind (bd update --wait-on <kind>), the same write
ends the wait. When the user sent the issue back for exactly this kind (bd
approval --revise --wait-on <kind>) and it is still waiting, the same write
also puts it back to pending approval in the user's queue, so link the artifact
last.

A commit link can also carry the branch and the git repo the commit lives in.
bd close --commit records them (and bd orphans --unmerged reads them); adding
the same commit again here keeps them.

--file stores a capture: it copies the file into captures/<id>/ under the
tracker's beads directory (the main checkout's, also when run from a linked git
worktree) and links it under kind capture, in one call. Running it again with
the same file only updates the note; a different file with the same name is
refused unless --force replaces it. The link url is relative to the directory
bv serves captures from, never an absolute path.

Examples:
  bd link add bd-123 --kind mock --url https://example.com/mock.png --note "v2, dark theme"
  bd link add bd-123 --kind commit --url abc1234
  bd link add bd-123 --file shot.png --note "A) dark theme"
  bd list --has-link mock`,
	Args:          cobra.ExactArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		CheckReadonly("link add")
		kind, _ := cmd.Flags().GetString("kind")
		url, _ := cmd.Flags().GetString("url")
		file, _ := cmd.Flags().GetString("file")
		force, _ := cmd.Flags().GetBool("force")
		note, _ := cmd.Flags().GetString("note")
		kind, url, file = strings.TrimSpace(kind), strings.TrimSpace(url), strings.TrimSpace(file)
		if file != "" {
			if url != "" {
				return HandleErrorRespectJSON("use --url or --file, not both")
			}
			if kind == "" {
				kind = captureLinkKind
			} else if kind != captureLinkKind {
				return HandleErrorRespectJSON("--file stores captures only (--kind %s)", captureLinkKind)
			}
		} else if force {
			return HandleErrorRespectJSON("--force applies to --file only")
		}
		if err := validateLinkKind(kind); err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		var stored *capturedFile
		if file != "" {
			src, err := filepath.Abs(file)
			if err != nil {
				return HandleErrorRespectJSON("--file %s: %v", file, err)
			}
			// Resolve the canonical id first, so a partial id never names the directory.
			id, err := resolveLabelTarget(rootCtx, args[0])
			if err != nil {
				return HandleErrorRespectJSON("%v", err)
			}
			cf, err := storeCapture(beads.FindBeadsDir(), id, src, force)
			if err != nil {
				return HandleErrorRespectJSON("%v", err)
			}
			args = []string{id}
			url, stored = cf.URL, &cf
		}
		if url == "" {
			return HandleErrorRespectJSON("--url is required")
		}
		err := runLinkEdit(rootCtx, args[0], kind, func(links []typedLink) ([]typedLink, typedLink, string) {
			entry := typedLink{URL: url, Note: strings.TrimSpace(note), At: time.Now().UTC().Format(time.RFC3339), By: currentActor()}
			return upsertLink(links, entry, !cmd.Flags().Changed("note"))
		}, stored)
		if err != nil && stored != nil && stored.created {
			// The link was not written: do not leave a capture nothing points at.
			_ = os.Remove(stored.Path)
		}
		return err
	},
}

// captureLinkKind is the link kind --file stores under.
const captureLinkKind = "capture"

var linkRmCmd = &cobra.Command{
	Use:           "rm <id> --url <url> [--kind <kind>]",
	Aliases:       []string{"remove"},
	Short:         "Remove a typed link from an issue",
	Args:          cobra.ExactArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		CheckReadonly("link rm")
		kind, _ := cmd.Flags().GetString("kind")
		url, _ := cmd.Flags().GetString("url")
		kind, url = strings.TrimSpace(kind), strings.TrimSpace(url)
		if url == "" {
			return HandleErrorRespectJSON("--url is required")
		}
		if kind != "" && !agentNameRe.MatchString(kind) {
			return HandleErrorRespectJSON("invalid --kind %q: must match %s", kind, agentNameRe.String())
		}
		return runLinkRemove(rootCtx, args[0], kind, url)
	},
}

var linkListCmd = &cobra.Command{
	Use:           "list <id> [--kind <kind>]",
	Short:         "List an issue's typed links",
	Args:          cobra.ExactArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		kind, _ := cmd.Flags().GetString("kind")
		ctx := rootCtx
		id, err := resolveLabelTarget(ctx, args[0])
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		rd, err := openIssueReader()
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		details, err := rd.Get(ctx, issueops.GetRequest{ID: id, BriefDeps: true})
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		links := make([]typedLink, 0)
		for _, l := range issueLinks(details.Metadata) {
			if kind == "" || l.Kind == kind {
				links = append(links, l)
			}
		}
		if jsonOutput {
			return outputJSON(links)
		}
		if len(links) == 0 {
			fmt.Printf("No links on %s\n", id)
			return nil
		}
		for _, l := range links {
			printTypedLink(l)
		}
		return nil
	},
}

// upsertLink adds entry to links, or replaces the link with the same url. A
// replaced link keeps its note when keepNote is set, and its branch and repo
// (the commit facts bd close --commit records) when entry leaves them empty, so
// re-adding the same commit never wipes them. It returns the new list, the stored
// entry and "added" or "updated". bd link add and bd close --commit share it.
func upsertLink(links []typedLink, entry typedLink, keepNote bool) ([]typedLink, typedLink, string) {
	for i, l := range links {
		if l.URL != entry.URL {
			continue
		}
		if keepNote {
			entry.Note = l.Note
		}
		if entry.Branch == "" {
			entry.Branch = l.Branch
		}
		if entry.Repo == "" {
			entry.Repo = l.Repo
		}
		links[i] = entry
		return links, entry, "updated"
	}
	return append(links, entry), entry, "added"
}

func printTypedLink(l typedLink) {
	url := l.URL
	if l.Kind == linkKindCommit && commitSHARe.MatchString(l.URL) {
		url = describeCommitLink(l)
	}
	if l.Note != "" {
		fmt.Printf("%s %s — %s\n", l.Kind, url, l.Note)
	} else {
		fmt.Printf("%s %s\n", l.Kind, url)
	}
}

// writeLinkKinds replaces the named link.<kind> arrays in one metadata patch,
// dropping a key whose array is empty. The patch is applied against the row
// re-read inside the write transaction, so it can only race another edit of
// the same link.<kind> key.
//
// extra carries further edits for the same patch: its metadata Set and Unset
// and its label edits are merged in (bd link add uses it to clear a wait the
// new link satisfies and, for a bead the user sent back to wait on that link, to
// put it back to pending approval).
func writeLinkKinds(ctx context.Context, id string, byKind map[string][]typedLink, extra issueops.IssuePatch) error {
	lifecycle, err := openIssueLifecycle()
	if err != nil {
		return err
	}
	ctx, err = issueOpsContext(ctx)
	if err != nil {
		return err
	}
	patch := issueops.IssuePatch{}
	patch.Metadata.Set = map[string]json.RawMessage{}
	for kind, links := range byKind {
		key := metaLinkPrefix + kind
		if len(links) == 0 {
			patch.Metadata.Unset = append(patch.Metadata.Unset, key)
			continue
		}
		raw, err := json.Marshal(links)
		if err != nil {
			return err
		}
		patch.Metadata.Set[key] = raw
	}
	for k, v := range extra.Metadata.Set {
		patch.Metadata.Set[k] = v
	}
	patch.Metadata.Unset = append(patch.Metadata.Unset, extra.Metadata.Unset...)
	patch.Labels.Add = append(patch.Labels.Add, extra.Labels.Add...)
	patch.Labels.Remove = append(patch.Labels.Remove, extra.Labels.Remove...)
	if len(patch.Metadata.Set) == 0 {
		patch.Metadata.Set = nil
	}
	if _, err := lifecycle.Update(ctx, issueops.UpdateRequest{Actor: currentActor(), IssueID: id, Patch: patch}); err != nil {
		return err
	}
	commandDidWrite.Store(true)
	return nil
}

func readIssueMetadataForLinks(ctx context.Context, rawID string) (string, map[string]json.RawMessage, types.Status, error) {
	id, err := resolveLabelTarget(ctx, rawID)
	if err != nil {
		return "", nil, "", err
	}
	rd, err := openIssueReader()
	if err != nil {
		return "", nil, "", err
	}
	details, err := rd.Get(ctx, issueops.GetRequest{ID: id, BriefDeps: true})
	if err != nil {
		return "", nil, "", err
	}
	return id, metadataMap(details.Metadata), details.Status, nil
}

// linkExtraPatch builds what a link of this kind adds to the write that stores
// it. A bead waiting on the kind has the wait ended. When the user sent the bead
// back asking for exactly that artifact (approval=changes_requested, and
// approval_wait names the kind, and the wait is still the one the revise
// recorded), the same patch also puts it back to pending approval, as bd
// approval --request would, and says so through back. A closed bead is left
// where it is.
func linkExtraPatch(meta map[string]json.RawMessage, status types.Status, kind string, now time.Time) (patch issueops.IssuePatch, waitEnded, back bool) {
	if waitKind, _, _, _ := waitFromMap(meta); waitKind != kind {
		return patch, false, false
	}
	patch.Metadata.Unset = append(patch.Metadata.Unset, waitMetadataKeys...)
	if status != types.StatusClosed && metaApprovalIs(meta, approvalChangesRequested) && approvalWaitKind(meta) == kind {
		pending := approvalPatch(approvalPending, "", now)
		patch.Metadata.Set = pending.Metadata.Set
		patch.Metadata.Unset = append(patch.Metadata.Unset, pending.Metadata.Unset...)
		patch.Metadata.Unset = append(patch.Metadata.Unset, metaApprovalWait)
		patch.Labels = pending.Labels
		back = true
	}
	return patch, true, back
}

// metaApprovalIs reports whether decoded metadata carries this approval state.
func metaApprovalIs(meta map[string]json.RawMessage, state string) bool {
	v, ok := meta[metaApproval]
	return ok && metadataString(v) == state
}

// runLinkEdit applies one edit to the issue's link.<kind> array. stored is the
// capture file `bd link add --file` just stored (nil for --url): it adds a
// "file" object to the JSON output and a line to the text output.
func runLinkEdit(ctx context.Context, rawID, kind string, edit func([]typedLink) ([]typedLink, typedLink, string), stored *capturedFile) error {
	id, meta, beadStatus, err := readIssueMetadataForLinks(ctx, rawID)
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	links, entry, status := edit(linksOfKind(meta, kind))
	// A link of the kind the bead waits on ends the wait, in the same write; for a
	// bead the user sent back waiting on exactly that kind, it is also the
	// hand-back to the user's approval queue.
	extra, waitEnded, back := linkExtraPatch(meta, beadStatus, kind, time.Now())
	if err := writeLinkKinds(ctx, id, map[string][]typedLink{kind: links}, extra); err != nil {
		return HandleErrorRespectJSON("link add: %s: %v", id, err)
	}
	SetLastTouchedID(id)
	last := entry
	last.Kind = kind
	if jsonOutput {
		out := map[string]interface{}{"status": status, "issue_id": id, "link": last}
		if waitEnded {
			out["wait_cleared"] = true
		}
		if back {
			out["approval"] = approvalPending
		}
		if stored != nil {
			out["file"] = stored
		}
		return outputJSON(out)
	}
	fmt.Printf("%s Link %s on %s: ", ui.RenderPass("✓"), status, id)
	printTypedLink(last)
	if stored != nil {
		if stored.Copied {
			fmt.Printf("  stored %s\n", stored.Path)
		} else {
			fmt.Printf("  already stored %s\n", stored.Path)
		}
	}
	if waitEnded {
		fmt.Printf("no longer waiting on %s\n", kind)
	}
	if back {
		fmt.Printf("%s is back in the user's approval queue\n", id)
	}
	return nil
}

func runLinkRemove(ctx context.Context, rawID, kind, url string) error {
	id, meta, _, err := readIssueMetadataForLinks(ctx, rawID)
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	changed := map[string][]typedLink{}
	removed := make([]typedLink, 0)
	for key := range meta {
		k, ok := strings.CutPrefix(key, metaLinkPrefix)
		if !ok || (kind != "" && k != kind) {
			continue
		}
		links := linksOfKind(meta, k)
		kept := links[:0:0]
		for _, l := range links {
			if l.URL == url {
				l.Kind = k
				removed = append(removed, l)
				continue
			}
			kept = append(kept, l)
		}
		if len(kept) != len(links) {
			changed[k] = kept
		}
	}
	if len(removed) == 0 {
		return HandleErrorRespectJSON("no link with url %q on %s", url, id)
	}
	if err := writeLinkKinds(ctx, id, changed, issueops.IssuePatch{}); err != nil {
		return HandleErrorRespectJSON("link rm: %s: %v", id, err)
	}
	SetLastTouchedID(id)
	if jsonOutput {
		return outputJSON(map[string]interface{}{"status": "removed", "issue_id": id, "removed": removed})
	}
	for _, l := range removed {
		fmt.Printf("%s Link removed from %s: ", ui.RenderPass("✓"), id)
		printTypedLink(l)
	}
	return nil
}

func init() {
	linkAddCmd.Flags().String("kind", "", "Link kind (config link.kinds; default mock, artifact, capture, build, commit, doc)")
	linkAddCmd.Flags().String("url", "", "Link target (URL, path, or commit hash)")
	linkAddCmd.Flags().String("file", "", "Store this file as a capture in the tracker's captures/<id>/ and link it (implies --kind capture)")
	linkAddCmd.Flags().Bool("force", false, "With --file: replace a different file of the same name in captures/<id>/")
	linkAddCmd.Flags().String("note", "", "Short note shown with the link")
	linkRmCmd.Flags().String("kind", "", "Only remove the link under this kind")
	linkRmCmd.Flags().String("url", "", "URL of the link to remove")
	linkListCmd.Flags().String("kind", "", "Only list links of this kind")
	for _, c := range []*cobra.Command{linkAddCmd, linkRmCmd, linkListCmd} {
		c.ValidArgsFunction = issueIDCompletion
		linkCmd.AddCommand(c)
	}
}

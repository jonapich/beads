package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/steveyegge/beads/internal/storage"
	storageissueops "github.com/steveyegge/beads/internal/storage/issueops"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/ui"
	"github.com/steveyegge/beads/issueops"
)

// A bundle is a set of beads worked as one unit. It is a convention on issue
// metadata, not a schema field and not a command: every member carries
// bundle=<primary id> (the primary included), set with the ordinary
//
//	bd update a b c --set-metadata bundle=a
//
// The primary is the key's value. Chains are not followed, the key outlives
// close as history, and --unset-metadata bundle takes one bead out. bd only
// READS it, in bd show's text view: the siblings, their stages and where the
// shared hand-offs are. show --json already carries metadata.bundle, and
// bd list --metadata-field bundle=<primary> --all --json lists the members.
//
// Naming: contextBundle (show_agent.go) is the agent context pack, an
// unrelated thing, so the types here are bundleView and never *Bundle alone.
const bundleMetadataKey = "bundle"

// bundlePageSize is how many members one List call fetches.
const bundlePageSize = 100

// bundleView is the bundle an issue belongs to (metadata bundle=<primary id>).
type bundleView struct {
	Primary string
	// PrimaryMissing is true when Primary names no issue in this tracker.
	PrimaryMissing bool
	// Members are the issues present in the tracker: the primary first (when it
	// exists, whether or not it carries the key), then the rest by id. Closed
	// members are included.
	Members []*types.Issue
}

// size is the number of rows the block shows, a missing primary included.
func (b *bundleView) size() int {
	if b == nil {
		return 0
	}
	n := len(b.Members)
	if b.PrimaryMissing {
		n++
	}
	return n
}

// bundleKeyOf returns the trimmed string value of metadata "bundle"; "" when it
// is absent, not a string, blank, or not id-shaped.
func bundleKeyOf(issue *types.Issue) string {
	if issue == nil {
		return ""
	}
	raw, ok := metadataMap(issue.Metadata)[bundleMetadataKey]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	s = strings.TrimSpace(s)
	if !storageissueops.LooksLikeIssueID(s) {
		return ""
	}
	return s
}

// readBundle lists the issues sharing issue's bundle key. It returns nil when
// the issue has no key, or when the bundle is just this issue.
func readBundle(ctx context.Context, rd issueops.Reader, issue *types.Issue) (*bundleView, error) {
	key := bundleKeyOf(issue)
	if key == "" {
		return nil, nil
	}

	var members []*types.Issue
	offset := 0
	for {
		limit := bundlePageSize
		page, err := rd.List(ctx, issueops.ListRequest{
			MetadataFields: map[string]string{bundleMetadataKey: key},
			AllFlag:        true,
			SkipLabels:     true,
			SkipCounts:     true,
			Brief:          true,
			Limit:          &limit,
			Offset:         offset,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			if item != nil && item.Issue != nil {
				members = append(members, item.Issue)
			}
		}
		if !page.HasMore || len(page.Items) == 0 {
			break
		}
		offset += len(page.Items)
	}

	view := &bundleView{Primary: key}
	var primary *types.Issue
	rest := make([]*types.Issue, 0, len(members))
	for _, m := range members {
		if m.ID == key {
			primary = m
			continue
		}
		rest = append(rest, m)
	}
	if primary == nil {
		// The primary need not carry the key itself; fetch it by id.
		details, err := rd.Get(ctx, issueops.GetRequest{ID: key, BriefDeps: true})
		switch {
		case err == nil && details != nil:
			p := details.Issue
			primary = &p
		case err == nil || errors.Is(err, storage.ErrNotFound):
			view.PrimaryMissing = true
		default:
			return nil, err
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].ID < rest[j].ID })
	if primary != nil {
		view.Members = append(view.Members, primary)
	}
	view.Members = append(view.Members, rest...)

	// A bundle of one (just this issue, naming itself) renders nothing.
	if view.size() < 2 {
		return nil, nil
	}
	return view, nil
}

// formatBundleBlock renders the BUNDLE block for selfID; "" when b is nil.
//
//	BUNDLE  primary pong-a · 3 beads
//	  ◆ ◐ pong-a: <title> P2 · code
//	  · ○ pong-b: <title> P2
//	  Shared hand-offs are on the primary: bd comments pong-a
//
// The primary is marked ◆ and the others ·. The stage is the member's own
// metadata stage, muted, and left out when absent. The last line appears only
// when selfID is not the primary.
func formatBundleBlock(b *bundleView, selfID string) string {
	if b == nil {
		return ""
	}
	n := b.size()
	noun := "beads"
	if n == 1 {
		noun = "bead"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n%s  primary %s %s\n", ui.RenderBold("BUNDLE"), b.Primary,
		ui.RenderMuted(fmt.Sprintf("· %d %s", n, noun)))
	if b.PrimaryMissing {
		fmt.Fprintf(&sb, "  ◆ %s\n", ui.RenderMuted(b.Primary+" (not in this tracker)"))
	}
	for _, m := range b.Members {
		mark := "·"
		if m.ID == b.Primary {
			mark = "◆"
		}
		row := formatSimpleDependencyLine(mark, m)
		if stage, _ := issueStage(m.Metadata); stage != "" {
			row += " " + ui.RenderMuted("· "+stage)
		}
		sb.WriteString(row + "\n")
	}
	if selfID != b.Primary {
		fmt.Fprintf(&sb, "  %s\n", ui.RenderMuted("Shared hand-offs are on the primary: bd comments "+b.Primary))
	}
	return sb.String()
}

// bundleBlockFor is what bd show prints for issue: the BUNDLE block, or "" for
// a bead without a bundle, a wisp, or when anything fails (best effort, like the
// other optional sections). open is called only when the issue carries the key,
// so an unbundled bead costs nothing.
func bundleBlockFor(ctx context.Context, issue *types.Issue, open func() (issueops.Reader, error)) string {
	if issue == nil || issue.Ephemeral || bundleKeyOf(issue) == "" {
		return ""
	}
	rd, err := open()
	if err != nil || rd == nil {
		return ""
	}
	b, err := readBundle(ctx, rd, issue)
	if err != nil {
		return ""
	}
	return formatBundleBlock(b, issue.ID)
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

func TestRenderSignoffSummary(t *testing.T) {
	body := `{"where_to_see":"main menu","what_changed":"added stun","calls_made":["stun uses stagger maths"],"removed_or_renamed":[],"extra":"x"}`
	want := strings.Join([]string{
		"Calls made on your behalf:",
		"  - stun uses stagger maths",
		"What changed: added stun",
		"Removed or renamed: (none)",
		"Where to see it: main menu",
		"extra: x",
	}, "\n")
	if got := renderSignoffSummary(body); got != want {
		t.Errorf("renderSignoffSummary =\n%s\nwant\n%s", got, want)
	}
	if got := renderSignoffSummary("plain words\n"); got != "plain words" {
		t.Errorf("plain body = %q", got)
	}
}

func TestSignoffPatch(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := signoffPatch(signoffPending, "", "", "", now)
	if string(p.Metadata.Set[metaSignoff]) != `"pending"` || string(p.Metadata.Set[metaSignoffAt]) != `"2026-01-02T03:04:05Z"` {
		t.Errorf("pending set = %v", p.Metadata.Set)
	}
	if len(p.Labels.Add) != 1 || p.Labels.Add[0] != labelNeedsSignoff || len(p.Labels.Remove) != 0 {
		t.Errorf("pending labels = %+v", p.Labels)
	}
	if strings.Join(p.Metadata.Unset, ",") != metaSignoffNote+","+metaSignoffFollowup+","+metaSignoffResolvedBy {
		t.Errorf("pending unset = %v", p.Metadata.Unset)
	}
	p = signoffPatch(signoffDisputed, "wrong", "bd-9", "", now)
	if string(p.Metadata.Set[metaSignoffNote]) != `"wrong"` || string(p.Metadata.Set[metaSignoffFollowup]) != `"bd-9"` {
		t.Errorf("disputed set = %v", p.Metadata.Set)
	}
	if len(p.Labels.Remove) != 1 || p.Labels.Remove[0] != labelNeedsSignoff {
		t.Errorf("disputed labels = %+v", p.Labels)
	}
}

func TestSignoffPatchHandedOff(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := signoffPatch(signoffHandedOff, "wrong", "bd-9", "bd-9", now)
	if string(p.Metadata.Set[metaSignoff]) != `"handed_off"` ||
		string(p.Metadata.Set[metaSignoffNote]) != `"wrong"` ||
		string(p.Metadata.Set[metaSignoffFollowup]) != `"bd-9"` ||
		string(p.Metadata.Set[metaSignoffResolvedBy]) != `"bd-9"` {
		t.Errorf("handed_off set = %v", p.Metadata.Set)
	}
	if len(p.Metadata.Unset) != 0 {
		t.Errorf("handed_off unset = %v, want none (note and follow-up are kept)", p.Metadata.Unset)
	}
	if len(p.Labels.Add) != 0 || len(p.Labels.Remove) != 1 || p.Labels.Remove[0] != labelNeedsSignoff {
		t.Errorf("handed_off labels = %+v", p.Labels)
	}
	// Approving unsets the pointer.
	p = signoffPatch(signoffApproved, "", "", "", now)
	if _, set := p.Metadata.Set[metaSignoffResolvedBy]; set || !strings.Contains(strings.Join(p.Metadata.Unset, ","), metaSignoffResolvedBy) {
		t.Errorf("approve should unset %s: set=%v unset=%v", metaSignoffResolvedBy, p.Metadata.Set, p.Metadata.Unset)
	}
}

func TestSignoffStatesIncludeHandedOff(t *testing.T) {
	if !containsString(signoffStates, signoffHandedOff) {
		t.Errorf("signoffStates = %v lacks handed_off", signoffStates)
	}
}

func TestFormatSignoffBlockHandedOff(t *testing.T) {
	issue := &types.Issue{Status: types.StatusClosed, Metadata: json.RawMessage(`{"signoff":"handed_off","signoff_resolved_by":"bd-9"}`)}
	if block := formatSignoffBlock(issue, nil); !strings.Contains(block, "handed_off -> bd-9") {
		t.Errorf("formatSignoffBlock = %q", block)
	}
}

func TestFormatSignoffBlockAndLatestSummary(t *testing.T) {
	issue := &types.Issue{Status: types.StatusClosed, Metadata: json.RawMessage(`{"signoff":"pending"}`)}
	comments := []*types.Comment{
		{Text: joinCommentKind("signoff", `{"what_changed":"old"}`)},
		{Text: "plain"},
		{Text: joinCommentKind("signoff", `{"what_changed":"new"}`)},
		{Text: joinCommentKind("handoff", `{"what_changed":"not me"}`)},
	}
	block := formatSignoffBlock(issue, comments)
	if !strings.Contains(block, "pending") || !strings.Contains(block, "What changed: new") || strings.Contains(block, "old") {
		t.Errorf("formatSignoffBlock = %q", block)
	}
	if got := formatSignoffBlock(&types.Issue{Status: types.StatusClosed}, []*types.Comment{{Text: "x"}}); got != "" {
		t.Errorf("no sign-off should render nothing, got %q", got)
	}
}

// parentReader serves issueops.Reader.Get from a map; any other method would
// panic on the nil embedded interface, which placeDispute must not call.
type parentReader struct {
	issueops.Reader
	byID map[string]*types.IssueDetails
}

func (r parentReader) Get(_ context.Context, req issueops.GetRequest) (*types.IssueDetails, error) {
	if d, ok := r.byID[req.ID]; ok {
		return d, nil
	}
	return nil, fmt.Errorf("issue %s not found", req.ID)
}

func detailFor(id string, status types.Status, parent string, labels ...string) *types.IssueDetails {
	d := types.NewIssueDetails(types.Issue{ID: id, Status: status})
	d.Labels = labels
	if parent != "" {
		d.Parent = &parent
	}
	return d
}

func TestPlaceDisputeWalksToNearestNotClosedAncestor(t *testing.T) {
	ctx := context.Background()
	rd := parentReader{byID: map[string]*types.IssueDetails{
		"g":     detailFor("g", types.StatusOpen, "", "gui", "needs-decision", "needs-approval"),
		"g.1":   detailFor("g.1", types.StatusClosed, "g"),
		"g.1.1": detailFor("g.1.1", types.StatusClosed, "g.1"),
		"c":     detailFor("c", types.StatusClosed, ""),
		"c.1":   detailFor("c.1", types.StatusClosed, "c"),
	}}

	// Open direct parent: taken as is, with its labels filtered.
	rd.byID["g.2"] = detailFor("g.2", types.StatusClosed, "g")
	got, err := placeDispute(ctx, rd, rd.byID["g.2"])
	if err != nil || got.ParentID != "g" || len(got.Labels) != 1 || got.Labels[0] != "gui" {
		t.Errorf("open parent: %+v, %v", got, err)
	}
	// Closed parent and grandparent, open great-grandparent: skipped, not reopened.
	got, err = placeDispute(ctx, rd, rd.byID["g.1.1"])
	if err != nil || got.ParentID != "g" {
		t.Errorf("closed chain under an open epic: %+v, %v", got, err)
	}
	if rd.byID["g.1"].Status != types.StatusClosed {
		t.Error("placeDispute changed a closed ancestor")
	}
	// Every ancestor closed: no parent.
	got, err = placeDispute(ctx, rd, rd.byID["c.1"])
	if err != nil || got.ParentID != "" || got.Labels != nil {
		t.Errorf("all ancestors closed: %+v, %v", got, err)
	}
	// No parent at all.
	got, err = placeDispute(ctx, rd, detailFor("solo", types.StatusClosed, ""))
	if err != nil || got.ParentID != "" {
		t.Errorf("parentless: %+v, %v", got, err)
	}
	// An unreadable ancestor refuses the dispute.
	if _, err = placeDispute(ctx, rd, detailFor("x.1", types.StatusClosed, "x")); err == nil || !strings.Contains(err.Error(), "reading its parent x") {
		t.Errorf("missing parent: err = %v", err)
	}
	// A parent cycle stops at the hop guard instead of spinning.
	rd.byID["p"] = detailFor("p", types.StatusClosed, "q")
	rd.byID["q"] = detailFor("q", types.StatusClosed, "p")
	if _, err = placeDispute(ctx, rd, rd.byID["p"]); err == nil {
		t.Error("parent cycle: want an error")
	}
}

func TestPlaceDisputeRefusesWhenDependenciesUnread(t *testing.T) {
	two := int64(2)
	d := detailFor("a", types.StatusClosed, "")
	d.DependencyCount = &two // counted two edges, listed none
	if _, err := placeDispute(context.Background(), parentReader{}, d); err == nil {
		t.Error("an unread edge list read as no parent, want a refusal")
	}
	d.UnresolvableDependencies = &two // all of them cross-repo: nothing was lost
	if got, err := placeDispute(context.Background(), parentReader{}, d); err != nil || got.ParentID != "" {
		t.Errorf("only cross-repo edges: %+v, %v", got, err)
	}
}

func TestDisputeInheritedLabels(t *testing.T) {
	got := disputeInheritedLabels([]string{"gui", "needs-decision", "needs-spec", "needs-design", "needs-playtest", "needs-approval", "bv"})
	if strings.Join(got, ",") != "gui,bv" {
		t.Errorf("labels = %v, want gui and bv", got)
	}
}

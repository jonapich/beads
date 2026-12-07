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

// gateReader serves issueops.Reader.List from a map of parent id to its closed
// children; err makes every List fail.
type gateReader struct {
	issueops.Reader
	children map[string][]*types.Issue
	err      error
}

func (r gateReader) List(_ context.Context, req issueops.ListRequest) (issueops.IssuePage, error) {
	if r.err != nil {
		return issueops.IssuePage{}, r.err
	}
	page := issueops.IssuePage{Items: []*types.IssueWithCounts{}}
	for _, c := range r.children[req.ParentID] {
		page.Items = append(page.Items, &types.IssueWithCounts{Issue: c})
	}
	return page, nil
}

func closedWithSignoff(id, state string) *types.Issue {
	return &types.Issue{ID: id, Status: types.StatusClosed, Metadata: json.RawMessage(`{"signoff":"` + state + `"}`)}
}

func TestSignoffUnsettled(t *testing.T) {
	for state, want := range map[string]bool{
		signoffPending:   true,
		signoffDisputed:  true,
		signoffApproved:  false,
		signoffHandedOff: false,
		signoffWaived:    false,
		"":               false,
	} {
		if got := signoffUnsettled(state); got != want {
			t.Errorf("signoffUnsettled(%q) = %v, want %v", state, got, want)
		}
	}
}

func TestSignoffHeldChildren(t *testing.T) {
	ctx := context.Background()
	rd := gateReader{children: map[string][]*types.Issue{
		"e": {
			closedWithSignoff("e.3", signoffDisputed),
			closedWithSignoff("e.1", signoffPending),
			closedWithSignoff("e.2", signoffApproved),
			closedWithSignoff("e.4", signoffHandedOff),
			closedWithSignoff("e.5", signoffWaived),
			{ID: "e.6", Status: types.StatusClosed},
		},
	}}
	got, err := signoffHeldChildren(ctx, rd, "e", nil)
	want := []signoffHeldChild{{"e.1", signoffPending}, {"e.3", signoffDisputed}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("held = %v, %v; want %v", got, err, want)
	}

	// Children this command will leave pending hold too, once, and a planned
	// child that is already listed is not doubled.
	got, err = signoffHeldChildren(ctx, rd, "e", []string{"e.9", "e.1"})
	want = []signoffHeldChild{{"e.1", signoffPending}, {"e.3", signoffDisputed}, {"e.9", signoffPending}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("held with planned = %v, %v; want %v", got, err, want)
	}

	// No children, or only settled ones: nothing holds.
	if got, err := signoffHeldChildren(ctx, rd, "none", nil); err != nil || len(got) != 0 {
		t.Errorf("childless parent held %v, %v", got, err)
	}

	// A failed read is an error, never an empty answer.
	if _, err := signoffHeldChildren(ctx, gateReader{err: fmt.Errorf("boom")}, "e", nil); err == nil {
		t.Error("a failed children read passed as no holds")
	}
}

func TestSignoffHoldRefusal(t *testing.T) {
	got := signoffHoldRefusal([]signoffHold{
		{ParentID: "e", Children: []signoffHeldChild{{"e.1", signoffPending}, {"e.2", signoffDisputed}}},
		{ParentID: "f", Children: []signoffHeldChild{{"f.1", "pending"}, {"f.2", "pending"}, {"f.3", "pending"}, {"f.4", "pending"}, {"f.5", "pending"}, {"f.6", "pending"}, {"f.7", "pending"}}},
	})
	lines := strings.Split(got, "\n")
	if len(lines) != 2 {
		t.Fatalf("want one line per held target, got:\n%s", got)
	}
	for _, want := range []string{
		"cannot close e: 2 child issue(s) await the user's sign-off (e.1 pending, e.2 disputed)",
		"'bd signoff <id> --approve' or '--dispute'",
		"use --force to override",
	} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("first line lacks %q:\n%s", want, lines[0])
		}
	}
	if !strings.Contains(lines[1], "7 child issue(s)") || !strings.Contains(lines[1], "f.5 pending, and 2 more)") || strings.Contains(lines[1], "f.6") {
		t.Errorf("second line should name five children then 'and 2 more':\n%s", lines[1])
	}
}

func TestFilterSignoffHeldEpics(t *testing.T) {
	rd := gateReader{children: map[string][]*types.Issue{
		"held":    {closedWithSignoff("held.1", signoffPending)},
		"settled": {closedWithSignoff("settled.1", signoffApproved)},
	}}
	epic := func(id string) *types.EpicStatus { return &types.EpicStatus{Epic: &types.Issue{ID: id}} }
	kept, held := filterSignoffHeldEpics(context.Background(), rd, []*types.EpicStatus{epic("held"), epic("settled"), epic("bare")})
	if len(kept) != 2 || kept[0].Epic.ID != "settled" || kept[1].Epic.ID != "bare" {
		t.Errorf("kept = %v", kept)
	}
	if len(held) != 1 || held[0].ParentID != "held" || len(held[0].Children) != 1 {
		t.Errorf("held = %+v", held)
	}
	// An unreadable epic is dropped, not closed.
	if kept, _ := filterSignoffHeldEpics(context.Background(), gateReader{err: fmt.Errorf("boom")}, []*types.EpicStatus{epic("x")}); len(kept) != 0 {
		t.Errorf("an epic whose children could not be read stayed eligible: %v", kept)
	}
}

func TestDecideSignoffGate(t *testing.T) {
	holds := []signoffHold{{ParentID: "e", Children: []signoffHeldChild{{"e.1", signoffPending}}}}
	readErr := fmt.Errorf("cannot close e: could not check the sign-off of its children: boom")
	for _, tc := range []struct {
		name       string
		holds      []signoffHold
		err        error
		force      bool
		wantRefuse []string // substrings of the refusal; nil means no refusal
		wantWarn   string   // substring of the warning; "" means none
	}{
		{name: "nothing held", wantRefuse: nil},
		{name: "nothing held, forced", force: true},
		{name: "holds refuse", holds: holds, wantRefuse: []string{"cannot close e", "e.1 pending", "--force"}},
		{name: "holds with force go ahead (warned after the close)", holds: holds, force: true},
		{name: "read error refuses with the hint", err: readErr, wantRefuse: []string{"boom", "(use --force to override)"}},
		{name: "read error with force warns and goes ahead", err: readErr, force: true, wantWarn: "closing anyway"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			warn, refuse := decideSignoffGate(tc.holds, tc.err, tc.force)
			if tc.wantRefuse == nil && refuse != nil {
				t.Fatalf("refused: %v", refuse)
			}
			if tc.wantRefuse != nil {
				if refuse == nil {
					t.Fatalf("not refused, want %v", tc.wantRefuse)
				}
				for _, w := range tc.wantRefuse {
					if !strings.Contains(refuse.Error(), w) {
						t.Errorf("refusal lacks %q: %v", w, refuse)
					}
				}
			}
			if (tc.wantWarn == "") != (warn == "") || !strings.Contains(warn, tc.wantWarn) {
				t.Errorf("warning = %q, want it to contain %q", warn, tc.wantWarn)
			}
			if tc.err != nil && tc.force && strings.Contains(warn, "use --force") {
				t.Errorf("a forced close should not be told to use --force: %q", warn)
			}
		})
	}
}

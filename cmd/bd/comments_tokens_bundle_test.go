package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/steveyegge/beads/internal/storage"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

// tokensBundleFake serves issues with metadata, comments and parent links: List
// answers the bundle's metadata filter and the one-level ParentID walk, Get
// answers by id.
type tokensBundleFake struct {
	issueops.Reader
	issues   map[string]*types.Issue
	children map[string][]string
	comments map[string][]*types.Comment
	gets     []string
}

func newTokensBundleFake() *tokensBundleFake {
	return &tokensBundleFake{
		issues:   map[string]*types.Issue{},
		children: map[string][]string{},
		comments: map[string][]*types.Comment{},
	}
}

// add registers an issue; meta is its raw metadata JSON ("" for none).
func (f *tokensBundleFake) add(id, meta string) {
	is := &types.Issue{ID: id, Title: "title " + id, Status: types.StatusOpen, Priority: 2, IssueType: types.TypeTask}
	if meta != "" {
		is.Metadata = json.RawMessage(meta)
	}
	f.issues[id] = is
}

func (f *tokensBundleFake) addChild(parent, id string) {
	f.add(id, "")
	f.children[parent] = append(f.children[parent], id)
}

func (f *tokensBundleFake) record(id string, sec int, body string) {
	f.comments[id] = append(f.comments[id], tokensTypesComment(id, sec, body))
}

func (f *tokensBundleFake) List(_ context.Context, req issueops.ListRequest) (issueops.IssuePage, error) {
	var ids []string
	if v, ok := req.MetadataFields[bundleMetadataKey]; ok {
		for id, is := range f.issues {
			if bundleKeyOf(is) == v {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
	} else {
		ids = f.children[req.ParentID]
	}
	page := issueops.IssuePage{}
	for _, id := range ids {
		page.Items = append(page.Items, &types.IssueWithCounts{Issue: f.issues[id], CommentCount: len(f.comments[id])})
	}
	return page, nil
}

func (f *tokensBundleFake) Get(_ context.Context, req issueops.GetRequest) (*issueops.IssueDetails, error) {
	f.gets = append(f.gets, req.ID)
	is, ok := f.issues[req.ID]
	if !ok {
		return nil, fmt.Errorf("get %s: %w", req.ID, storage.ErrNotFound)
	}
	d := &issueops.IssueDetails{Issue: *is}
	if req.IncludeComments {
		d.Comments = f.comments[req.ID]
	}
	return d, nil
}

// bundleOfThree is bu-a (primary), bu-b and bu-c, with bu-b.1 under bu-b, and
// bu-d outside the bundle.
func bundleOfThree() *tokensBundleFake {
	f := newTokensBundleFake()
	for _, id := range []string{"bu-a", "bu-b", "bu-c"} {
		f.add(id, `{"bundle":"bu-a"}`)
	}
	f.addChild("bu-b", "bu-b.1")
	f.add("bu-d", "")
	return f
}

func TestCollectBundleTokensPoolsMembersAndDedupsAcrossThem(t *testing.T) {
	f := bundleOfThree()
	// ag1 posted on two members: the newest record (on bu-b) counts, once.
	f.record("bu-a", 1, tokenBody("coder", "ag1", 100, 1, 1))
	f.record("bu-b", 9, tokenBody("coder", "ag1", 300, 3, 3))
	f.record("bu-c", 2, tokenBody("advisor", "ag2", 50, 2, 2))
	f.record("bu-b.1", 3, tokenBody("coder", "ag3", 1000, 4, 4)) // a descendant of a member
	f.record("bu-d", 4, tokenBody("coder", "ag4", 7777, 1, 1))   // outside the bundle

	b, err := collectBundleTokens(context.Background(), f, "bu-c")
	if err != nil {
		t.Fatal(err)
	}
	if b == nil {
		t.Fatal("no bundle block from a non-primary member")
	}
	if b.Primary != "bu-a" || !reflect.DeepEqual(b.Members, []string{"bu-a", "bu-b", "bu-c"}) {
		t.Errorf("primary %q members %v", b.Primary, b.Members)
	}
	if b.Tokens != 300+50+1000 || b.Agents != 3 || b.UnknownAgents != 0 || b.ToolUses != 3+2+4 || b.Minutes != 9 {
		t.Errorf("totals = %+v", b.tokenRoleTotals)
	}
	if got := b.ByRole["coder"]; got.Tokens != 1300 || got.Agents != 2 {
		t.Errorf("coder = %+v", got)
	}
	if got := b.ByRole["advisor"]; got.Tokens != 50 || got.Agents != 1 {
		t.Errorf("advisor = %+v", got)
	}
}

func TestCollectBundleTokensIsTheSameFromEveryMember(t *testing.T) {
	f := bundleOfThree()
	f.record("bu-a", 1, tokenBody("coder", "ag1", 100, 1, 1))
	f.record("bu-c", 2, tokenBody("coder", "ag2", 40, 1, 1))
	var first *tokensBundle
	for _, id := range []string{"bu-a", "bu-b", "bu-c", "bu-b.1"} {
		b, err := collectBundleTokens(context.Background(), f, id)
		if id == "bu-b.1" {
			// Not a member: no key of its own, so nothing is added.
			if err != nil || b != nil {
				t.Errorf("%s: %+v, %v", id, b, err)
			}
			continue
		}
		if err != nil || b == nil {
			t.Fatalf("%s: %+v, %v", id, b, err)
		}
		if first == nil {
			first = b
		} else if !reflect.DeepEqual(first, b) {
			t.Errorf("%s: %+v differs from %+v", id, b, first)
		}
	}
	if first.Tokens != 140 {
		t.Errorf("tokens = %d, want 140", first.Tokens)
	}
}

func TestCollectBundleTokensTieGoesToTheLaterMemberInReadOrder(t *testing.T) {
	f := bundleOfThree()
	// The primary reads first, then bu-b, then bu-c: a same-second tie goes to bu-c.
	f.record("bu-a", 5, tokenBody("coder", "ag1", 100, 1, 1))
	f.record("bu-c", 5, tokenBody("coder", "ag1", 200, 1, 1))
	b, err := collectBundleTokens(context.Background(), f, "bu-a")
	if err != nil || b == nil {
		t.Fatalf("%+v, %v", b, err)
	}
	if b.Tokens != 200 || b.Agents != 1 {
		t.Errorf("totals = %+v, want the later member's record (200) once", b.tokenRoleTotals)
	}
}

func TestCollectBundleTokensReadsAnIssueOnceWhenAMemberIsAnotherMembersChild(t *testing.T) {
	f := newTokensBundleFake()
	f.add("bu-a", `{"bundle":"bu-a"}`)
	f.addChild("bu-a", "bu-a.1")
	f.issues["bu-a.1"].Metadata = json.RawMessage(`{"bundle":"bu-a"}`)
	f.record("bu-a.1", 1, tokenBody("coder", "ag1", 10, 1, 1))
	b, err := collectBundleTokens(context.Background(), f, "bu-a.1")
	if err != nil || b == nil {
		t.Fatalf("%+v, %v", b, err)
	}
	if b.Tokens != 10 || b.Agents != 1 || !reflect.DeepEqual(b.Members, []string{"bu-a", "bu-a.1"}) {
		t.Errorf("bundle = %+v", b)
	}
	reads := 0
	for _, id := range f.gets {
		if id == "bu-a.1" {
			reads++
		}
	}
	// One Get for the metadata, one for the comments: never a second walk.
	if reads != 2 {
		t.Errorf("bu-a.1 was read %d times (%v), want 2", reads, f.gets)
	}
}

func TestCollectBundleTokensNilWhenThereIsNoBundle(t *testing.T) {
	ctx := context.Background()
	f := bundleOfThree()
	f.record("bu-d", 1, tokenBody("coder", "ag4", 5, 1, 1))
	if b, err := collectBundleTokens(ctx, f, "bu-d"); b != nil || err != nil {
		t.Errorf("unbundled: %+v, %v", b, err)
	}

	solo := newTokensBundleFake()
	solo.add("bu-s", `{"bundle":"bu-s"}`)
	if b, err := collectBundleTokens(ctx, solo, "bu-s"); b != nil || err != nil {
		t.Errorf("bundle of one: %+v, %v", b, err)
	}

	// The only other bead is a primary that is not in this tracker: still a bundle of one.
	orphan := newTokensBundleFake()
	orphan.add("bu-m", `{"bundle":"bu-gone"}`)
	if b, err := collectBundleTokens(ctx, orphan, "bu-m"); b != nil || err != nil {
		t.Errorf("missing primary: %+v, %v", b, err)
	}

	wisp := bundleOfThree()
	wisp.issues["bu-b"].Ephemeral = true
	if b, err := collectBundleTokens(ctx, wisp, "bu-b"); b != nil || err != nil {
		t.Errorf("wisp: %+v, %v", b, err)
	}
}

func TestCollectBundleTokensErrors(t *testing.T) {
	if _, err := collectBundleTokens(context.Background(), newTokensBundleFake(), "bu-x"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("missing issue: %v", err)
	}
}

func TestTokensReportBundleJSONIsAdditive(t *testing.T) {
	rep := rollupTokens([]tokenIssue{{ID: "bu-b"}})
	rep.Bundle = &tokensBundle{Primary: "bu-a", Members: []string{"bu-a", "bu-b"}, tokenTotals: newTokenTotals()}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	want := `{"primary":"bu-a","members":["bu-a","bu-b"],"tokens":0,"agents":0,"unknown_agents":0,"tool_uses":0,"minutes":0,"by_role":{}}`
	if string(m["bundle"]) != want {
		t.Errorf("bundle = %s\nwant %s", m["bundle"], want)
	}
	// The issue's own blocks are not touched by it.
	for _, k := range []string{"issue_id", "self", "descendants", "total"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q", k)
		}
	}
}

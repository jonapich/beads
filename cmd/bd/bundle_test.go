package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/steveyegge/beads/internal/storage"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

func bundleIssue(id string, status types.Status, meta string) *types.Issue {
	return &types.Issue{
		ID: id, Title: "title " + id, Status: status, Priority: 2,
		IssueType: types.TypeTask, Metadata: json.RawMessage(meta),
	}
}

func TestBundleKeyOf(t *testing.T) {
	tests := []struct {
		name string
		meta string
		want string
	}{
		{"absent", ``, ""},
		{"other keys only", `{"stage":"code"}`, ""},
		{"number", `{"bundle":42}`, ""},
		{"object", `{"bundle":{"id":"a-1"}}`, ""},
		{"blank", `{"bundle":"   "}`, ""},
		{"not id shaped", `{"bundle":"not an id"}`, ""},
		{"no dash", `{"bundle":"pong"}`, ""},
		{"ok", `{"bundle":"pong-a"}`, "pong-a"},
		{"trimmed", `{"bundle":"  pong-a.1 "}`, "pong-a.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bundleKeyOf(bundleIssue("x-1", types.StatusOpen, tt.meta)); got != tt.want {
				t.Errorf("bundleKeyOf(%s) = %q, want %q", tt.meta, got, tt.want)
			}
		})
	}
	if got := bundleKeyOf(nil); got != "" {
		t.Errorf("bundleKeyOf(nil) = %q", got)
	}
}

func TestFormatBundleBlock(t *testing.T) {
	a := bundleIssue("pong-a", types.StatusInProgress, `{"bundle":"pong-a","stage":"code"}`)
	b := bundleIssue("pong-b", types.StatusOpen, `{"bundle":"pong-a"}`)
	c := bundleIssue("pong-c", types.StatusClosed, `{"bundle":"pong-a","stage":"verify"}`)
	view := &bundleView{Primary: "pong-a", Members: []*types.Issue{a, b, c}}

	t.Run("nil renders nothing", func(t *testing.T) {
		if got := formatBundleBlock(nil, "pong-a"); got != "" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("primary view has no pointer line", func(t *testing.T) {
		got := ansi.Strip(formatBundleBlock(view, "pong-a"))
		for _, want := range []string{
			"BUNDLE  primary pong-a · 3 beads",
			"◆ ◐ pong-a: title pong-a P2 · code",
			"· ○ pong-b: title pong-b P2",
			"· ✓ pong-c: title pong-c P2 · verify",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("block lacks %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "Shared hand-offs") {
			t.Errorf("the primary's own view must not point at itself:\n%s", got)
		}
	})

	t.Run("member view points at the primary", func(t *testing.T) {
		got := ansi.Strip(formatBundleBlock(view, "pong-b"))
		if !strings.Contains(got, "  Shared hand-offs are on the primary: bd comments pong-a\n") {
			t.Errorf("block lacks the pointer line:\n%s", got)
		}
	})

	t.Run("a bead without a stage shows none", func(t *testing.T) {
		got := ansi.Strip(formatBundleBlock(view, "pong-b"))
		for _, line := range strings.Split(got, "\n") {
			if strings.Contains(line, "pong-b:") && strings.Contains(line, "· code") {
				t.Errorf("pong-b has no stage: %q", line)
			}
			if strings.Contains(line, "pong-b:") && !strings.HasSuffix(strings.TrimSpace(line), "P2") {
				t.Errorf("pong-b row should end at its priority: %q", line)
			}
		}
	})

	t.Run("a closed member is muted", func(t *testing.T) {
		// Muting is style, so compare the raw rows: a closed row differs from
		// the same row rendered for an open member. Under a no-color test
		// environment both are plain, so only assert when styling is on.
		raw := formatBundleBlock(view, "pong-a")
		if ansi.Strip(raw) == raw {
			t.Skip("no styling in this environment")
		}
		var closedRow string
		for _, line := range strings.Split(raw, "\n") {
			if strings.Contains(ansi.Strip(line), "pong-c:") {
				closedRow = line
			}
		}
		if closedRow == "" || !strings.Contains(closedRow, "\x1b[") {
			t.Errorf("closed row not styled: %q", closedRow)
		}
	})

	t.Run("a missing primary", func(t *testing.T) {
		missing := &bundleView{Primary: "pong-a", PrimaryMissing: true, Members: []*types.Issue{b, c}}
		got := ansi.Strip(formatBundleBlock(missing, "pong-b"))
		for _, want := range []string{
			"primary pong-a · 3 beads",
			"◆ pong-a (not in this tracker)",
			"Shared hand-offs are on the primary: bd comments pong-a",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("block lacks %q:\n%s", want, got)
			}
		}
	})

	t.Run("no orchestration words", func(t *testing.T) {
		got := strings.ToLower(ansi.Strip(formatBundleBlock(view, "pong-b")))
		for _, word := range []string{"report", "scout"} {
			if strings.Contains(got, word) {
				t.Errorf("block contains %q:\n%s", word, got)
			}
		}
	})
}

// fakeBundleReader answers List from a fixed set the way the real reader does
// for a metadata filter, in pages, and Get from the same set.
type fakeBundleReader struct {
	issueops.Reader
	all       []*types.Issue
	listCalls int
	listReqs  []issueops.ListRequest
	getErr    error
}

func (f *fakeBundleReader) List(_ context.Context, req issueops.ListRequest) (issueops.IssuePage, error) {
	f.listCalls++
	f.listReqs = append(f.listReqs, req)
	var matched []*types.Issue
	for _, is := range f.all {
		if bundleKeyOf(is) == req.MetadataFields[bundleMetadataKey] {
			matched = append(matched, is)
		}
	}
	limit := len(matched)
	if req.Limit != nil && *req.Limit > 0 {
		limit = *req.Limit
	}
	start := min(req.Offset, len(matched))
	end := min(start+limit, len(matched))
	page := issueops.IssuePage{HasMore: end < len(matched)}
	for _, is := range matched[start:end] {
		page.Items = append(page.Items, &types.IssueWithCounts{Issue: is})
	}
	return page, nil
}

func (f *fakeBundleReader) Get(_ context.Context, req issueops.GetRequest) (*issueops.IssueDetails, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	for _, is := range f.all {
		if is.ID == req.ID {
			return &issueops.IssueDetails{Issue: *is}, nil
		}
	}
	return nil, fmt.Errorf("get %s: %w", req.ID, storage.ErrNotFound)
}

func TestReadBundle(t *testing.T) {
	ctx := context.Background()
	a := bundleIssue("pong-a", types.StatusOpen, `{"bundle":"pong-a"}`)
	b := bundleIssue("pong-b", types.StatusOpen, `{"bundle":"pong-a"}`)
	c := bundleIssue("pong-c", types.StatusClosed, `{"bundle":"pong-a"}`)
	d := bundleIssue("pong-d", types.StatusOpen, ``)

	t.Run("no key reads nothing", func(t *testing.T) {
		rd := &fakeBundleReader{all: []*types.Issue{a, b, c, d}}
		got, err := readBundle(ctx, rd, d)
		if err != nil || got != nil {
			t.Fatalf("readBundle = %v, %v; want nil, nil", got, err)
		}
		if rd.listCalls != 0 {
			t.Errorf("an unbundled bead must not query: %d List calls", rd.listCalls)
		}
	})

	t.Run("primary first then by id, closed included", func(t *testing.T) {
		rd := &fakeBundleReader{all: []*types.Issue{c, b, d, a}}
		got, err := readBundle(ctx, rd, b)
		if err != nil || got == nil {
			t.Fatalf("readBundle = %v, %v", got, err)
		}
		var ids []string
		for _, m := range got.Members {
			ids = append(ids, m.ID)
		}
		if want := "pong-a,pong-b,pong-c"; strings.Join(ids, ",") != want {
			t.Errorf("members = %v, want %s", ids, want)
		}
		if got.Primary != "pong-a" || got.PrimaryMissing {
			t.Errorf("view = %+v", got)
		}
		req := rd.listReqs[0]
		if !req.AllFlag || req.MetadataFields[bundleMetadataKey] != "pong-a" {
			t.Errorf("list request = %+v", req)
		}
	})

	t.Run("a bundle of one reads nothing", func(t *testing.T) {
		solo := bundleIssue("pong-s", types.StatusOpen, `{"bundle":"pong-s"}`)
		rd := &fakeBundleReader{all: []*types.Issue{solo, d}}
		got, err := readBundle(ctx, rd, solo)
		if err != nil || got != nil {
			t.Fatalf("readBundle = %v, %v; want nil, nil", got, err)
		}
	})

	t.Run("a primary without the key is fetched", func(t *testing.T) {
		bare := bundleIssue("pong-a", types.StatusOpen, ``)
		rd := &fakeBundleReader{all: []*types.Issue{bare, b}}
		got, err := readBundle(ctx, rd, b)
		if err != nil || got == nil {
			t.Fatalf("readBundle = %v, %v", got, err)
		}
		if got.PrimaryMissing || len(got.Members) != 2 || got.Members[0].ID != "pong-a" {
			t.Errorf("view = %+v", got)
		}
	})

	t.Run("a missing primary is flagged", func(t *testing.T) {
		rd := &fakeBundleReader{all: []*types.Issue{b, c}}
		got, err := readBundle(ctx, rd, b)
		if err != nil || got == nil {
			t.Fatalf("readBundle = %v, %v", got, err)
		}
		if !got.PrimaryMissing || len(got.Members) != 2 || got.size() != 3 {
			t.Errorf("view = %+v (size %d)", got, got.size())
		}
	})

	t.Run("a backend failure on the primary is an error", func(t *testing.T) {
		rd := &fakeBundleReader{all: []*types.Issue{b, c}, getErr: errors.New("boom")}
		if _, err := readBundle(ctx, rd, b); err == nil {
			t.Error("a non-not-found failure must pass through")
		}
		if got := bundleBlockFor(ctx, b, func() (issueops.Reader, error) { return rd, nil }); got != "" {
			t.Errorf("a failed read must render nothing, got %q", got)
		}
	})

	t.Run("pages until nothing is left", func(t *testing.T) {
		all := []*types.Issue{a}
		for i := 0; i < bundlePageSize+20; i++ {
			all = append(all, bundleIssue(fmt.Sprintf("pong-m%03d", i), types.StatusOpen, `{"bundle":"pong-a"}`))
		}
		rd := &fakeBundleReader{all: all}
		got, err := readBundle(ctx, rd, a)
		if err != nil || got == nil {
			t.Fatalf("readBundle = %v, %v", got, err)
		}
		if len(got.Members) != len(all) {
			t.Errorf("members = %d, want %d", len(got.Members), len(all))
		}
		if rd.listCalls != 2 {
			t.Errorf("List calls = %d, want 2", rd.listCalls)
		}
	})
}

func TestBundleBlockForSkips(t *testing.T) {
	ctx := context.Background()
	opened := 0
	open := func() (issueops.Reader, error) {
		opened++
		return nil, errors.New("must not open")
	}
	plain := bundleIssue("pong-d", types.StatusOpen, `{"stage":"code"}`)
	if got := bundleBlockFor(ctx, plain, open); got != "" || opened != 0 {
		t.Errorf("unbundled: got %q, opened %d times", got, opened)
	}
	wisp := bundleIssue("pong-w", types.StatusOpen, `{"bundle":"pong-a"}`)
	wisp.Ephemeral = true
	if got := bundleBlockFor(ctx, wisp, open); got != "" || opened != 0 {
		t.Errorf("wisp: got %q, opened %d times", got, opened)
	}
	bundled := bundleIssue("pong-b", types.StatusOpen, `{"bundle":"pong-a"}`)
	if got := bundleBlockFor(ctx, bundled, open); got != "" || opened != 1 {
		t.Errorf("reader failure: got %q, opened %d times", got, opened)
	}
}

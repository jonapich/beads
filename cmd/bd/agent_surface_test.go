package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

func TestMarkdownSection(t *testing.T) {
	doc := strings.Join([]string{
		"# Plan",
		"intro",
		"## Step A",
		"aaa",
		"### Detail",
		"ddd",
		"## Step B:",
		"bbb",
		"```",
		"## not a heading",
		"```",
		"tail",
		"## Step Bravo",
		"x",
	}, "\n")
	cases := []struct {
		want, heading string
		ok            bool
	}{
		{"## Step A\naaa\n### Detail\nddd", "step a", true},
		{"### Detail\nddd", "## Detail", true},
		{"## Step B:\nbbb\n```\n## not a heading\n```\ntail", "Step B", true},
		{"## Step Bravo\nx", "step br", true},
		{"", "not a heading", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := markdownSection(doc, tc.heading)
		if ok != tc.ok || got != tc.want {
			t.Errorf("markdownSection(%q) = %q, %v; want %q, %v", tc.heading, got, ok, tc.want, tc.ok)
		}
	}
	if got := markdownHeadings(doc); strings.Join(got, "|") != "Plan|Step A|Detail|Step B:|Step Bravo" {
		t.Errorf("markdownHeadings = %v", got)
	}
}

func TestWaterFill(t *testing.T) {
	texts := []string{strings.Repeat("a", 10), strings.Repeat("b", 1000), strings.Repeat("c", 50), strings.Repeat("d", 1000)}
	shares := waterFill(texts, 500)
	want := []int{10, 220, 50, 220}
	for i := range want {
		if shares[i] != want[i] {
			t.Fatalf("waterFill shares = %v, want %v", shares, want)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("héllo wörld", 5, "…"); got != "héll…" {
		t.Errorf("truncateRunes = %q", got)
	}
	if got := truncateRunes("short", 10, "…"); got != "short" {
		t.Errorf("truncateRunes kept = %q", got)
	}
	long := "line one is here\nline two is here\nline three"
	if got := truncateRunes(long, 36, ""); got != "line one is here\nline two is here" {
		t.Errorf("truncateRunes newline cut = %q", got)
	}
}

func testContextBundle() *contextBundle {
	var design strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&design, "design line %d with some words in it\n", i)
	}
	return &contextBundle{
		ID: "bd-1", Title: "Slice", Type: "task", Status: "open",
		Description:  "short description",
		Design:       design.String(),
		Acceptance:   "It works",
		Parent:       &contextParent{ID: "bd-0", Title: "Epic", Status: "open", Decisions: "## Decisions\n- a\n- b"},
		Dependencies: []contextRef{{ID: "bd-2", Status: "open", Title: "Dep", Type: "blocks"}},
		Comments:     []contextComment{{Author: "a", CreatedAt: "2026-01-01 00:00", Text: strings.Repeat("c", 500)}},
		CommentCount: 1,
	}
}

func TestFitContextBundleText(t *testing.T) {
	for _, max := range []int{800, 2000, 6000} {
		b := testContextBundle()
		measure := func() int { return utf8.RuneCountInString(renderContextText(b)) }
		fitContextBundle(b, max, measure)
		got := measure()
		if got > max {
			t.Errorf("max %d: rendered %d chars", max, got)
		}
		if got < max*3/4 {
			t.Errorf("max %d: rendered only %d chars, budget underused", max, got)
		}
		if b.Acceptance != "It works" || b.Description != "short description" {
			t.Errorf("max %d: short parts were cut: %q %q", max, b.Acceptance, b.Description)
		}
		if !strings.HasSuffix(b.Design, "[truncated: bd show bd-1 --field design]") {
			t.Errorf("max %d: design lacks truncation pointer: %q", max, b.Design[len(b.Design)-60:])
		}
		if len(b.Truncated) == 0 || b.Truncated[0].Part != "design" {
			t.Errorf("max %d: truncated = %+v", max, b.Truncated)
		}
	}
}

func TestFitContextBundleJSON(t *testing.T) {
	b := testContextBundle()
	measure := func() int {
		raw, _ := json.Marshal(b)
		return len(raw)
	}
	fitContextBundle(b, 3000, measure)
	if got := measure(); got > 3000 || got < 2000 {
		t.Errorf("JSON bundle is %d bytes, want 2000..3000", got)
	}
}

func TestFitContextBundleUntouchedWhenSmall(t *testing.T) {
	b := testContextBundle()
	b.Design = "small"
	b.Comments[0].Text = "hi"
	fitContextBundle(b, 8000, func() int { return utf8.RuneCountInString(renderContextText(b)) })
	if b.Design != "small" || len(b.Truncated) != 0 {
		t.Errorf("small bundle was modified: %q %+v", b.Design, b.Truncated)
	}
}

func TestCommentKindRoundTrip(t *testing.T) {
	text := joinCommentKind("handoff", `{"summary":"x"}`)
	kind, body := splitCommentKind(text)
	if kind != "handoff" || body != `{"summary":"x"}` {
		t.Fatalf("split = %q %q", kind, body)
	}
	if string(commentData(body)) != `{"summary":"x"}` {
		t.Errorf("commentData JSON = %s", commentData(body))
	}
	if string(commentData("plain text")) != `"plain text"` {
		t.Errorf("commentData text = %s", commentData("plain text"))
	}
	for _, plain := range []string{"hello", "bd-kind: Bad Kind\nx", "bd-kindhandoff"} {
		if k, b := splitCommentKind(plain); k != "" || b != plain {
			t.Errorf("splitCommentKind(%q) = %q, %q", plain, k, b)
		}
	}
}

func TestIssueLinksAndStage(t *testing.T) {
	meta := json.RawMessage(`{
		"stage": "code", "stage_changed_at": "2026-01-01T00:00:00Z",
		"link.mock": [{"url":"m1","note":"n"},{"url":"m2"}],
		"link.artifact": [{"url":"a1"}],
		"link.broken": "not an array",
		"other": 5}`)
	links := issueLinks(meta)
	var got []string
	for _, l := range links {
		got = append(got, l.Kind+":"+l.URL)
	}
	if strings.Join(got, ",") != "artifact:a1,mock:m1,mock:m2" {
		t.Errorf("issueLinks = %v", got)
	}
	if !hasLinkOfKind(meta, "mock") || hasLinkOfKind(meta, "doc") || hasLinkOfKind(meta, "broken") {
		t.Error("hasLinkOfKind wrong")
	}
	if stage, at := issueStage(meta); stage != "code" || at != "2026-01-01T00:00:00Z" {
		t.Errorf("issueStage = %q %q", stage, at)
	}
	if stage, _ := issueStage(nil); stage != "" {
		t.Errorf("issueStage(nil) = %q", stage)
	}
}

func TestStageAndClaimEdits(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("x", 3600))
	got := strings.Join(stageMetadataEdits("code", now), " ")
	if got != "stage=code stage_changed_at=2026-03-04T04:06:07Z stage_at.code=2026-03-04T04:06:07Z" {
		t.Errorf("stageMetadataEdits = %s", got)
	}
	got = strings.Join(claimMetadataEdits("s1", now), " ")
	if got != "claim.session=s1 claim.at=2026-03-04T04:06:07Z" {
		t.Errorf("claimMetadataEdits = %s", got)
	}
	if err := validateStage("Bad-Stage"); err == nil {
		t.Error("validateStage accepted Bad-Stage")
	}
}

func TestClaimIsStale(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	cases := []struct {
		name  string
		issue types.Issue
		stale bool
	}{
		{"lease expired long ago", types.Issue{LeaseExpiresAt: ago(2 * time.Hour), UpdatedAt: now}, true},
		{"lease expired recently", types.Issue{LeaseExpiresAt: ago(10 * time.Minute)}, false},
		{"live lease", types.Issue{LeaseExpiresAt: ago(-time.Hour)}, false},
		{"no lease, old update", types.Issue{UpdatedAt: *ago(3 * time.Hour)}, true},
		{"no lease, recent heartbeat", types.Issue{UpdatedAt: *ago(3 * time.Hour), HeartbeatAt: ago(time.Minute)}, false},
	}
	for _, tc := range cases {
		if got := claimIsStale(&tc.issue, time.Hour, now); got != tc.stale {
			t.Errorf("%s: claimIsStale = %v, want %v", tc.name, got, tc.stale)
		}
	}
}

func TestApplyListAgentPageAwaitingUserOrder(t *testing.T) {
	row := func(id, meta string) *types.IssueWithCounts {
		return &types.IssueWithCounts{Issue: &types.Issue{ID: id, Metadata: json.RawMessage(meta)}}
	}
	page := issueops.IssuePage{Items: []*types.IssueWithCounts{
		row("a", `{}`),
		row("b", `{"link.mock":[{"url":"u"}]}`),
		row("c", `{"link.doc":[{"url":"u"}]}`),
		row("d", `{"link.artifact":[{"url":"u"}]}`),
	}}
	in := listInput{agent: listAgentFilter{awaitingUser: true}}
	var ids []string
	for _, r := range applyListAgentPage(in, page).Items {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, "") != "bdac" {
		t.Errorf("awaiting-user order = %v, want b d a c", ids)
	}
}

func TestAwaitingUserOrderPutsWaitingLast(t *testing.T) {
	row := func(id, meta string) *types.IssueWithCounts {
		return &types.IssueWithCounts{Issue: &types.Issue{ID: id, Metadata: json.RawMessage(meta)}}
	}
	page := issueops.IssuePage{Items: []*types.IssueWithCounts{
		row("a", `{"wait":"mock","wait_at":"2026-01-01T00:00:00Z"}`),
		row("b", `{}`),
		row("c", `{"wait":"capture","link.mock":[{"url":"u"}]}`),
		row("d", `{"link.capture":[{"url":"u"}]}`),
		row("e", `{"link.build":[{"url":"u"}]}`),
	}}
	in := listInput{agent: listAgentFilter{awaitingUser: true}}
	var ids []string
	for _, r := range applyListAgentPage(in, page).Items {
		ids = append(ids, r.ID)
	}
	// d is ready to judge (capture), b and e are not waiting, a and c wait.
	if strings.Join(ids, "") != "dbeac" {
		t.Errorf("awaiting-user order = %v, want d b e a c", ids)
	}
}

func TestAgentSurfaceDefaults(t *testing.T) {
	// No config: build is a link kind, needs-playtest and needs-spec are
	// awaiting labels, and a capture link makes a question ready to judge.
	initConfigForTest(t)
	if err := validateLinkKind("build"); err != nil {
		t.Errorf("validateLinkKind(build) = %v", err)
	}
	for _, label := range []string{"needs-decision", "needs-spec", "needs-design", "needs-playtest"} {
		if !containsString(configList(cfgAwaitingUserLabels, defaultAwaitingUserLabels), label) {
			t.Errorf("default awaiting_user.labels lacks %s", label)
		}
		if !approvalExemptOnCreate([]string{label}, types.TypeTask, false) {
			t.Errorf("approval stamping does not exempt %s", label)
		}
	}
	judged := &types.IssueWithCounts{Issue: &types.Issue{Metadata: json.RawMessage(`{"link.capture":[{"url":"u"}]}`)}}
	if !readyToJudge(judged) {
		t.Error("a capture link does not make a question ready to judge")
	}
	built := &types.IssueWithCounts{Issue: &types.Issue{Metadata: json.RawMessage(`{"link.build":[{"url":"u"}]}`)}}
	if readyToJudge(built) {
		t.Error("a build link makes a question ready to judge; playtest questions need no artifact")
	}
}

func TestWaitMetadataEdits(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	set, unset := waitMetadataEdits("mock", "slider mock", "fx-coder", now)
	if got := strings.Join(set, " "); got != "wait=mock wait_at=2026-03-04T05:06:07Z wait_by=fx-coder wait_note=slider mock" || len(unset) != 0 {
		t.Errorf("with note: set=%q unset=%v", got, unset)
	}
	set, unset = waitMetadataEdits("build", "", "fx-coder", now)
	if got := strings.Join(set, " "); got != "wait=build wait_at=2026-03-04T05:06:07Z wait_by=fx-coder" || strings.Join(unset, " ") != "wait_note" {
		t.Errorf("without note: set=%q unset=%v", got, unset)
	}
	meta := json.RawMessage(`{"wait":"capture","wait_note":"lane 4","wait_at":"2026-01-01T00:00:00Z","wait_by":"a"}`)
	if kind, note, at, by := issueWait(meta); kind != "capture" || note != "lane 4" || at != "2026-01-01T00:00:00Z" || by != "a" {
		t.Errorf("issueWait = %q %q %q %q", kind, note, at, by)
	}
	if kind, _, _, _ := issueWait(nil); kind != "" {
		t.Errorf("issueWait(nil) = %q", kind)
	}
}

// waitTestCommand is a stand-in for bd update with the flags the agent edits read.
func waitTestCommand(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("stage", "", "")
	cmd.Flags().String("wait-on", "", "")
	cmd.Flags().String("wait-note", "", "")
	cmd.Flags().Bool("clear-wait", false, "")
	cmd.Flags().Bool("claim", false, "")
	cmd.Flags().String("session", "", "")
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func TestAgentUpdateMetadataEditsWait(t *testing.T) {
	initConfigForTest(t)

	set, unset, err := agentUpdateMetadataEdits(waitTestCommand(t, "--wait-on", "mock", "--wait-note", "slider mock"))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(set, "|")
	for _, want := range []string{"wait=mock", "wait_at=20", "wait_by=", "wait_note=slider mock"} {
		if !strings.Contains(joined, want) {
			t.Errorf("--wait-on set edits lack %q: %v", want, set)
		}
	}
	if len(unset) != 0 {
		t.Errorf("--wait-on with a note unset %v", unset)
	}

	// Without a note the old note goes.
	_, unset, err = agentUpdateMetadataEdits(waitTestCommand(t, "--wait-on", "capture"))
	if err != nil || strings.Join(unset, " ") != "wait_note" {
		t.Errorf("--wait-on without note: unset=%v err=%v", unset, err)
	}

	// --clear-wait drops all four keys and sets nothing.
	set, unset, err = agentUpdateMetadataEdits(waitTestCommand(t, "--clear-wait"))
	if err != nil || len(set) != 0 || strings.Join(unset, " ") != "wait wait_note wait_at wait_by" {
		t.Errorf("--clear-wait: set=%v unset=%v err=%v", set, unset, err)
	}

	// A wait rides with --stage in the same set list.
	set, _, err = agentUpdateMetadataEdits(waitTestCommand(t, "--stage", "code", "--wait-on", "build"))
	if err != nil || !strings.Contains(strings.Join(set, "|"), "stage=code") || !strings.Contains(strings.Join(set, "|"), "wait=build") {
		t.Errorf("--stage with --wait-on: set=%v err=%v", set, err)
	}

	for name, args := range map[string][]string{
		"clear with wait-on":      {"--clear-wait", "--wait-on", "mock"},
		"clear with wait-note":    {"--clear-wait", "--wait-note", "x"},
		"wait-note without kind":  {"--wait-note", "x"},
		"kind outside link.kinds": {"--wait-on", "bogus"},
		"empty kind":              {"--wait-on", ""},
	} {
		if _, _, err := agentUpdateMetadataEdits(waitTestCommand(t, args...)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	_, _, err = agentUpdateMetadataEdits(waitTestCommand(t, "--wait-on", "bogus"))
	if err == nil || !strings.Contains(err.Error(), "link.kinds allows mock, artifact, capture, build, commit, doc") {
		t.Errorf("bad kind error = %v, want the link.kinds message", err)
	}
	if set, unset, err := agentUpdateMetadataEdits(waitTestCommand(t)); err != nil || len(set) != 0 || len(unset) != 0 {
		t.Errorf("no flags: set=%v unset=%v err=%v", set, unset, err)
	}
}

func TestContextBundleWait(t *testing.T) {
	details := &types.IssueDetails{Issue: types.Issue{
		ID: "bd-1", Title: "Pick the slider", IssueType: types.TypeTask, Status: types.StatusOpen,
		Metadata: json.RawMessage(`{"wait":"mock","wait_note":"HTML slider mock","wait_at":"2026-03-04T05:06:07Z","wait_by":"fx-coder","team":"fx"}`),
	}}
	b := buildContextBundle(context.Background(), nil, details, 3)
	if b.Wait == nil || b.Wait.Kind != "mock" || b.Wait.Note != "HTML slider mock" || b.Wait.At != "2026-03-04T05:06:07Z" || b.Wait.By != "fx-coder" {
		t.Fatalf("Wait = %+v", b.Wait)
	}
	if len(b.Metadata) != 1 || b.Metadata["team"] != "fx" {
		t.Errorf("wait keys leaked into metadata: %v", b.Metadata)
	}
	text := renderContextText(b)
	if !strings.Contains(text, "waiting on: mock (HTML slider mock) since 2026-03-04T05:06:07Z") {
		t.Errorf("context text lacks the wait fact:\n%s", text)
	}
	if strings.Contains(text, "wait_at=") || strings.Contains(text, "## metadata\nwait") {
		t.Errorf("wait keys appear in the metadata section:\n%s", text)
	}
	raw, _ := json.Marshal(b)
	if !strings.Contains(string(raw), `"wait":{"kind":"mock","note":"HTML slider mock","at":"2026-03-04T05:06:07Z","by":"fx-coder"}`) {
		t.Errorf("context JSON lacks the Wait object: %s", raw)
	}

	// Not waiting: no fact, no object.
	details.Metadata = json.RawMessage(`{"team":"fx"}`)
	b = buildContextBundle(context.Background(), nil, details, 3)
	raw, _ = json.Marshal(b)
	if b.Wait != nil || strings.Contains(renderContextText(b), "waiting on") || strings.Contains(string(raw), `"wait"`) {
		t.Errorf("a bead with no wait shows one: %s", raw)
	}
}

func TestParentDecisions(t *testing.T) {
	pd := &types.IssueDetails{Issue: types.Issue{Notes: "n1", Design: "x\n## Decisions\n- d1\n## Next\ny"}}
	if got := parentDecisions(pd); got != "## Decisions\n- d1" {
		t.Errorf("parentDecisions = %q", got)
	}
	pd = &types.IssueDetails{Issue: types.Issue{Notes: "just notes"}}
	if got := parentDecisions(pd); got != "just notes" {
		t.Errorf("parentDecisions fallback = %q", got)
	}
}

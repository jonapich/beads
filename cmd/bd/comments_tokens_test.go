package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

var tokensT0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// tokensComment builds a kind tokens comment created sec seconds after t0.
func tokensComment(sec int, body string) tokenComment {
	return tokenComment{Text: joinCommentKind(tokensKind, body), CreatedAt: tokensT0.Add(time.Duration(sec) * time.Second)}
}

func tokenBody(agentType, agentID string, tokens any, toolUses, minutes any) string {
	m := map[string]any{"agent_type": agentType, "agent_id": agentID, "tokens": tokens, "tool_uses": toolUses, "minutes": minutes}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestRollupTokensNewestRecordPerAgentWins(t *testing.T) {
	rep := rollupTokens([]tokenIssue{{ID: "x-1", Comments: []tokenComment{
		tokensComment(1, tokenBody("coder", "a1", 100, 5, 2.5)),
		tokensComment(9, tokenBody("coder", "a1", 400, 9, 6.0)), // a resume: a larger running total
		tokensComment(5, tokenBody("coder", "a1", 250, 7, 4.0)), // older by created_at, later in order
	}}})
	if rep.Self.Tokens != 400 || rep.Self.Agents != 1 || rep.Self.ToolUses != 9 || rep.Self.Minutes != 6 {
		t.Errorf("self = %+v", rep.Self.tokenRoleTotals)
	}
	if rep.Total.Tokens != 400 || rep.Descendants.Tokens != 0 {
		t.Errorf("total %d, descendants %d", rep.Total.Tokens, rep.Descendants.Tokens)
	}
}

func TestRollupTokensSameSecondTieGoesToTheLaterRecord(t *testing.T) {
	rep := rollupTokens([]tokenIssue{{ID: "x-1", Comments: []tokenComment{
		tokensComment(3, tokenBody("coder", "a1", 100, 1, 1)),
		tokensComment(3, tokenBody("coder", "a1", 200, 2, 2)),
	}}})
	if rep.Total.Tokens != 200 {
		t.Errorf("tokens = %d, want the later of two same-second records (200)", rep.Total.Tokens)
	}
}

func TestRollupTokensRecordWithoutAgentIDIsNeverDeduplicated(t *testing.T) {
	rep := rollupTokens([]tokenIssue{{ID: "x-1", Comments: []tokenComment{
		tokensComment(1, `{"agent_type":"coder","tokens":10}`),
		tokensComment(2, `{"agent_type":"coder","tokens":20}`),
		tokensComment(3, `{"agent_type":"coder","agent_id":"  ","tokens":30}`),
		tokensComment(4, `{"agent_type":"coder","agent_id":7,"tokens":40}`),
	}}})
	if rep.Total.Tokens != 100 || rep.Total.Agents != 4 {
		t.Errorf("total = %+v, want 100 tokens over 4 agents", rep.Total.tokenRoleTotals)
	}
}

func TestRollupTokensUnknownAgents(t *testing.T) {
	rep := rollupTokens([]tokenIssue{{ID: "x-1", Comments: []tokenComment{
		tokensComment(1, tokenBody("coder", "null", nil, 3, 1.0)),
		tokensComment(2, tokenBody("coder", "neg", -5, 4, 2.0)),
		tokensComment(3, tokenBody("coder", "frac", 12.5, nil, nil)),
		tokensComment(4, tokenBody("coder", "str", "99", 1, 1)),
		tokensComment(5, tokenBody("coder", "whole", 1500.0, 1, 1)),
	}}})
	c := rep.Total.ByRole["coder"]
	if c.Agents != 5 || c.UnknownAgents != 4 || c.Tokens != 1500 {
		t.Errorf("coder = %+v, want 5 agents, 4 unknown, 1500 tokens", c)
	}
	// tool_uses and minutes are still summed for an agent without a token figure.
	if c.ToolUses != 3+4+1+1 || c.Minutes != 5 {
		t.Errorf("coder tool_uses %d minutes %v, want 9 and 5", c.ToolUses, c.Minutes)
	}
}

func TestRollupTokensByRoleSums(t *testing.T) {
	rep := rollupTokens([]tokenIssue{{ID: "x-1", Comments: []tokenComment{
		tokensComment(1, tokenBody("coder", "c1", 100, 1, 1.0)),
		tokensComment(2, tokenBody("coder", "c2", 50, 2, 0.5)),
		tokensComment(3, tokenBody("advisor", "v1", 70, 3, 2.0)),
		tokensComment(4, `{"agent_id":"n1","tokens":5}`), // no agent_type
	}}})
	want := map[string]tokenRoleTotals{
		"coder":   {Tokens: 150, Agents: 2, ToolUses: 3, Minutes: 1.5},
		"advisor": {Tokens: 70, Agents: 1, ToolUses: 3, Minutes: 2},
		"none":    {Tokens: 5, Agents: 1},
	}
	if !reflect.DeepEqual(rep.Total.ByRole, want) {
		t.Errorf("by_role = %+v\nwant %+v", rep.Total.ByRole, want)
	}
	if rep.Total.Tokens != 225 || rep.Total.Agents != 4 {
		t.Errorf("total = %+v", rep.Total.tokenRoleTotals)
	}
}

func TestRollupTokensTwoLevelsIncludingAClosedChild(t *testing.T) {
	rep := rollupTokens([]tokenIssue{
		{ID: "x-1", Comments: []tokenComment{tokensComment(1, tokenBody("advisor", "v1", 10, 1, 1))}},
		{ID: "x-1.1", Comments: []tokenComment{tokensComment(2, tokenBody("coder", "c1", 100, 1, 1))}},
		{ID: "x-1.1.1", Comments: []tokenComment{tokensComment(3, tokenBody("coder", "c2", 1000, 1, 1))}},
		{ID: "x-1.2"}, // a closed child with no comments still counts as a descendant
	})
	if rep.IssueID != "x-1" || rep.Descendants.Issues != 3 {
		t.Errorf("issue %q, descendants.issues %d", rep.IssueID, rep.Descendants.Issues)
	}
	if rep.Self.Tokens != 10 || rep.Descendants.Tokens != 1100 || rep.Total.Tokens != 1110 {
		t.Errorf("self %d, descendants %d, total %d", rep.Self.Tokens, rep.Descendants.Tokens, rep.Total.Tokens)
	}
	if rep.Descendants.ByRole["coder"].Agents != 2 || rep.Total.ByRole["advisor"].Tokens != 10 {
		t.Errorf("by_role: descendants %+v total %+v", rep.Descendants.ByRole, rep.Total.ByRole)
	}
}

func TestRollupTokensSameAgentOnTwoBeadsCountsOnce(t *testing.T) {
	rep := rollupTokens([]tokenIssue{
		{ID: "x-1", Comments: []tokenComment{tokensComment(1, tokenBody("coder", "a1", 100, 1, 1))}},
		{ID: "x-1.1", Comments: []tokenComment{tokensComment(9, tokenBody("coder", "a1", 300, 3, 3))}},
	})
	if rep.Total.Tokens != 300 || rep.Total.Agents != 1 {
		t.Errorf("total = %+v, want the newest record (300) once", rep.Total.tokenRoleTotals)
	}
	// The agent is attributed to the bead that holds its newest record.
	if rep.Self.Agents != 0 || rep.Descendants.Agents != 1 || rep.Descendants.Tokens != 300 {
		t.Errorf("self %+v descendants %+v", rep.Self.tokenRoleTotals, rep.Descendants.tokenRoleTotals)
	}
}

func TestRollupTokensPongShapedRecordCounts(t *testing.T) {
	// What pong's slice_tokens.ps1 writes: no model, no usage.
	rep := rollupTokens([]tokenIssue{{ID: "x-1", Comments: []tokenComment{
		tokensComment(1, `{"agent_type":"coder-senior","agent_id":"a1","tokens":123456,"tool_uses":42,"minutes":12.5}`),
	}}})
	if rep.Total.Tokens != 123456 || rep.Total.ToolUses != 42 || rep.Total.Minutes != 12.5 {
		t.Errorf("total = %+v", rep.Total.tokenRoleTotals)
	}
	if _, ok := rep.Total.ByRole["coder-senior"]; !ok {
		t.Errorf("by_role = %+v, want the raw agent_type", rep.Total.ByRole)
	}
}

func TestRollupTokensIgnoresOtherKindsAndNonObjectBodies(t *testing.T) {
	rep := rollupTokens([]tokenIssue{{ID: "x-1", Comments: []tokenComment{
		{Text: "plain comment", CreatedAt: tokensT0},
		{Text: joinCommentKind("handoff", `{"agent_id":"h","tokens":999}`), CreatedAt: tokensT0},
		tokensComment(1, `[1,2,3]`),
		tokensComment(2, `null`),
		tokensComment(3, `not json`),
		tokensComment(4, `"a string"`),
		tokensComment(5, tokenBody("coder", "a1", 7, 1, 1)),
	}}})
	if rep.Total.Agents != 1 || rep.Total.Tokens != 7 {
		t.Errorf("total = %+v, want only the one object record", rep.Total.tokenRoleTotals)
	}
}

func TestRollupTokensEmptyShapesEmitObjectsNotNull(t *testing.T) {
	b, err := json.Marshal(rollupTokens([]tokenIssue{{ID: "x-1"}}))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"issue_id":"x-1",` +
		`"self":{"tokens":0,"agents":0,"unknown_agents":0,"tool_uses":0,"minutes":0,"by_role":{}},` +
		`"descendants":{"issues":0,"tokens":0,"agents":0,"unknown_agents":0,"tool_uses":0,"minutes":0,"by_role":{}},` +
		`"total":{"tokens":0,"agents":0,"unknown_agents":0,"tool_uses":0,"minutes":0,"by_role":{}}}`
	if string(b) != want {
		t.Errorf("json =\n%s\nwant\n%s", b, want)
	}
}

func TestGroupDigits(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1234: "-1,234"} {
		if got := groupDigits(n); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", n, got, want)
		}
	}
}

// tokensFakeReader serves a small tree: x-1 -> x-1.1 (closed, 1 comment) -> x-1.1.1, and x-1.2 (no comments).
// The dotted-id arm of the real filter reaches x-1.1.1 from x-1 as well, so the
// fake answers it for both parents to prove the visited set.
type tokensFakeReader struct {
	children map[string][]string
	comments map[string][]*types.Comment
	gets     []string
	listErr  error
	hasMore  bool
}

func (r *tokensFakeReader) Ready(context.Context, issueops.ReadyRequest) (issueops.IssuePage, error) {
	return issueops.IssuePage{}, errors.New("not used")
}

func (r *tokensFakeReader) List(_ context.Context, req issueops.ListRequest) (issueops.IssuePage, error) {
	if r.listErr != nil {
		return issueops.IssuePage{}, r.listErr
	}
	if !req.AllFlag || req.Limit == nil || *req.Limit != 0 || req.IncludeComments {
		return issueops.IssuePage{}, fmt.Errorf("unexpected list request %+v", req)
	}
	page := issueops.IssuePage{HasMore: r.hasMore}
	for _, id := range r.children[req.ParentID] {
		page.Items = append(page.Items, &types.IssueWithCounts{Issue: &types.Issue{ID: id}, CommentCount: len(r.comments[id])})
	}
	return page, nil
}

func (r *tokensFakeReader) Get(_ context.Context, req issueops.GetRequest) (*issueops.IssueDetails, error) {
	r.gets = append(r.gets, req.ID)
	if !req.IncludeComments {
		return nil, errors.New("comments not requested")
	}
	if req.ID == "x-missing" {
		return nil, issueops.ErrNotFound
	}
	return &issueops.IssueDetails{Comments: r.comments[req.ID]}, nil
}

func tokensTypesComment(id string, sec int, body string) *types.Comment {
	return &types.Comment{IssueID: id, Text: joinCommentKind(tokensKind, body), CreatedAt: tokensT0.Add(time.Duration(sec) * time.Second)}
}

func TestCollectTokenIssuesWalksEveryLevelOnce(t *testing.T) {
	rd := &tokensFakeReader{
		children: map[string][]string{
			"x-1":   {"x-1.1", "x-1.2", "x-1.1.1"},
			"x-1.1": {"x-1.1.1"},
		},
		comments: map[string][]*types.Comment{
			"x-1":     {tokensTypesComment("x-1", 1, tokenBody("advisor", "v1", 10, 1, 1))},
			"x-1.1":   {tokensTypesComment("x-1.1", 2, tokenBody("coder", "c1", 100, 1, 1))},
			"x-1.1.1": {tokensTypesComment("x-1.1.1", 3, tokenBody("coder", "c2", 1000, 1, 1))},
		},
	}
	issues, err := collectTokenIssues(context.Background(), rd, "x-1")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, i := range issues {
		ids = append(ids, i.ID)
	}
	if want := []string{"x-1", "x-1.1", "x-1.2", "x-1.1.1"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("issues = %v, want %v", ids, want)
	}
	// x-1.2 has no comments, so it is never read; every other issue is read once.
	if want := []string{"x-1", "x-1.1", "x-1.1.1"}; !reflect.DeepEqual(rd.gets, want) {
		t.Errorf("gets = %v, want %v", rd.gets, want)
	}
	if rep := rollupTokens(issues); rep.Total.Tokens != 1110 || rep.Descendants.Issues != 3 {
		t.Errorf("rollup = total %d, descendants.issues %d", rep.Total.Tokens, rep.Descendants.Issues)
	}
}

func TestCollectTokenIssuesErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := collectTokenIssues(ctx, &tokensFakeReader{}, "x-missing"); !errors.Is(err, issueops.ErrNotFound) {
		t.Errorf("missing root: %v", err)
	}
	if _, err := collectTokenIssues(ctx, &tokensFakeReader{listErr: errors.New("boom")}, "x-1"); err == nil {
		t.Error("a listing failure was swallowed")
	}
	if _, err := collectTokenIssues(ctx, &tokensFakeReader{hasMore: true}, "x-1"); err == nil {
		t.Error("a truncated listing was accepted")
	}
}

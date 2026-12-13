package main

// comments_tokens.go: `bd comments <id> --tokens`, the read surface of the
// agent token cost that `bd claude-hook SubagentStop` (or any other writer of
// kind `tokens` comments) records on beads.
//
// Storage is append-only: every stop of an agent adds a kind `tokens` comment,
// and a resumed agent writes a new running total. Nothing is edited or deleted;
// the figures are deduplicated here, at read time, by agent_id. The rule is
// documented word for word in docs/integrations/claude-code.md.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

// tokensKind is the comment kind that carries one agent's figures.
const tokensKind = "tokens"

// tokensNoRole is the by_role key of a record without an agent_type.
const tokensNoRole = "none"

// tokenRoleTotals is the figures of the agents of one role (agent_type).
type tokenRoleTotals struct {
	Tokens int64 `json:"tokens"`
	// Agents counts distinct agents, those without a usable token figure
	// included; UnknownAgents is the part of Agents without one.
	Agents        int     `json:"agents"`
	UnknownAgents int     `json:"unknown_agents"`
	ToolUses      int     `json:"tool_uses"`
	Minutes       float64 `json:"minutes"`
}

// tokenTotals is tokenRoleTotals over every role, with the per-role split.
type tokenTotals struct {
	tokenRoleTotals
	ByRole map[string]tokenRoleTotals `json:"by_role"`
}

// tokenDescendantTotals adds the number of descendant issues that were read.
type tokenDescendantTotals struct {
	Issues int `json:"issues"`
	tokenTotals
}

// tokensReport is the --json shape of `bd comments <id> --tokens`.
type tokensReport struct {
	IssueID     string                `json:"issue_id"`
	Self        tokenTotals           `json:"self"`
	Descendants tokenDescendantTotals `json:"descendants"`
	Total       tokenTotals           `json:"total"`
	// Bundle is present only when the issue carries metadata bundle=<primary>
	// and the bundle has at least two beads in this tracker. It is additive:
	// self, descendants and total are the issue's own, as for an unbundled bead.
	Bundle *tokensBundle `json:"bundle,omitempty"`
}

// tokensBundle is the roll-up over every member of a bundle and their
// descendants (see collectBundleTokens). It is never folded into Descendants,
// which means the descendants of the one issue asked about.
type tokensBundle struct {
	Primary string `json:"primary"`
	// Members are the bundle's beads present in this tracker: the primary first,
	// then the rest by id; closed members included. A missing primary is not
	// listed.
	Members []string `json:"members"`
	tokenTotals
}

// tokenIssue is one issue's kind `tokens` comment source: its id and its
// comments in the bead's own order.
type tokenIssue struct {
	ID       string
	Comments []tokenComment
}

type tokenComment struct {
	Text      string
	CreatedAt time.Time
}

// tokenRecord is one decoded kind `tokens` comment.
type tokenRecord struct {
	issueID  string
	at       time.Time
	agentID  string // "" = an agent of its own, never deduplicated
	role     string
	tokens   int64
	known    bool // tokens is a whole number >= 0
	toolUses int
	minutes  float64
}

func newTokenTotals() tokenTotals {
	return tokenTotals{ByRole: map[string]tokenRoleTotals{}}
}

// add counts one agent's newest record.
func (t *tokenTotals) add(r tokenRecord) {
	addTokenRecord(&t.tokenRoleTotals, r)
	role := t.ByRole[r.role]
	addTokenRecord(&role, r)
	t.ByRole[r.role] = role
}

func addTokenRecord(t *tokenRoleTotals, r tokenRecord) {
	t.Agents++
	if r.known {
		t.Tokens += r.tokens
	} else {
		t.UnknownAgents++
	}
	t.ToolUses += r.toolUses
	t.Minutes += r.minutes
}

// finish rounds the summed minutes to 0.1, so float noise never reaches the output.
func (t *tokenTotals) finish() {
	t.Minutes = roundTenth(t.Minutes)
	for role, tot := range t.ByRole {
		tot.Minutes = roundTenth(tot.Minutes)
		t.ByRole[role] = tot
	}
}

func roundTenth(v float64) float64 { return math.Round(v*10) / 10 }

// parseTokenRecords decodes the kind `tokens` comments of issue, in comment
// order. A comment of another kind, or whose body is not a JSON object, is not
// a record.
func parseTokenRecords(issue tokenIssue) []tokenRecord {
	var out []tokenRecord
	for _, c := range issue.Comments {
		kind, body := splitCommentKind(c.Text)
		if kind != tokensKind {
			continue
		}
		var data map[string]json.RawMessage
		if json.Unmarshal([]byte(strings.TrimSpace(body)), &data) != nil || data == nil {
			continue
		}
		rec := tokenRecord{issueID: issue.ID, at: c.CreatedAt, role: tokensNoRole}
		var s string
		if json.Unmarshal(data["agent_id"], &s) == nil {
			rec.agentID = strings.TrimSpace(s)
		}
		if json.Unmarshal(data["agent_type"], &s) == nil && strings.TrimSpace(s) != "" {
			rec.role = strings.TrimSpace(s)
		}
		rec.tokens, rec.known = wholeJSONNumber(data["tokens"])
		if rec.known && rec.tokens < 0 {
			rec.tokens, rec.known = 0, false
		}
		if v, ok := jsonNumber(data["tool_uses"]); ok && v >= 0 {
			rec.toolUses = int(math.Round(v))
		}
		if v, ok := jsonNumber(data["minutes"]); ok && v >= 0 {
			rec.minutes = v
		}
		out = append(out, rec)
	}
	return out
}

// jsonNumber reads a JSON number; anything else (null, a string, an object, a
// missing field) is not one.
func jsonNumber(raw json.RawMessage) (float64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || (s[0] != '-' && (s[0] < '0' || s[0] > '9')) {
		return 0, false
	}
	var f float64
	if json.Unmarshal([]byte(s), &f) != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// wholeJSONNumber reads a JSON number that is a whole number (1500 and 1500.0
// both are; 12.5, null and "12" are not).
func wholeJSONNumber(raw json.RawMessage) (int64, bool) {
	if n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil {
		return n, true
	}
	f, ok := jsonNumber(raw)
	if !ok || f != math.Trunc(f) || math.Abs(f) >= 1<<62 {
		return 0, false
	}
	return int64(f), true
}

// rollupTokens applies the dedup rule to root and its descendants. issues[0]
// must be the root; the rest are its descendants in discovery order.
//
//  1. Only comments of kind tokens whose body is a JSON object count.
//  2. Records are grouped by agent_id; a record without one is an agent of its
//     own and is never deduplicated.
//  3. The newest record of a group counts: the highest created_at, and on a
//     tie the later one in the bead's comment order. Across beads a tie goes
//     to the later one in read order: the root is earliest, then its
//     descendants in breadth-first order, level by level.
//  4. An agent's tokens count when its newest record has a whole number >= 0.
//     Otherwise the agent is counted in unknown_agents and adds 0. tool_uses
//     and minutes are summed when they are numbers.
//  5. The records of the root and of every descendant are pooled, and step 2
//     runs over the whole pool. Each agent is then attributed to the issue that
//     holds its newest record: the root is "self", the others "descendants".
func rollupTokens(issues []tokenIssue) tokensReport {
	rep := tokensReport{
		Self:        newTokenTotals(),
		Descendants: tokenDescendantTotals{tokenTotals: newTokenTotals()},
		Total:       newTokenTotals(),
	}
	if len(issues) == 0 {
		return rep
	}
	root := issues[0].ID
	rep.IssueID = root
	rep.Descendants.Issues = len(issues) - 1

	var winners []tokenRecord
	byAgent := map[string]int{}
	for _, issue := range issues {
		for _, rec := range parseTokenRecords(issue) {
			if rec.agentID == "" {
				winners = append(winners, rec)
				continue
			}
			i, seen := byAgent[rec.agentID]
			switch {
			case !seen:
				byAgent[rec.agentID] = len(winners)
				winners = append(winners, rec)
			case !rec.at.Before(winners[i].at):
				winners[i] = rec
			}
		}
	}
	for _, rec := range winners {
		rep.Total.add(rec)
		if rec.issueID == root {
			rep.Self.add(rec)
		} else {
			rep.Descendants.tokenTotals.add(rec)
		}
	}
	rep.Self.finish()
	rep.Descendants.tokenTotals.finish()
	rep.Total.finish()
	return rep
}

// collectTokenIssues reads the root and every persistent descendant with their
// comments, the root first, then the descendants in breadth-first order. Wisps
// (ephemeral issues) are not walked, because ListRequest.IncludeEphemeral is
// left unset, so records on a wisp never roll up; closed descendants are
// included. Descendants are discovered one level at a time through
// ListRequest.ParentID (one level per call), with a visited set because the
// dotted-id arm of that filter also reaches grandchildren. Comment bodies are
// read one issue at a time with Get, as export does: the listing's comment
// hydration is not available over a remote reader.
func collectTokenIssues(ctx context.Context, rd issueops.Reader, rootID string) ([]tokenIssue, error) {
	return collectTokenTree(ctx, rd, rootID, map[string]bool{})
}

// collectTokenTree is collectTokenIssues with the visited set supplied by the
// caller, so that several roots can be walked into one pool without reading an
// issue twice: the root and everything it reaches are added to visited, and an
// issue already in it is skipped.
func collectTokenTree(ctx context.Context, rd issueops.Reader, rootID string, visited map[string]bool) ([]tokenIssue, error) {
	root, err := rd.Get(ctx, issueops.GetRequest{ID: rootID, IncludeComments: true, BriefDeps: true})
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, fmt.Errorf("%s not found", rootID)
	}
	issues := []tokenIssue{{ID: rootID, Comments: toTokenComments(root.Comments)}}
	visited[rootID] = true
	unlimited := 0
	for queue := []string{rootID}; len(queue) > 0; queue = queue[1:] {
		page, err := rd.List(ctx, issueops.ListRequest{
			ParentID: queue[0], AllFlag: true, IncludeGates: true, Limit: &unlimited,
		})
		if err != nil {
			return nil, fmt.Errorf("listing the children of %s: %w", queue[0], err)
		}
		if page.HasMore {
			return nil, fmt.Errorf("listing the children of %s: the listing was truncated", queue[0])
		}
		for _, item := range page.Items {
			if item == nil || item.Issue == nil || visited[item.ID] {
				continue
			}
			visited[item.ID] = true
			queue = append(queue, item.ID)
			child := tokenIssue{ID: item.ID}
			if item.CommentCount > 0 {
				d, err := rd.Get(ctx, issueops.GetRequest{ID: item.ID, IncludeComments: true, BriefDeps: true})
				if err != nil {
					return nil, fmt.Errorf("reading the comments of %s: %w", item.ID, err)
				}
				if d != nil {
					child.Comments = toTokenComments(d.Comments)
				}
			}
			issues = append(issues, child)
		}
	}
	return issues, nil
}

func toTokenComments(in []*types.Comment) []tokenComment {
	out := make([]tokenComment, 0, len(in))
	for _, c := range in {
		if c != nil {
			out = append(out, tokenComment{Text: c.Text, CreatedAt: c.CreatedAt})
		}
	}
	return out
}

// runCommentsTokens is `bd comments <id> --tokens`.
func runCommentsTokens(ctx context.Context, rawID string) error {
	id, err := resolveLabelTarget(ctx, rawID)
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	rd, err := openIssueReader()
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	issues, err := collectTokenIssues(ctx, rd, id)
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	rep := rollupTokens(issues)
	rep.Bundle, err = collectBundleTokens(ctx, rd, id)
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	if jsonOutput {
		return outputJSON(rep)
	}
	printTokensReport(rep)
	return nil
}

// printTokensReport renders the report as text: the total with its roles, then
// the share that sits in descendants.
func printTokensReport(rep tokensReport) {
	t := rep.Total
	fmt.Printf("%s  %s tokens · %s · %s agent-min\n", rep.IssueID, groupDigits(t.Tokens),
		countNoun(t.Agents, "agent"), strconv.FormatFloat(t.Minutes, 'f', -1, 64))
	roles := make([]string, 0, len(t.ByRole))
	width := 0
	for role := range t.ByRole {
		roles = append(roles, role)
		width = max(width, len(role))
	}
	sort.Slice(roles, func(i, j int) bool {
		a, b := t.ByRole[roles[i]], t.ByRole[roles[j]]
		if a.Tokens != b.Tokens {
			return a.Tokens > b.Tokens
		}
		return roles[i] < roles[j]
	})
	figWidth := len(groupDigits(t.Tokens))
	for _, role := range roles {
		r := t.ByRole[role]
		fmt.Printf("  %-*s  %*s  %s\n", width, role, figWidth, groupDigits(r.Tokens), countNoun(r.Agents, "agent"))
	}
	if t.UnknownAgents > 0 {
		fmt.Printf("  (%s without figures)\n", countNoun(t.UnknownAgents, "agent"))
	}
	if d := rep.Descendants; d.Issues > 0 {
		fmt.Printf("incl. %s: %s tokens · %s\n", countNoun(d.Issues, "descendant"), groupDigits(d.Tokens), countNoun(d.Agents, "agent"))
	}
	if b := rep.Bundle; b != nil {
		fmt.Printf("bundle %s (%s): %s tokens · %s\n", b.Primary, countNoun(len(b.Members), "bead"),
			groupDigits(b.Tokens), countNoun(b.Agents, "agent"))
	}
}

// collectBundleTokens is the bundle roll-up of `bd comments <id> --tokens`.
// When id carries metadata bundle=<primary> (see bundle.go) and the bundle has
// at least two beads in this tracker, it pools every member and each member's
// persistent descendants and applies the same dedup rule as rollupTokens: the
// newest record per agent_id counts once, whichever member holds it. It works
// from any member, not only the primary. The read order, which settles ties, is
// the primary, then the other members by id, each followed by its descendants in
// breadth-first order; an issue reached twice (a member that is also a
// descendant of another) is read once. It returns nil for a bead without the
// key, for a bundle of one, and for a wisp.
func collectBundleTokens(ctx context.Context, rd issueops.Reader, id string) (*tokensBundle, error) {
	details, err := rd.Get(ctx, issueops.GetRequest{ID: id, BriefDeps: true})
	if err != nil {
		return nil, err
	}
	if details == nil || details.Ephemeral || bundleKeyOf(&details.Issue) == "" {
		return nil, nil
	}
	view, err := readBundle(ctx, rd, &details.Issue)
	if err != nil {
		return nil, fmt.Errorf("reading the bundle of %s: %w", id, err)
	}
	if view == nil || len(view.Members) < 2 {
		return nil, nil
	}
	out := &tokensBundle{Primary: view.Primary, Members: make([]string, 0, len(view.Members))}
	visited := map[string]bool{}
	var pooled []tokenIssue
	for _, m := range view.Members {
		out.Members = append(out.Members, m.ID)
		if visited[m.ID] {
			continue
		}
		tree, err := collectTokenTree(ctx, rd, m.ID, visited)
		if err != nil {
			return nil, err
		}
		pooled = append(pooled, tree...)
	}
	out.tokenTotals = rollupTokens(pooled).Total
	return out, nil
}

func countNoun(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// groupDigits writes n with a comma between thousands (1234567 -> 1,234,567).
func groupDigits(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

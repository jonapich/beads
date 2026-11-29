package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/types"
)

// approvalToggle turns approval.required on or off for one test.
func approvalToggle(t *testing.T, on bool) {
	t.Helper()
	initConfigForTest(t)
	config.Set(cfgApprovalRequired, on)
}

func TestApprovalPatch(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := approvalPatch(approvalPending, "", now)
	if string(p.Metadata.Set[metaApproval]) != `"pending"` || string(p.Metadata.Set[metaApprovalAt]) != `"2026-01-02T03:04:05Z"` {
		t.Errorf("pending set = %v", p.Metadata.Set)
	}
	if _, ok := p.Metadata.Set[metaApprovalBy]; !ok {
		t.Errorf("pending set lacks %s: %v", metaApprovalBy, p.Metadata.Set)
	}
	if len(p.Labels.Add) != 1 || p.Labels.Add[0] != labelNeedsApproval || len(p.Labels.Remove) != 0 {
		t.Errorf("pending labels = %+v", p.Labels)
	}
	if strings.Join(p.Metadata.Unset, ",") != metaApprovalNote {
		t.Errorf("pending unset = %v", p.Metadata.Unset)
	}
	p = approvalPatch(approvalRejected, "not now", now)
	if string(p.Metadata.Set[metaApprovalNote]) != `"not now"` || len(p.Metadata.Unset) != 0 {
		t.Errorf("rejected set = %v unset = %v", p.Metadata.Set, p.Metadata.Unset)
	}
	if len(p.Labels.Remove) != 1 || p.Labels.Remove[0] != labelNeedsApproval || len(p.Labels.Add) != 0 {
		t.Errorf("rejected labels = %+v", p.Labels)
	}
	p = approvalPatch(approvalApproved, "", now)
	if len(p.Labels.Remove) != 1 || p.Labels.Remove[0] != labelNeedsApproval {
		t.Errorf("approved labels = %+v", p.Labels)
	}
}

func TestApprovalState(t *testing.T) {
	if got := approvalState(json.RawMessage(`{"approval":"pending","x":1}`)); got != approvalPending {
		t.Errorf("approvalState = %q", got)
	}
	if got := approvalState(nil); got != "" {
		t.Errorf("approvalState(nil) = %q", got)
	}
	if got := approvalState(json.RawMessage(`{"signoff":"pending"}`)); got != "" {
		t.Errorf("approvalState(signoff only) = %q", got)
	}
}

func TestMergeMetadataKeys(t *testing.T) {
	got, err := mergeMetadataKeys(json.RawMessage(`{"a":1,"approval":"old"}`), map[string]json.RawMessage{"approval": storageString("pending")})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":1,"approval":"pending"}` {
		t.Errorf("merged = %s", got)
	}
	for _, base := range []json.RawMessage{nil, json.RawMessage(""), json.RawMessage("null")} {
		got, err := mergeMetadataKeys(base, map[string]json.RawMessage{"k": storageString("v")})
		if err != nil || string(got) != `{"k":"v"}` {
			t.Errorf("merge into %q = %s, %v", base, got, err)
		}
	}
	if _, err := mergeMetadataKeys(json.RawMessage(`[1]`), nil); err == nil {
		t.Error("merging into a JSON array should fail")
	}
}

func TestStampApprovalOnCreateToggleOff(t *testing.T) {
	approvalToggle(t, false)
	labels, meta, err := stampApprovalOnCreate([]string{"a"}, nil, types.TypeTask, false, false)
	if err != nil || !slices.Equal(labels, []string{"a"}) || meta != nil {
		t.Errorf("toggle off changed the create: %v %s %v", labels, meta, err)
	}
	// --approved is ignored when the toggle is off: no metadata, no label.
	labels, meta, err = stampApprovalOnCreate([]string{"a"}, json.RawMessage(`{"k":1}`), types.TypeTask, false, true)
	if err != nil || !slices.Equal(labels, []string{"a"}) || string(meta) != `{"k":1}` {
		t.Errorf("--approved with the toggle off changed the create: %v %s %v", labels, meta, err)
	}
}

func TestStampApprovalOnCreateStartsPending(t *testing.T) {
	approvalToggle(t, true)
	labels, meta, err := stampApprovalOnCreate([]string{"a"}, json.RawMessage(`{"k":1}`), types.TypeTask, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(labels, []string{"a", labelNeedsApproval}) {
		t.Errorf("labels = %v", labels)
	}
	m := metadataMap(meta)
	if metadataString(m[metaApproval]) != approvalPending || m[metaApprovalAt] == nil || m[metaApprovalBy] == nil || string(m["k"]) != "1" {
		t.Errorf("metadata = %s", meta)
	}
	if _, ok := m[metaApprovalNote]; ok {
		t.Errorf("a pending stamp carries a note: %s", meta)
	}
	// Stamping twice does not duplicate the label.
	labels, _, _ = stampApprovalOnCreate(labels, meta, types.TypeTask, false, false)
	if len(labels) != 2 {
		t.Errorf("restamped labels = %v", labels)
	}
	// Every non-exempt type starts pending, an epic's children included: there
	// is no parent-approved shortcut.
	for _, ty := range []types.IssueType{types.TypeBug, types.TypeFeature, types.TypeEpic, types.TypeChore} {
		if l, _, _ := stampApprovalOnCreate(nil, nil, ty, false, false); !slices.Equal(l, []string{labelNeedsApproval}) {
			t.Errorf("type %s labels = %v", ty, l)
		}
	}
}

func TestStampApprovalOnCreateApproved(t *testing.T) {
	approvalToggle(t, true)
	labels, meta, err := stampApprovalOnCreate([]string{"a"}, nil, types.TypeTask, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(labels, []string{"a"}) {
		t.Errorf("--approved added a label: %v", labels)
	}
	m := metadataMap(meta)
	if metadataString(m[metaApproval]) != approvalApproved || metadataString(m[metaApprovalNote]) != "approved at create" || m[metaApprovalBy] == nil || m[metaApprovalAt] == nil {
		t.Errorf("metadata = %s", meta)
	}
}

func TestStampApprovalOnCreateExemptions(t *testing.T) {
	approvalToggle(t, true)
	cases := []struct {
		name      string
		labels    []string
		issueType types.IssueType
		ephemeral bool
	}{
		{"needs-decision label", []string{"needs-decision"}, types.TypeTask, false},
		{"needs-design label", []string{"x", "needs-design"}, types.TypeTask, false},
		{"wisp", nil, types.TypeTask, true},
		{"gate type", nil, types.TypeGate, false},
		{"molecule type", nil, types.TypeMolecule, false},
		{"agent infra type", nil, types.IssueType("agent"), false},
		{"message infra type", nil, types.IssueType("message"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, approved := range []bool{false, true} {
				labels, meta, err := stampApprovalOnCreate(c.labels, nil, c.issueType, c.ephemeral, approved)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(labels, c.labels) || meta != nil {
					t.Errorf("exempt create (approved=%t) was stamped: %v %s", approved, labels, meta)
				}
			}
		})
	}

	// awaiting_user.labels replaces the default pair, so the default label is no
	// longer an exemption and the configured one is.
	config.Set(cfgAwaitingUserLabels, []string{"parked"})
	if l, _, _ := stampApprovalOnCreate([]string{"parked"}, nil, types.TypeTask, false, false); !slices.Equal(l, []string{"parked"}) {
		t.Errorf("a configured awaiting_user label did not exempt: %v", l)
	}
	if l, _, _ := stampApprovalOnCreate([]string{"needs-decision"}, nil, types.TypeTask, false, false); !slices.Contains(l, labelNeedsApproval) {
		t.Errorf("a label outside the configured awaiting_user.labels exempted: %v", l)
	}
}

func TestApprovalClaimRefusal(t *testing.T) {
	if err := approvalClaimRefusal("bd-1", []string{"a"}); err != nil {
		t.Errorf("unlabelled bead refused: %v", err)
	}
	err := approvalClaimRefusal("bd-1", []string{"a", labelNeedsApproval})
	if err == nil {
		t.Fatal("pending bead was not refused")
	}
	want := "bd-1 awaits the user's approval (bd approval bd-1 --approve); it can't be claimed yet"
	if err.Error() != want {
		t.Errorf("refusal = %q, want %q", err.Error(), want)
	}
}

func TestFormatApprovalBlock(t *testing.T) {
	pending := &types.Issue{Metadata: json.RawMessage(`{"approval":"pending"}`)}
	if got := formatApprovalBlock(pending); !strings.Contains(got, "APPROVAL:") || !strings.Contains(got, "pending") {
		t.Errorf("pending block = %q", got)
	}
	rejected := &types.Issue{Metadata: json.RawMessage(`{"approval":"rejected","approval_note":"not now"}`)}
	if got := formatApprovalBlock(rejected); !strings.Contains(got, "rejected (not now)") {
		t.Errorf("rejected block = %q", got)
	}
	for _, meta := range []string{``, `{"approval":"approved"}`, `{"signoff":"pending"}`} {
		if got := formatApprovalBlock(&types.Issue{Metadata: json.RawMessage(meta)}); got != "" {
			t.Errorf("metadata %q rendered %q, want nothing", meta, got)
		}
	}
}

// The label is the gate: bd ready excludes it whether or not the toggle is on.
func TestReadyAlwaysExcludesNeedsApproval(t *testing.T) {
	for _, on := range []bool{false, true} {
		approvalToggle(t, on)
		got := runGatherReadyInput(t, newReadyFlagsCommand(t, "--exclude-label", "z"), nil)
		if got.err != nil {
			t.Fatalf("gatherReadyInput: %v", got.err)
		}
		if !slices.Contains(got.in.ExcludeLabels, labelNeedsApproval) || !slices.Contains(got.in.ExcludeLabels, "z") {
			t.Errorf("toggle=%t: ExcludeLabels = %v, want z and %s", on, got.in.ExcludeLabels, labelNeedsApproval)
		}
		if req := readyRoleRequest(got.in); !slices.Contains(req.ExcludeLabels, labelNeedsApproval) {
			t.Errorf("toggle=%t: the role request (ready --claim, the count) lacks the exclusion: %v", on, req.ExcludeLabels)
		}
	}
}

func TestGatherCreateInputStampsApproval(t *testing.T) {
	approvalToggle(t, true)

	in, err := gatherCreateInput(newCreateFlagsCommand(t, "--labels", "a", "--metadata", `{"k":1}`, "--allow-empty-description"), []string{"A title"})
	if err != nil {
		t.Fatalf("gatherCreateInput: %v", err)
	}
	if !slices.Equal(in.labels, []string{"a", labelNeedsApproval}) {
		t.Errorf("labels = %v", in.labels)
	}
	if m := metadataMap(in.metadata); metadataString(m[metaApproval]) != approvalPending || string(m["k"]) != "1" {
		t.Errorf("metadata = %s", in.metadata)
	}

	in, err = gatherCreateInput(newCreateFlagsCommand(t, "--approved", "--allow-empty-description"), []string{"A title"})
	if err != nil {
		t.Fatalf("gatherCreateInput --approved: %v", err)
	}
	if slices.Contains(in.labels, labelNeedsApproval) || metadataString(metadataMap(in.metadata)[metaApproval]) != approvalApproved {
		t.Errorf("--approved: labels %v, metadata %s", in.labels, in.metadata)
	}

	in, err = gatherCreateInput(newCreateFlagsCommand(t, "--labels", "needs-decision", "--allow-empty-description"), []string{"A title"})
	if err != nil {
		t.Fatalf("gatherCreateInput needs-decision: %v", err)
	}
	if slices.Contains(in.labels, labelNeedsApproval) || in.metadata != nil {
		t.Errorf("a needs-decision create was stamped: %v %s", in.labels, in.metadata)
	}

	in, err = gatherCreateInput(newCreateFlagsCommand(t, "--ephemeral", "--allow-empty-description"), []string{"A wisp"})
	if err != nil {
		t.Fatalf("gatherCreateInput --ephemeral: %v", err)
	}
	if slices.Contains(in.labels, labelNeedsApproval) || in.metadata != nil {
		t.Errorf("a wisp was stamped: %v %s", in.labels, in.metadata)
	}

	// --file stamps each template in the batch request, not the shared input.
	in, err = gatherCreateInput(newCreateFlagsCommand(t, "--file", "issues.md", "--approved"), nil)
	if err != nil {
		t.Fatalf("gatherCreateInput --file: %v", err)
	}
	if !in.approved || slices.Contains(in.labels, labelNeedsApproval) || in.metadata != nil {
		t.Errorf("--file input: approved %t, labels %v, metadata %s", in.approved, in.labels, in.metadata)
	}
}

func TestGatherCreateInputNoStampWhenToggleOff(t *testing.T) {
	approvalToggle(t, false)
	for _, args := range [][]string{{"--allow-empty-description"}, {"--approved", "--allow-empty-description"}} {
		in, err := gatherCreateInput(newCreateFlagsCommand(t, args...), []string{"A title"})
		if err != nil {
			t.Fatalf("gatherCreateInput %v: %v", args, err)
		}
		if len(in.labels) != 0 || in.metadata != nil {
			t.Errorf("%v with the toggle off: labels %v, metadata %s", args, in.labels, in.metadata)
		}
	}
}

// --approved is plan-wide on --graph (beads-c3r.5): it reaches the options every
// graph path materializes nodes with, on the proxied and the embedded route.
func TestCreateGraphAcceptsApproved(t *testing.T) {
	approvalToggle(t, true)
	cmd := newCreateFlagsCommand(t, "--graph", "plan.json", "--approved")
	in, err := gatherCreateInput(cmd, nil)
	if err != nil {
		t.Fatalf("--graph --approved: %v", err)
	}
	if !in.graphApplyOptions().Approved || !graphApplyOptionsFromFlags(cmd).Approved {
		t.Errorf("--approved did not reach the graph options: %+v / %+v", in.graphApplyOptions(), graphApplyOptionsFromFlags(cmd))
	}
	if graphApplyOptionsFromFlags(newCreateFlagsCommand(t, "--graph", "plan.json")).Approved {
		t.Error("a graph create without --approved carries Approved")
	}
}

func TestGraphApplyNodeIssueStampsApproval(t *testing.T) {
	approvalToggle(t, true)
	yes := true
	nodes := []GraphApplyNode{
		{Key: "plain", Title: "plain", Labels: []string{"a"}, Metadata: map[string]json.RawMessage{"k": json.RawMessage(`1`)}},
		{Key: "parked", Title: "parked", Labels: []string{"needs-decision"}},
		{Key: "gate", Title: "gate", Type: string(types.TypeGate)},
		{Key: "wisp", Title: "wisp", Ephemeral: &yes},
		{Key: "selfapproved", Title: "selfapproved", Metadata: map[string]json.RawMessage{metaApproval: json.RawMessage(`"approved"`)}},
	}
	issues := make(map[string]*types.Issue, len(nodes))
	for _, n := range nodes {
		issue, err := graphApplyNodeIssue(n, GraphApplyOptions{}, "actor", "")
		if err != nil {
			t.Fatalf("%s: %v", n.Key, err)
		}
		issues[n.Key] = issue
	}

	plain := issues["plain"]
	if !slices.Equal(plain.Labels, []string{"a", labelNeedsApproval}) || approvalState(plain.Metadata) != approvalPending || string(metadataMap(plain.Metadata)["k"]) != "1" {
		t.Errorf("plain node: labels %v, metadata %s", plain.Labels, plain.Metadata)
	}
	for _, key := range []string{"parked", "gate", "wisp"} {
		if slices.Contains(issues[key].Labels, labelNeedsApproval) || approvalState(issues[key].Metadata) != "" {
			t.Errorf("exempt node %s was stamped: labels %v, metadata %s", key, issues[key].Labels, issues[key].Metadata)
		}
	}
	// A plan cannot approve its own node by writing the metadata key.
	if got := issues["selfapproved"]; !slices.Contains(got.Labels, labelNeedsApproval) || approvalState(got.Metadata) != approvalPending {
		t.Errorf("a node carrying approval metadata skipped the gate: labels %v, metadata %s", got.Labels, got.Metadata)
	}

	// The plan-wide --approved records approval and adds no label; exempt nodes
	// stay untouched.
	approved, err := graphApplyNodeIssue(nodes[0], GraphApplyOptions{Approved: true}, "actor", "")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(approved.Labels, labelNeedsApproval) || approvalState(approved.Metadata) != approvalApproved {
		t.Errorf("--approved node: labels %v, metadata %s", approved.Labels, approved.Metadata)
	}
	parked, err := graphApplyNodeIssue(nodes[1], GraphApplyOptions{Approved: true}, "actor", "")
	if err != nil {
		t.Fatal(err)
	}
	if approvalState(parked.Metadata) != "" {
		t.Errorf("--approved stamped an exempt node: %s", parked.Metadata)
	}
}

func TestGraphApplyNodeIssueNoStampWhenToggleOff(t *testing.T) {
	approvalToggle(t, false)
	issue, err := graphApplyNodeIssue(GraphApplyNode{Key: "n", Title: "n", Labels: []string{"a"}}, GraphApplyOptions{Approved: true}, "actor", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(issue.Labels, []string{"a"}) || issue.Metadata != nil {
		t.Errorf("toggle off: labels %v, metadata %s", issue.Labels, issue.Metadata)
	}
}

func TestBuildGraphApplyBatchRequestStampsApproval(t *testing.T) {
	approvalToggle(t, true)
	plan := &GraphApplyPlan{Nodes: []GraphApplyNode{{Key: "a", Title: "a"}, {Key: "b", Title: "b", Labels: []string{"needs-design"}}}}
	req, err := buildGraphApplyBatchRequest(plan, GraphApplyOptions{}, "actor", "")
	if err != nil {
		t.Fatal(err)
	}
	a, b := req.Items[0].Create.Issue, req.Items[1].Create.Issue
	if !slices.Contains(a.Labels, labelNeedsApproval) || approvalState(a.Metadata) != approvalPending {
		t.Errorf("node a: labels %v, metadata %s", a.Labels, a.Metadata)
	}
	if slices.Contains(b.Labels, labelNeedsApproval) || approvalState(b.Metadata) != "" {
		t.Errorf("node b (needs-design) was stamped: labels %v, metadata %s", b.Labels, b.Metadata)
	}
}

func TestMarkdownBatchStampsApproval(t *testing.T) {
	approvalToggle(t, true)
	templates := []*IssueTemplate{
		{Title: "plain", IssueType: types.TypeTask, Labels: []string{"a"}},
		{Title: "parked", IssueType: types.TypeTask, Labels: []string{"needs-design"}},
		{Title: "infra", IssueType: types.TypeGate},
	}
	req, err := buildMarkdownBatchRequest(templates, createInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Items) != 3 {
		t.Fatalf("items = %d", len(req.Items))
	}
	plain, parked, infra := req.Items[0].Issue, req.Items[1].Issue, req.Items[2].Issue
	if !slices.Equal(plain.Labels, []string{"a", labelNeedsApproval}) || approvalState(plain.Metadata) != approvalPending {
		t.Errorf("plain template: labels %v, metadata %s", plain.Labels, plain.Metadata)
	}
	if slices.Contains(parked.Labels, labelNeedsApproval) || parked.Metadata != nil {
		t.Errorf("a needs-design template was stamped: %v %s", parked.Labels, parked.Metadata)
	}
	if slices.Contains(infra.Labels, labelNeedsApproval) || infra.Metadata != nil {
		t.Errorf("a gate template was stamped: %v %s", infra.Labels, infra.Metadata)
	}

	req, err = buildMarkdownBatchRequest(templates[:1], createInput{approved: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := req.Items[0].Issue; slices.Contains(got.Labels, labelNeedsApproval) || approvalState(got.Metadata) != approvalApproved {
		t.Errorf("--approved template: labels %v, metadata %s", got.Labels, got.Metadata)
	}
}

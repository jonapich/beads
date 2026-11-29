//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestEmbeddedApproval drives the approval gate end to end: stamping at create
// (bd create, bd q, --file) with the toggle on and off, each exemption,
// --approved, readiness, the claim refusal, bd approval (show, approve, reject,
// request, several ids, JSON shapes) and the list, show and prime surfaces.
func TestEmbeddedApproval(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "ap")

	run := func(args ...string) (string, string, error) {
		cmd := exec.Command(bd, args...)
		cmd.Dir = dir
		cmd.Env = bdEnv(dir)
		stdout, stderr, err := runCommandBuffers(t, cmd)
		return stdout.String(), stderr.String(), err
	}
	ok := func(args ...string) string {
		t.Helper()
		out, errOut, err := run(args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, out, errOut)
		}
		return out
	}
	fails := func(args ...string) string {
		t.Helper()
		out, errOut, err := run(args...)
		if err == nil {
			t.Fatalf("bd %s succeeded, want failure\nstdout:\n%s", strings.Join(args, " "), out)
		}
		return out + errOut
	}
	field := func(id, name string) string {
		t.Helper()
		out, _, err := run("show", id, "--field", name)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	state := func(id string) string { return field(id, "metadata.approval") }
	hasLabel := func(id string) bool { return strings.Contains(field(id, "labels"), "needs-approval") }
	jsonPart := func(s string) string {
		if i := strings.IndexAny(s, "[{"); i >= 0 {
			return s[i:]
		}
		return s
	}
	closeReason := func(id string) string {
		t.Helper()
		raw := jsonPart(ok("show", id, "--json"))
		var rows []struct {
			CloseReason string `json:"close_reason"`
		}
		if err := json.Unmarshal([]byte(raw), &rows); err != nil || len(rows) != 1 {
			t.Fatalf("show %s --json = %s (%v)", id, raw, err)
		}
		return rows[0].CloseReason
	}
	readyIDs := func(args ...string) []string {
		t.Helper()
		var rows []struct{ ID string }
		if err := json.Unmarshal([]byte(jsonPart(ok(append([]string{"ready", "--json"}, args...)...))), &rows); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	contains := func(ids []string, id string) bool {
		for _, v := range ids {
			if v == id {
				return true
			}
		}
		return false
	}
	listIDs := func(args ...string) []string {
		t.Helper()
		var rows []struct{ ID string }
		if err := json.Unmarshal([]byte(jsonPart(ok(append([]string{"list", "--json", "--flat"}, args...)...))), &rows); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}

	// Toggle unset: creates are unchanged, no label and no metadata.
	old := bdCreate(t, bd, dir, "Predates the toggle")
	if hasLabel(old.ID) || state(old.ID) != "" {
		t.Fatalf("toggle unset stamped %s: label %t, state %q", old.ID, hasLabel(old.ID), state(old.ID))
	}
	ok("config", "set", "approval.required", "false")
	off := bdCreate(t, bd, dir, "Toggle false")
	if hasLabel(off.ID) || state(off.ID) != "" {
		t.Fatalf("toggle false stamped %s", off.ID)
	}
	// --approved is ignored when the toggle is off.
	offApproved := bdCreate(t, bd, dir, "Toggle false approved", "--approved")
	if hasLabel(offApproved.ID) || state(offApproved.ID) != "" {
		t.Fatalf("--approved with the toggle off recorded state on %s: %q", offApproved.ID, state(offApproved.ID))
	}

	ok("config", "set", "approval.required", "true")

	// bd create and bd q stamp a non-exempt bead.
	a := bdCreate(t, bd, dir, "Pending via create", "--priority", "1")
	if state(a.ID) != "pending" || !hasLabel(a.ID) {
		t.Fatalf("create: state %q, label %t", state(a.ID), hasLabel(a.ID))
	}
	if field(a.ID, "metadata.approval_at") == "" || field(a.ID, "metadata.approval_by") == "" {
		t.Errorf("create lacks approval_at/approval_by")
	}
	q := strings.TrimSpace(ok("q", "Pending via q"))
	if state(q) != "pending" || !hasLabel(q) {
		t.Fatalf("q: state %q, label %t", state(q), hasLabel(q))
	}
	// A child of an approved epic starts pending too.
	epic := bdCreate(t, bd, dir, "Approved epic", "--type", "epic", "--approved")
	if state(epic.ID) != "approved" || hasLabel(epic.ID) || field(epic.ID, "metadata.approval_note") != "approved at create" {
		t.Fatalf("--approved: state %q, label %t, note %q", state(epic.ID), hasLabel(epic.ID), field(epic.ID, "metadata.approval_note"))
	}
	child := bdCreate(t, bd, dir, "Child of the approved epic", "--parent", epic.ID)
	if state(child.ID) != "pending" || !hasLabel(child.ID) {
		t.Fatalf("child of an approved epic: state %q, label %t", state(child.ID), hasLabel(child.ID))
	}
	qApproved := strings.TrimSpace(ok("q", "Approved via q", "--approved"))
	if state(qApproved) != "approved" || hasLabel(qApproved) {
		t.Fatalf("q --approved: state %q, label %t", state(qApproved), hasLabel(qApproved))
	}
	// --metadata of the caller survives the stamp.
	withMeta := bdCreate(t, bd, dir, "With metadata", "--metadata", `{"k":"v"}`)
	if state(withMeta.ID) != "pending" || field(withMeta.ID, "metadata.k") != "v" {
		t.Fatalf("metadata merge: state %q, k %q", state(withMeta.ID), field(withMeta.ID, "metadata.k"))
	}

	// Exemptions: awaiting_user labels, wisps.
	parked := bdCreate(t, bd, dir, "Parked for a decision", "--labels", "needs-decision")
	if hasLabel(parked.ID) || state(parked.ID) != "" {
		t.Errorf("needs-decision bead was stamped")
	}
	designed := bdCreate(t, bd, dir, "Parked for a mock", "--labels", "needs-design")
	if hasLabel(designed.ID) || state(designed.ID) != "" {
		t.Errorf("needs-design bead was stamped")
	}
	wisp := bdCreate(t, bd, dir, "A wisp", "--ephemeral")
	if hasLabel(wisp.ID) || state(wisp.ID) != "" {
		t.Errorf("a wisp was stamped")
	}

	// create --file stamps each template, not the exempt ones.
	md := dir + string(os.PathSeparator) + "batch.md"
	if err := os.WriteFile(md, []byte("## From file one\n\nbody\n\n### Labels\nneeds-decision\n\n## From file two\n\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok("create", "--file", md)
	var rows []struct{ ID, Title string }
	if err := json.Unmarshal([]byte(jsonPart(ok("list", "--json", "--flat", "--title-contains", "From file"))), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("list --title-contains: %v %v", rows, err)
	}
	for _, r := range rows {
		switch r.Title {
		case "From file one":
			if hasLabel(r.ID) || state(r.ID) != "" {
				t.Errorf("--file: the needs-decision template was stamped")
			}
		case "From file two":
			if state(r.ID) != "pending" || !hasLabel(r.ID) {
				t.Errorf("--file: the plain template: state %q, label %t", state(r.ID), hasLabel(r.ID))
			}
		}
	}

	// create --graph stamps each node, not the exempt ones; --approved covers the
	// whole plan.
	plan := dir + string(os.PathSeparator) + "plan.json"
	if err := os.WriteFile(plan, []byte(`{"nodes":[{"key":"g1","title":"Graph one"},{"key":"g2","title":"Graph two","labels":["needs-decision"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	graphIDs := func(args ...string) map[string]string {
		t.Helper()
		var res GraphApplyResult
		if err := json.Unmarshal([]byte(jsonPart(ok(append([]string{"create", "--graph", plan, "--json"}, args...)...))), &res); err != nil || len(res.IDs) != 2 {
			t.Fatalf("create --graph: %+v (%v)", res, err)
		}
		return res.IDs
	}
	g := graphIDs()
	if state(g["g1"]) != "pending" || !hasLabel(g["g1"]) {
		t.Errorf("--graph: the plain node: state %q, label %t", state(g["g1"]), hasLabel(g["g1"]))
	}
	if state(g["g2"]) != "" || hasLabel(g["g2"]) {
		t.Errorf("--graph: the needs-decision node was stamped")
	}
	ga := graphIDs("--approved")
	if state(ga["g1"]) != "approved" || hasLabel(ga["g1"]) || state(ga["g2"]) != "" {
		t.Errorf("--graph --approved: g1 state %q label %t, g2 state %q", state(ga["g1"]), hasLabel(ga["g1"]), state(ga["g2"]))
	}

	// bd todo add stamps like any create.
	todoOut := ok("todo", "add", "Pending todo", "--json")
	var todo struct{ ID string }
	if err := json.Unmarshal([]byte(jsonPart(todoOut)), &todo); err != nil || todo.ID == "" {
		t.Fatalf("todo add --json = %s (%v)", todoOut, err)
	}
	if state(todo.ID) != "pending" || !hasLabel(todo.ID) {
		t.Errorf("todo add: state %q, label %t", state(todo.ID), hasLabel(todo.ID))
	}
	if err := json.Unmarshal([]byte(jsonPart(ok("todo", "add", "Approved todo", "--approved", "--json"))), &todo); err != nil || todo.ID == "" {
		t.Fatal(err)
	}
	if state(todo.ID) != "approved" || hasLabel(todo.ID) {
		t.Errorf("todo add --approved: state %q, label %t", state(todo.ID), hasLabel(todo.ID))
	}

	// Readiness: pending beads never show, with the toggle on or off.
	for _, id := range []string{a.ID, q, child.ID} {
		if ids := readyIDs(); contains(ids, id) {
			t.Errorf("bd ready lists pending %s: %v", id, ids)
		}
	}
	if ids := readyIDs(); !contains(ids, old.ID) || !contains(ids, epic.ID) || !contains(ids, qApproved) {
		t.Errorf("bd ready dropped non-pending beads: %v", ids)
	}
	// ready --claim never claims a pending bead.
	claimed := ok("ready", "--claim", "--json")
	if strings.Contains(claimed, a.ID) || strings.Contains(claimed, q) || strings.Contains(claimed, child.ID) {
		t.Errorf("ready --claim returned a pending bead: %s", claimed)
	}
	if st := field(a.ID, "status"); st != "open" {
		t.Errorf("pending bead status after ready --claim = %q", st)
	}

	// update --claim refuses a pending bead and writes nothing; other edits pass.
	out := fails("update", a.ID, "--claim")
	if !strings.Contains(out, "awaits the user's approval (bd approval "+a.ID+" --approve); it can't be claimed yet") {
		t.Errorf("claim refusal = %s", out)
	}
	if st, as := field(a.ID, "status"), field(a.ID, "assignee"); st != "open" || as != "" {
		t.Errorf("refused claim wrote: status %q, assignee %q", st, as)
	}
	ok("update", a.ID, "--priority", "2")
	if got := field(a.ID, "priority"); got != "P2" {
		t.Errorf("a non-claim edit of a pending bead: priority %q", got)
	}

	// bd approval <id>: the state, text and JSON.
	if text := ok("approval", a.ID); !strings.Contains(text, "approval: pending") {
		t.Errorf("approval text = %s", text)
	}
	var view approvalView
	if err := json.Unmarshal([]byte(jsonPart(ok("approval", a.ID, "--json"))), &view); err != nil || view.Approval != "pending" || view.ID != a.ID || view.By == "" || view.At == "" {
		t.Errorf("approval --json = %+v (%v)", view, err)
	}
	if show := ok("show", a.ID); !strings.Contains(show, "APPROVAL: pending") {
		t.Errorf("show lacks the APPROVAL line:\n%s", show)
	}
	if ctx := ok("show", a.ID, "--context"); !strings.Contains(ctx, "## approval: pending") {
		t.Errorf("context lacks the approval:\n%s", ctx)
	}
	var bundle struct{ Approval string }
	if err := json.Unmarshal([]byte(jsonPart(ok("show", a.ID, "--context", "--json"))), &bundle); err != nil || bundle.Approval != "pending" {
		t.Errorf("show --context --json approval = %q (%v)", bundle.Approval, err)
	}
	fails("approval", a.ID, q) // no flag takes exactly one id
	if out := fails("approval", a.ID, "--approve", "--reject"); !strings.Contains(out, "only one of") {
		t.Errorf("two actions: %s", out)
	}

	// list --approval and prime.
	if ids := listIDs("--approval", "pending"); !contains(ids, a.ID) || !contains(ids, q) || contains(ids, epic.ID) || contains(ids, old.ID) {
		t.Errorf("list --approval pending = %v", ids)
	}
	if ids := listIDs("--approval", "approved"); !contains(ids, epic.ID) || contains(ids, a.ID) {
		t.Errorf("list --approval approved = %v", ids)
	}
	fails("list", "--approval", "bogus")
	prime := ok("prime")
	if !strings.Contains(prime, "bead(s) await the user's approval") || !strings.Contains(prime, "New beads start pending approval (needs-approval). Pass `--approved`") {
		t.Errorf("prime lacks the approval notes:\n%s", prime)
	}

	// Approve: label gone, state approved, claimable and ready.
	ok("approval", a.ID, "--approve", "--note", "go ahead")
	if state(a.ID) != "approved" || hasLabel(a.ID) || field(a.ID, "metadata.approval_note") != "go ahead" {
		t.Fatalf("approve: state %q, label %t, note %q", state(a.ID), hasLabel(a.ID), field(a.ID, "metadata.approval_note"))
	}
	if !contains(readyIDs(), a.ID) {
		t.Errorf("an approved bead is not ready")
	}
	ok("update", a.ID, "--claim")
	if field(a.ID, "status") != "in_progress" {
		t.Errorf("an approved bead could not be claimed")
	}

	// Several ids: one JSON object per id, in order; one failing id does not stop
	// the rest and the exit code is non-zero.
	var results []approvalResult
	if err := json.Unmarshal([]byte(jsonPart(ok("approval", q, child.ID, "--approve", "--json"))), &results); err != nil || len(results) != 2 {
		t.Fatalf("multi approve --json = %v (%v)", results, err)
	}
	if results[0].IssueID != q || results[0].Approval != "approved" || results[1].IssueID != child.ID || results[1].Approval != "approved" {
		t.Errorf("multi approve results = %+v", results)
	}
	mixed, _, err := run("approval", "ap-nosuchbead", withMeta.ID, "--approve", "--json")
	if err == nil {
		t.Errorf("a failing id must make the exit code non-zero")
	}
	results = nil
	if jerr := json.Unmarshal([]byte(jsonPart(mixed)), &results); jerr != nil || len(results) != 2 || results[0].Error == "" || results[1].Approval != "approved" {
		t.Errorf("mixed approve --json = %s (%v)", mixed, jerr)
	}
	if state(withMeta.ID) != "approved" {
		t.Errorf("the id after the failing one was not processed: %q", state(withMeta.ID))
	}

	// Reject closes the bead without tripping sign-off config; with and without a
	// reason. Reopening is the undo.
	ok("config", "set", "signoff.types", "task")
	r1 := bdCreate(t, bd, dir, "Reject with a reason")
	r2 := bdCreate(t, bd, dir, "Reject without a reason")
	if out := fails("close", bdCreate(t, bd, dir, "Needs a summary").ID); !strings.Contains(out, "sign-off summary") {
		t.Errorf("precondition: sign-off config should gate bd close: %s", out)
	}
	if err := json.Unmarshal([]byte(jsonPart(ok("approval", r1.ID, "--reject", "--note", "not now", "--json"))), &results); err != nil || len(results) != 1 || results[0].Approval != "rejected" || results[0].Note != "not now" {
		t.Fatalf("reject --json = %+v (%v)", results, err)
	}
	ok("approval", r2.ID, "--reject")
	for id, reason := range map[string]string{r1.ID: "Rejected: not now", r2.ID: "Rejected by the user"} {
		if field(id, "status") != "closed" || state(id) != "rejected" || hasLabel(id) {
			t.Errorf("reject %s: status %q, state %q, label %t", id, field(id, "status"), state(id), hasLabel(id))
		}
		if got := closeReason(id); got != reason {
			t.Errorf("reject %s: close reason %q, want %q", id, got, reason)
		}
		if field(id, "metadata.signoff") != "" {
			t.Errorf("reject %s tripped sign-off: %q", id, field(id, "metadata.signoff"))
		}
	}
	if show := ok("show", r1.ID); !strings.Contains(show, "APPROVAL: rejected (not now)") {
		t.Errorf("show lacks the rejection:\n%s", show)
	}
	if ids := listIDs("--approval", "rejected"); !contains(ids, r1.ID) || !contains(ids, r2.ID) {
		t.Errorf("list --approval rejected = %v", ids)
	}
	fails("approval", r1.ID, "--reject") // already closed
	ok("config", "unset", "signoff.types")

	// --request marks an open bead pending (one that predates the toggle) and
	// refuses a closed one.
	ok("approval", old.ID, "--request")
	if state(old.ID) != "pending" || !hasLabel(old.ID) || contains(readyIDs(), old.ID) {
		t.Errorf("request: state %q, label %t", state(old.ID), hasLabel(old.ID))
	}
	fails("approval", r1.ID, "--request")

	// bd signoff --dispute opens its follow-up without the stamp.
	s := bdCreate(t, bd, dir, "To dispute", "--approved")
	ok("comments", "add", s.ID, "--kind", "signoff", `{"what_changed":"x","calls_made":["y"]}`)
	ok("close", s.ID, "--signoff-needed")
	var disputed struct{ Followup string }
	if err := json.Unmarshal([]byte(jsonPart(ok("signoff", s.ID, "--dispute", "redo it", "--json"))), &disputed); err != nil || disputed.Followup == "" {
		t.Fatalf("dispute = %+v (%v)", disputed, err)
	}
	if hasLabel(disputed.Followup) || state(disputed.Followup) != "" {
		t.Errorf("the dispute follow-up was stamped: label %t, state %q", hasLabel(disputed.Followup), state(disputed.Followup))
	}

	// Toggle off again: new beads are unstamped, but the bead already pending
	// stays pending and out of ready until approved.
	ok("config", "set", "approval.required", "false")
	after := bdCreate(t, bd, dir, "After the toggle went off")
	if hasLabel(after.ID) || state(after.ID) != "" {
		t.Errorf("toggle off stamped %s", after.ID)
	}
	if contains(readyIDs(), old.ID) || state(old.ID) != "pending" {
		t.Errorf("turning the toggle off released a pending bead")
	}
	if prime := ok("prime"); strings.Contains(prime, "New beads start pending approval") || !strings.Contains(prime, "bead(s) await the user's approval") {
		t.Errorf("prime with the toggle off:\n%s", prime)
	}
}

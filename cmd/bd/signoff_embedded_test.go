//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEmbeddedSignoff drives post-close sign-off end to end: the close
// refusal, --signoff-file, approve, dispute with its follow-up, waive, the
// list filter and the show/context placement.
func TestEmbeddedSignoff(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "so")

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
	status := func(id string) string {
		t.Helper()
		return strings.TrimSpace(ok("show", id, "--field", "status"))
	}
	state := func(id string) string {
		t.Helper()
		out, _, err := run("show", id, "--field", "metadata.signoff")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	pendingIDs := func() []string {
		t.Helper()
		var rows []struct{ ID string }
		if err := json.Unmarshal([]byte(ok("list", "--signoff", "pending", "--json", "--flat")), &rows); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}

	summary := filepath.Join(t.TempDir(), "summary.json")
	if err := os.WriteFile(summary, []byte(`{"what_changed":"added stun","calls_made":["stun reuses stagger maths"],"removed_or_renamed":[],"where_to_see":"arena"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	a := bdCreate(t, bd, dir, "Stun mechanic", "--type", "feature", "--priority", "1")
	b := bdCreate(t, bd, dir, "Stagger mechanic", "--type", "feature")
	c := bdCreate(t, bd, dir, "Chore", "--type", "chore")

	// Config makes features need a summary: the close refuses without one.
	ok("config", "set", "signoff.types", "feature")
	if out := fails("close", a.ID); !strings.Contains(out, "sign-off summary") {
		t.Errorf("refusal should explain the missing summary: %s", out)
	}
	if status(a.ID) == "closed" {
		t.Fatal("refused close still closed the issue")
	}
	// A chore is not named by config and closes as usual.
	ok("close", c.ID)
	if state(c.ID) != "" {
		t.Errorf("chore got sign-off state %q", state(c.ID))
	}

	ok("close", a.ID, "--signoff-file", summary)
	if status(a.ID) != "closed" || state(a.ID) != "pending" {
		t.Fatalf("after --signoff-file: status %s, signoff %q", status(a.ID), state(a.ID))
	}
	if labels := ok("show", a.ID, "--field", "labels"); !strings.Contains(labels, "needs-signoff") {
		t.Errorf("pending issue lacks needs-signoff label: %q", labels)
	}
	if got := pendingIDs(); len(got) != 1 || got[0] != a.ID {
		t.Errorf("list --signoff pending = %v", got)
	}
	if prime := ok("prime"); !strings.Contains(prime, "1 closed issue(s) await the user's sign-off") {
		t.Errorf("prime lacks the pending sign-off count:\n%s", prime)
	}
	show := ok("show", a.ID)
	if i, j := strings.Index(show, "SIGN-OFF"), strings.Index(show, "DESCRIPTION"); i < 0 || j < 0 || i > j {
		t.Errorf("show should print SIGN-OFF before DESCRIPTION:\n%s", show)
	}
	if !strings.Contains(show, "stun reuses stagger maths") {
		t.Errorf("show lacks the summary:\n%s", show)
	}
	if ctx := ok("show", a.ID, "--context"); !strings.Contains(ctx, "## sign-off: pending") || !strings.Contains(ctx, "Calls made on your behalf") {
		t.Errorf("context lacks the sign-off:\n%s", ctx)
	}
	var view signoffView
	if err := json.Unmarshal([]byte(ok("signoff", a.ID, "--json")), &view); err != nil || view.Signoff != "pending" || len(view.Summary) == 0 {
		t.Errorf("signoff --json = %+v (%v)", view, err)
	}

	// Dispute: follow-up created, issue stays closed, label gone.
	var disputed struct{ Signoff, Followup string }
	if err := json.Unmarshal([]byte(ok("signoff", a.ID, "--dispute", "stun and stagger must share one formula", "--json")), &disputed); err != nil {
		t.Fatal(err)
	}
	// The dispute hands the sign-off to its follow-up at once (user's decision,
	// beads-761): the state is handed_off, no longer disputed.
	if disputed.Signoff != "handed_off" || disputed.Followup == "" {
		t.Fatalf("dispute = %+v", disputed)
	}
	if status(a.ID) != "closed" || state(a.ID) != "handed_off" {
		t.Errorf("after dispute: status %s, signoff %q", status(a.ID), state(a.ID))
	}
	if labels := ok("show", a.ID, "--field", "labels"); strings.Contains(labels, "needs-signoff") {
		t.Errorf("disputed issue kept needs-signoff: %q", labels)
	}
	if got := ok("show", disputed.Followup, "--field", "description"); !strings.Contains(got, "share one formula") {
		t.Errorf("follow-up description = %q", got)
	}
	if got := ok("show", disputed.Followup, "--field", "priority"); got != "P1\n" {
		t.Errorf("follow-up priority = %q, want P1", got)
	}
	if deps := ok("dep", "list", disputed.Followup, "--json"); !strings.Contains(deps, a.ID) || !strings.Contains(deps, "discovered-from") {
		t.Errorf("follow-up deps = %s", deps)
	}

	// Summary as an existing comment, then --signoff-needed, then approve.
	ok("comments", "add", b.ID, "--kind", "signoff", "--json-file", summary)
	ok("close", b.ID, "--signoff-needed")
	if state(b.ID) != "pending" {
		t.Errorf("--signoff-needed state = %q", state(b.ID))
	}
	ok("signoff", b.ID, "--approve")
	if state(b.ID) != "approved" || len(pendingIDs()) != 0 {
		t.Errorf("after approve: state %q, pending %v", state(b.ID), pendingIDs())
	}

	// Waive.
	d := bdCreate(t, bd, dir, "Tiny feature", "--type", "feature")
	fails("close", d.ID, "--no-signoff", "")
	ok("close", d.ID, "--no-signoff", "trivial rename")
	if state(d.ID) != "waived" {
		t.Errorf("waived state = %q", state(d.ID))
	}
}

// TestEmbeddedSignoffHandOff covers the dispute hand-off (beads-761): --dispute
// hands the source to its follow-up, approving a follow-up approves what was
// handed off to it (through a chain), and --hand-off records or re-points it.
func TestEmbeddedSignoffHandOff(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "ho")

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
	meta := func(id, key string) string {
		t.Helper()
		out, _, err := run("show", id, "--field", "metadata."+key)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	listIDs := func(stateName string) []string {
		t.Helper()
		var rows []struct{ ID string }
		if err := json.Unmarshal([]byte(ok("list", "--signoff", stateName, "--json", "--flat")), &rows); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	has := func(ids []string, id string) bool {
		for _, v := range ids {
			if v == id {
				return true
			}
		}
		return false
	}
	summary := filepath.Join(t.TempDir(), "summary.json")
	if err := os.WriteFile(summary, []byte(`{"what_changed":"x","calls_made":["y"],"removed_or_renamed":[],"where_to_see":"z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	closeWithSignoff := func(title string) string {
		t.Helper()
		issue := bdCreate(t, bd, dir, title, "--type", "task")
		ok("close", issue.ID, "--signoff-file", summary)
		return issue.ID
	}
	dispute := func(id, text string) string {
		t.Helper()
		var out struct {
			Signoff    string `json:"signoff"`
			Followup   string `json:"followup"`
			ResolvedBy string `json:"resolved_by"`
		}
		if err := json.Unmarshal([]byte(ok("signoff", id, "--dispute", text, "--json")), &out); err != nil {
			t.Fatal(err)
		}
		if out.Signoff != "handed_off" || out.Followup == "" || out.ResolvedBy != out.Followup {
			t.Fatalf("dispute = %+v", out)
		}
		return out.Followup
	}

	// Dispute hands off at once: not "disputed", listed as handed_off, linked.
	a := closeWithSignoff("Source")
	fu1 := dispute(a, "first reason")
	if got := meta(a, "signoff"); got != "handed_off" {
		t.Fatalf("source state = %q", got)
	}
	if got := meta(a, "signoff_resolved_by"); got != fu1 {
		t.Errorf("signoff_resolved_by = %q, want %q", got, fu1)
	}
	if got := meta(a, "signoff_followup"); got != fu1 {
		t.Errorf("signoff_followup = %q, want %q", got, fu1)
	}
	if has(listIDs("disputed"), a) || !has(listIDs("handed_off"), a) {
		t.Errorf("list: disputed %v, handed_off %v", listIDs("disputed"), listIDs("handed_off"))
	}
	if show := ok("show", a); !strings.Contains(show, "handed_off -> "+fu1) {
		t.Errorf("show lacks the hand-off:\n%s", show)
	}
	if got := ok("show", fu1, "--field", "description"); !strings.Contains(got, "--hand-off") {
		t.Errorf("follow-up description lacks the hand-off rule: %q", got)
	}
	if prime := ok("prime"); strings.Contains(prime, "nobody has taken") {
		t.Errorf("prime reports an untaken dispute for a handed-off one:\n%s", prime)
	}

	// A 2-step chain: the follow-up closes with a summary, is disputed in turn,
	// and approving the last follow-up approves both sources.
	// No config names sign-off here, yet the follow-up of a dispute must close
	// with one of its own, and --no-signoff is refused: only the user settles
	// their own dispute.
	if out := fails("close", fu1); !strings.Contains(out, "carries the disputed sign-off of "+a) {
		t.Errorf("plain close of the follow-up: %s", out)
	}
	if out := fails("close", fu1, "--no-signoff", "not needed"); !strings.Contains(out, "carries the disputed sign-off of "+a) {
		t.Errorf("--no-signoff on the follow-up: %s", out)
	}
	if got := strings.TrimSpace(ok("show", fu1, "--field", "status")); got == "closed" {
		t.Fatal("refused close still closed the follow-up")
	}
	ok("close", fu1, "--signoff-file", summary)
	if got := meta(fu1, "signoff"); got != "pending" {
		t.Errorf("follow-up after --signoff-file = %q, want pending", got)
	}
	fu2 := dispute(fu1, "second reason")
	if got := meta(fu1, "signoff"); got != "handed_off" || meta(fu1, "signoff_resolved_by") != fu2 {
		t.Errorf("fu1 = %q -> %q", got, meta(fu1, "signoff_resolved_by"))
	}
	if got := meta(a, "signoff_resolved_by"); got != fu1 {
		t.Errorf("a should still point at its follow-up: %q", got)
	}
	ok("close", fu2, "--signoff-file", summary)
	var approved struct {
		Signoff      string   `json:"signoff"`
		AlsoApproved []string `json:"also_approved"`
	}
	if err := json.Unmarshal([]byte(ok("signoff", fu2, "--approve", "--json")), &approved); err != nil {
		t.Fatal(err)
	}
	if approved.Signoff != "approved" || !has(approved.AlsoApproved, fu1) || !has(approved.AlsoApproved, a) {
		t.Errorf("approve = %+v, want fu1 and the source in also_approved", approved)
	}
	for _, id := range []string{fu2, fu1, a} {
		if got := meta(id, "signoff"); got != "approved" {
			t.Errorf("%s state after cascade = %q", id, got)
		}
	}
	if got := meta(a, "signoff_followup"); got != fu1 {
		t.Errorf("cascade dropped signoff_followup: %q", got)
	}
	if left := listIDs("handed_off"); len(left) != 0 {
		t.Errorf("handed_off after cascade = %v", left)
	}

	// Approving an unrelated bead cascades to nothing.
	lone := closeWithSignoff("Lone")
	otherSrc := closeWithSignoff("Other source")
	dispute(otherSrc, "reason")
	ok("signoff", lone, "--approve")
	if got := meta(otherSrc, "signoff"); got != "handed_off" {
		t.Errorf("unrelated approve touched %s: %q", otherSrc, got)
	}

	// --hand-off refusals.
	open := bdCreate(t, bd, dir, "Still open", "--type", "task").ID
	if out := fails("signoff", open, "--hand-off", lone); !strings.Contains(out, "closed") {
		t.Errorf("open source: %s", out)
	}
	pending := closeWithSignoff("Pending one")
	if out := fails("signoff", pending, "--hand-off", open); !strings.Contains(out, "only a disputed sign-off can be handed off") {
		t.Errorf("pending source: %s", out)
	}
	if out := fails("signoff", lone, "--hand-off", open); !strings.Contains(out, "only a disputed sign-off can be handed off") {
		t.Errorf("approved source: %s", out)
	}
	noState := bdCreate(t, bd, dir, "No state", "--type", "task").ID
	ok("close", noState)
	if out := fails("signoff", noState, "--hand-off", open); !strings.Contains(out, "only a disputed sign-off can be handed off") {
		t.Errorf("source without state: %s", out)
	}

	// Legacy data: a bead left "disputed" by an older bd or bv's fallback.
	legacy := bdCreate(t, bd, dir, "Legacy dispute", "--type", "task").ID
	ok("close", legacy)
	ok("update", legacy, "--set-metadata", "signoff=disputed")
	if out := fails("signoff", legacy, "--hand-off", legacy); !strings.Contains(out, "own dispute") {
		t.Errorf("resolver == source: %s", out)
	}
	if out := fails("signoff", legacy, "--hand-off", "ho-doesnotexist"); !strings.Contains(out, "hand-off target") {
		t.Error("unknown resolver should be refused")
	}
	if got := meta(legacy, "signoff"); got != "disputed" {
		t.Fatalf("refusals changed the legacy state to %q", got)
	}
	if prime := ok("prime"); !strings.Contains(prime, "disputed sign-off nobody has taken") {
		t.Errorf("prime lacks the untaken dispute line:\n%s", prime)
	}
	if !has(listIDs("disputed"), legacy) {
		t.Errorf("list --signoff disputed = %v, want %s", listIDs("disputed"), legacy)
	}

	// --hand-off records the link (once) and the state; re-pointing works.
	resolver := bdCreate(t, bd, dir, "Resolver", "--type", "task").ID
	ok("signoff", legacy, "--hand-off", resolver)
	ok("signoff", legacy, "--hand-off", resolver)
	if got := meta(legacy, "signoff"); got != "handed_off" || meta(legacy, "signoff_resolved_by") != resolver {
		t.Errorf("after hand-off: %q -> %q", got, meta(legacy, "signoff_resolved_by"))
	}
	// The second run is a no-op: one comment, not two.
	if n := strings.Count(ok("comments", legacy), "Sign-off handed off to "+resolver); n != 1 {
		t.Errorf("hand-off run twice left %d comments, want 1", n)
	}
	deps := ok("dep", "list", resolver, "--json")
	if !strings.Contains(deps, legacy) || strings.Count(deps, "discovered-from") != 1 {
		t.Errorf("resolver deps should hold one discovered-from edge to %s: %s", legacy, deps)
	}
	if prime := ok("prime"); strings.Contains(prime, "nobody has taken") {
		t.Errorf("prime still reports the dispute after the hand-off:\n%s", prime)
	}
	if has(listIDs("disputed"), legacy) {
		t.Errorf("handed-off bead still listed as disputed")
	}
	resolver2 := bdCreate(t, bd, dir, "Other resolver", "--type", "task").ID
	ok("signoff", legacy, "--hand-off", resolver2)
	if got := meta(legacy, "signoff_resolved_by"); got != resolver2 {
		t.Errorf("re-point = %q, want %q", got, resolver2)
	}
	// The re-pointed resolver (not the first) now carries the sign-off.
	ok("close", resolver2, "--signoff-file", summary)
	ok("signoff", resolver2, "--approve")
	if got := meta(legacy, "signoff"); got != "approved" {
		t.Errorf("legacy after approving its resolver = %q", got)
	}

	// A hand-off to a resolver the user already approved settles the source at
	// once: nothing would ever approve that resolver again.
	late := bdCreate(t, bd, dir, "Late dispute", "--type", "task").ID
	ok("close", late)
	ok("update", late, "--set-metadata", "signoff=disputed")
	var settled struct {
		Signoff    string `json:"signoff"`
		ResolvedBy string `json:"resolved_by"`
	}
	if err := json.Unmarshal([]byte(ok("signoff", late, "--hand-off", resolver2, "--json")), &settled); err != nil {
		t.Fatal(err)
	}
	if settled.Signoff != "approved" || settled.ResolvedBy != resolver2 || meta(late, "signoff") != "approved" {
		t.Errorf("hand-off to an approved resolver = %+v, state %q", settled, meta(late, "signoff"))
	}
	if left := listIDs("disputed"); has(left, late) {
		t.Errorf("settled bead still listed as disputed: %v", left)
	}

	// A cascade-approved bead keeps its signoff_resolved_by as a record. That
	// stale pointer is not a hand-off chain: p points back at src, yet src can
	// be handed off to p (which settles it, p being approved).
	src := closeWithSignoff("Source of a stale pointer")
	p := bdCreate(t, bd, dir, "Resolver with a record", "--type", "task").ID
	ok("close", p)
	ok("update", p, "--set-metadata", "signoff=disputed")
	ok("signoff", p, "--hand-off", src)
	ok("signoff", src, "--approve")
	if meta(p, "signoff") != "approved" || meta(p, "signoff_resolved_by") != src {
		t.Fatalf("setup: p = %q -> %q", meta(p, "signoff"), meta(p, "signoff_resolved_by"))
	}
	ok("update", src, "--set-metadata", "signoff=disputed")
	if out, errOut, err := run("signoff", src, "--hand-off", p); err != nil {
		t.Errorf("hand-off along a stale pointer refused as a loop: %v\n%s%s", err, out, errOut)
	} else if got := meta(src, "signoff"); got != "approved" {
		t.Errorf("src after hand-off to the approved p = %q", got)
	}
	// A real loop is still refused: b rides on a, so a cannot ride on b.
	a1 := bdCreate(t, bd, dir, "Loop a", "--type", "task").ID
	b1 := bdCreate(t, bd, dir, "Loop b", "--type", "task").ID
	for _, id := range []string{a1, b1} {
		ok("close", id)
		ok("update", id, "--set-metadata", "signoff=disputed")
	}
	ok("signoff", b1, "--hand-off", a1)
	if out := fails("signoff", a1, "--hand-off", b1); !strings.Contains(out, "would loop") {
		t.Errorf("a real loop: %s", out)
	}

	// With approval.required, a resolver still awaiting approval is refused: a
	// rejection in bv would close it, and bd close refuses that for a bead that
	// carries a sign-off. Once it is approved the hand-off goes through.
	waiting := closeWithSignoff("Source for an unapproved resolver")
	ok("update", waiting, "--set-metadata", "signoff=disputed")
	ok("config", "set", "approval.required", "true")
	unapproved := bdCreate(t, bd, dir, "Awaiting approval", "--type", "task").ID
	if got := meta(unapproved, "approval"); got != "pending" {
		t.Fatalf("precondition: approval = %q, want pending", got)
	}
	if out := fails("signoff", waiting, "--hand-off", unapproved); !strings.Contains(out, "awaiting your approval") || !strings.Contains(out, unapproved) {
		t.Errorf("hand-off to an unapproved resolver: %s", out)
	}
	if got := meta(waiting, "signoff"); got != "disputed" {
		t.Errorf("refused hand-off changed the source to %q", got)
	}
	ok("approval", unapproved, "--approve")
	ok("signoff", waiting, "--hand-off", unapproved)
	if got := meta(waiting, "signoff"); got != "handed_off" || meta(waiting, "signoff_resolved_by") != unapproved {
		t.Errorf("hand-off after approval: %q -> %q", got, meta(waiting, "signoff_resolved_by"))
	}
	ok("config", "set", "approval.required", "false")
}

// TestEmbeddedSignoffDisputePlacement covers where a dispute's follow-up lands
// (beads-lp0): under the nearest not-closed ancestor of the disputed bead,
// never reopening a closed one, with that ancestor's labels minus the ones that
// park a bead; a bead with no open ancestor gets a parentless follow-up.
func TestEmbeddedSignoffDisputePlacement(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "dp")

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
	status := func(id string) string {
		t.Helper()
		return strings.TrimSpace(ok("show", id, "--field", "status"))
	}
	summary := filepath.Join(t.TempDir(), "summary.json")
	if err := os.WriteFile(summary, []byte(`{"what_changed":"x","calls_made":["y"],"removed_or_renamed":[],"where_to_see":"z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dispute := func(id string) string {
		t.Helper()
		var out struct {
			Followup string `json:"followup"`
		}
		if err := json.Unmarshal([]byte(ok("signoff", id, "--dispute", "redo it", "--json")), &out); err != nil || out.Followup == "" {
			t.Fatalf("dispute of %s = %+v (%v)", id, out, err)
		}
		return out.Followup
	}
	depEdges := func(id string) string {
		t.Helper()
		return ok("dep", "list", id, "--json")
	}
	labelsOf := func(id string) string {
		t.Helper()
		return ok("show", id, "--field", "labels")
	}

	ok("config", "set", "ready.exclude_labels", "parked")

	// An open epic E with a closed child E.1: the dispute is a child of E, linked
	// discovered-from E.1, inherits gui but none of the parking labels, and shows
	// in bd ready --parent E.
	e := bdCreate(t, bd, dir, "Epic", "--type", "epic", "--labels", "gui,needs-decision,needs-approval,parked")
	e1 := bdCreate(t, bd, dir, "Child", "--type", "task", "--parent", e.ID)
	ok("close", e1.ID, "--signoff-file", summary)
	fu := dispute(e1.ID)
	if !strings.HasPrefix(fu, e.ID+".") {
		t.Fatalf("dispute id %q is not a child of %s", fu, e.ID)
	}
	if deps := depEdges(fu); !strings.Contains(deps, "parent-child") || !strings.Contains(deps, e.ID) || !strings.Contains(deps, "discovered-from") || !strings.Contains(deps, e1.ID) {
		t.Errorf("dispute deps = %s", deps)
	}
	if got := strings.Fields(strings.ReplaceAll(labelsOf(fu), ",", " ")); len(got) != 1 || got[0] != "gui" {
		t.Errorf("dispute labels = %q, want only gui", labelsOf(fu))
	}
	var ready []struct{ ID string }
	if err := json.Unmarshal([]byte(ok("ready", "--parent", e.ID, "--json")), &ready); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range ready {
		found = found || r.ID == fu
	}
	if !found {
		t.Errorf("bd ready --parent %s = %+v lacks the dispute %s", e.ID, ready, fu)
	}

	// A closed direct parent under an open epic: the dispute goes to the epic and
	// the closed parent stays closed.
	mid := bdCreate(t, bd, dir, "Mid", "--type", "task", "--parent", e.ID)
	leaf := bdCreate(t, bd, dir, "Leaf", "--type", "task", "--parent", mid.ID)
	ok("close", leaf.ID, "--signoff-file", summary)
	// mid holds a pending child, so closing it needs --force (beads-9y5).
	ok("close", mid.ID, "--force")
	fu2 := dispute(leaf.ID)
	if !strings.HasPrefix(fu2, e.ID+".") || strings.HasPrefix(fu2, mid.ID+".") {
		t.Errorf("dispute id %q should be a direct child of %s, not of the closed %s", fu2, e.ID, mid.ID)
	}
	if status(mid.ID) != "closed" {
		t.Errorf("closed parent %s is %s after the dispute, want closed", mid.ID, status(mid.ID))
	}

	// A whole chain closed: no parent, nothing reopened.
	e2 := bdCreate(t, bd, dir, "Done epic", "--type", "epic")
	c := bdCreate(t, bd, dir, "Done child", "--type", "task", "--parent", e2.ID)
	ok("close", c.ID, "--signoff-file", summary)
	// e2 holds a pending child, so closing it needs --force (beads-9y5).
	ok("close", e2.ID, "--force")
	fu3 := dispute(c.ID)
	if strings.Contains(fu3, ".") || strings.Contains(depEdges(fu3), "parent-child") {
		t.Errorf("dispute %q of a bead with only closed ancestors should have no parent: %s", fu3, depEdges(fu3))
	}
	if status(e2.ID) != "closed" || status(c.ID) != "closed" {
		t.Errorf("a closed ancestor was reopened: %s %s", status(e2.ID), status(c.ID))
	}

	// A parentless bead: unchanged, no parent.
	solo := bdCreate(t, bd, dir, "Solo", "--type", "task")
	ok("close", solo.ID, "--signoff-file", summary)
	fu4 := dispute(solo.ID)
	if strings.Contains(fu4, ".") || strings.Contains(depEdges(fu4), "parent-child") {
		t.Errorf("dispute %q of a parentless bead should have no parent: %s", fu4, depEdges(fu4))
	}
}

// TestEmbeddedSignoffCloseGate covers the close gate (beads-9y5): a parent does
// not close while a closed child's sign-off is pending or disputed, --force
// closes it with a warning, and settled children (approved, handed_off, waived,
// none) hold nothing. bd epic close-eligible skips a held epic.
func TestEmbeddedSignoffCloseGate(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "cg")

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
	status := func(id string) string {
		t.Helper()
		return strings.TrimSpace(ok("show", id, "--field", "status"))
	}
	summary := filepath.Join(t.TempDir(), "summary.json")
	if err := os.WriteFile(summary, []byte(`{"what_changed":"x","calls_made":["y"],"removed_or_renamed":[],"where_to_see":"z"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// epicWith makes an open epic with one child (a task) and settles that child
	// as setup says: closed, then given a sign-off state.
	epicWith := func(title string, setup func(child string)) (epic, child string) {
		t.Helper()
		epic = bdCreate(t, bd, dir, title, "--type", "epic").ID
		child = bdCreate(t, bd, dir, title+" child", "--type", "task", "--parent", epic).ID
		setup(child)
		if status(child) != "closed" {
			t.Fatalf("setup left %s %s, want closed", child, status(child))
		}
		return epic, child
	}
	pending := func(c string) { ok("close", c, "--signoff-file", summary) }

	// A pending child holds the epic: refused, the child is named, nothing closes.
	held, child := epicWith("Held epic", pending)
	out := fails("close", held)
	for _, want := range []string{"cannot close " + held, child + " pending", "await the user's sign-off", "--force"} {
		if !strings.Contains(out, want) {
			t.Errorf("refusal lacks %q:\n%s", want, out)
		}
	}
	if status(held) == "closed" {
		t.Fatal("refused close still closed the epic")
	}
	// A refused close with --signoff-file leaves no summary comment behind.
	fails("close", held, "--signoff-file", summary)
	if comments := ok("comments", held); strings.Contains(comments, "what_changed") {
		t.Errorf("a refused close left its --signoff-file summary on %s:\n%s", held, comments)
	}
	// The last-touched fallback is gated too (interactive-only; forced on here).
	ok("show", held)
	lastCmd := exec.Command(bd, "close")
	lastCmd.Dir = dir
	lastCmd.Env = append(bdEnv(dir), "BD_LAST_TOUCHED_FALLBACK=1")
	lastOut, lastErr, lastRunErr := runCommandBuffers(t, lastCmd)
	if lastRunErr == nil || !strings.Contains(lastOut.String()+lastErr.String(), "cannot close "+held) {
		t.Errorf("bd close with the last-touched fallback skipped the gate: %v\n%s%s", lastRunErr, lastOut.String(), lastErr.String())
	}
	if status(held) == "closed" {
		t.Fatal("last-touched close closed the held epic")
	}
	// --json keeps the refusal readable by an agent too.
	if out := fails("close", held, "--json"); !strings.Contains(out, child) {
		t.Errorf("--json refusal does not name the child:\n%s", out)
	}

	// --force closes it, with a warning naming the child on stderr.
	_, errOut, err := run("close", held, "--force")
	if err != nil {
		t.Fatalf("bd close --force: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, "warning: closing "+held) || !strings.Contains(errOut, child) || !strings.Contains(errOut, "awaiting sign-off") {
		t.Errorf("--force warning missing or incomplete:\n%s", errOut)
	}
	if status(held) != "closed" {
		t.Errorf("forced close left the epic %s", status(held))
	}
	// Closing it again changes nothing and is not refused.
	ok("close", held)

	// A disputed child (older or hand-written data) holds it too.
	disputedEpic, disputedChild := epicWith("Disputed epic", func(c string) {
		ok("close", c)
		ok("update", c, "--set-metadata", "signoff=disputed")
	})
	if out := fails("close", disputedEpic); !strings.Contains(out, disputedChild+" disputed") {
		t.Errorf("disputed child not named:\n%s", out)
	}

	// Settled children hold nothing.
	for name, setup := range map[string]func(string){
		"approved": func(c string) { pending(c); ok("signoff", c, "--approve") },
		"handed_off": func(c string) {
			ok("close", c)
			ok("update", c, "--set-metadata", "signoff=handed_off")
		},
		"waived":   func(c string) { ok("close", c, "--no-signoff", "chore") },
		"no state": func(c string) { ok("close", c) },
	} {
		e, _ := epicWith("Settled "+name, setup)
		if out, errOut, err := run("close", e); err != nil {
			t.Errorf("%s child held its epic: %v\n%s%s", name, err, out, errOut)
		}
		if status(e) != "closed" {
			t.Errorf("epic with a %s child is %s, want closed", name, status(e))
		}
	}

	// Any parent is gated, not only an epic: a task with a pending subtask.
	task := bdCreate(t, bd, dir, "Parent task", "--type", "task").ID
	sub := bdCreate(t, bd, dir, "Subtask", "--type", "task", "--parent", task).ID
	pending(sub)
	if out := fails("close", task); !strings.Contains(out, sub+" pending") {
		t.Errorf("task parent not held by its pending subtask:\n%s", out)
	}
	// Transitively: the epic above the held task stays open because the task is.
	top := bdCreate(t, bd, dir, "Top epic", "--type", "epic").ID
	mid := bdCreate(t, bd, dir, "Middle task", "--type", "task", "--parent", top).ID
	leaf := bdCreate(t, bd, dir, "Leaf", "--type", "task", "--parent", mid).ID
	pending(leaf)
	fails("close", mid)
	fails("close", top)

	// bd epic close-eligible: a held epic is skipped (dry-run and real), an
	// unheld one closes, and the skipped one is named on stderr.
	freeEpic, _ := epicWith("Free epic", func(c string) { pending(c); ok("signoff", c, "--approve") })
	heldEpic, _ := epicWith("Held eligible epic", pending)
	var eligible []struct {
		Epic struct{ ID string }
	}
	dry, dryErr, err := run("epic", "close-eligible", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("epic close-eligible --dry-run: %v\n%s", err, dryErr)
	}
	if err := json.Unmarshal([]byte(dry), &eligible); err != nil {
		t.Fatalf("dry-run output: %v\n%s", err, dry)
	}
	var ids []string
	for _, e := range eligible {
		ids = append(ids, e.Epic.ID)
	}
	if !strings.Contains(strings.Join(ids, " "), freeEpic) || strings.Contains(strings.Join(ids, " "), heldEpic) {
		t.Errorf("dry-run eligible = %v, want %s and not %s", ids, freeEpic, heldEpic)
	}
	if !strings.Contains(dryErr, "note: "+heldEpic+" stays open") {
		t.Errorf("dry-run stderr lacks the held-epic note:\n%s", dryErr)
	}
	if _, errOut, err := run("epic", "close-eligible"); err != nil {
		t.Fatalf("epic close-eligible: %v\n%s", err, errOut)
	}
	if status(freeEpic) != "closed" || status(heldEpic) == "closed" {
		t.Errorf("after close-eligible: free %s, held %s", status(freeEpic), status(heldEpic))
	}

	// Same command: with config making tasks need sign-off, closing a child and
	// its epic together would leave the child pending under a closed epic. The
	// whole command is refused and nothing closes.
	ok("config", "set", "signoff.types", "task")
	pe := bdCreate(t, bd, dir, "Same-command epic", "--type", "epic").ID
	pc := bdCreate(t, bd, dir, "Same-command child", "--type", "task", "--parent", pe).ID
	ok("comments", "add", pc, "--kind", "signoff", "--json-file", summary)
	out = fails("close", pc, pe)
	if !strings.Contains(out, "cannot close "+pe) || !strings.Contains(out, pc+" pending") {
		t.Errorf("same-command refusal:\n%s", out)
	}
	if status(pc) == "closed" || status(pe) == "closed" {
		t.Errorf("a refused same-command close closed %s=%s %s=%s", pc, status(pc), pe, status(pe))
	}
}

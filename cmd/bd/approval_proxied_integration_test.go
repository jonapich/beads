//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProxiedServerApproval checks that the approval gate answers the same on
// the proxied-server route as on the embedded one: stamping at create and bd q,
// readiness, the claim refusal and bd approval.
func TestProxiedServerApproval(t *testing.T) {
	requireSharedProxiedServer(t)
	t.Parallel()

	bd := buildEmbeddedBD(t)
	p := newSharedProxiedProject(t, bd, "pa")

	run := func(args ...string) (string, string, error) {
		t.Helper()
		return bdProxiedRunBuffers(t, bd, p.dir, args...)
	}
	ok := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := run(args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout, stderr)
		}
		return stdout
	}
	fails := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := run(args...)
		if err == nil {
			t.Fatalf("bd %s succeeded, want failure\nstdout:\n%s", strings.Join(args, " "), stdout)
		}
		return stdout + stderr
	}
	field := func(id, name string) string {
		t.Helper()
		out, _, err := run("show", id, "--field", name)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	jsonPart := func(s string) string {
		if i := strings.IndexAny(s, "[{"); i >= 0 {
			return s[i:]
		}
		return s
	}
	readyHas := func(id string) bool {
		t.Helper()
		var rows []struct{ ID string }
		if err := json.Unmarshal([]byte(jsonPart(ok("ready", "--json"))), &rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.ID == id {
				return true
			}
		}
		return false
	}

	before := bdProxiedCreate(t, bd, p.dir, "Predates the toggle")
	ok("config", "set", "approval.required", "true")

	a := bdProxiedCreate(t, bd, p.dir, "Pending via create")
	if got := field(a.ID, "metadata.approval"); got != "pending" || !strings.Contains(field(a.ID, "labels"), "needs-approval") {
		t.Fatalf("create: approval %q, labels %q", got, field(a.ID, "labels"))
	}
	q := strings.TrimSpace(ok("q", "Pending via q"))
	if got := field(q, "metadata.approval"); got != "pending" || !strings.Contains(field(q, "labels"), "needs-approval") {
		t.Fatalf("q: approval %q, labels %q", got, field(q, "labels"))
	}
	approved := bdProxiedCreate(t, bd, p.dir, "Approved at create", "--approved")
	if got := field(approved.ID, "metadata.approval"); got != "approved" || strings.Contains(field(approved.ID, "labels"), "needs-approval") {
		t.Fatalf("--approved: approval %q, labels %q", got, field(approved.ID, "labels"))
	}
	parked := bdProxiedCreate(t, bd, p.dir, "Parked", "--labels", "needs-decision")
	if got := field(parked.ID, "metadata.approval"); got != "" {
		t.Errorf("a needs-decision bead was stamped: %q", got)
	}

	// bd todo add and bd create --graph stamp like any other create.
	var todo struct{ ID string }
	if err := json.Unmarshal([]byte(jsonPart(ok("todo", "add", "Pending todo", "--json"))), &todo); err != nil || todo.ID == "" {
		t.Fatalf("todo add --json: %v", err)
	}
	if got := field(todo.ID, "metadata.approval"); got != "pending" || !strings.Contains(field(todo.ID, "labels"), "needs-approval") {
		t.Fatalf("todo add: approval %q, labels %q", got, field(todo.ID, "labels"))
	}
	plan := filepath.Join(p.dir, "plan.json")
	if err := os.WriteFile(plan, []byte(`{"nodes":[{"key":"g1","title":"Graph one"},{"key":"g2","title":"Graph two","labels":["needs-decision"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var graph GraphApplyResult
	if err := json.Unmarshal([]byte(jsonPart(ok("create", "--graph", plan, "--json"))), &graph); err != nil || len(graph.IDs) != 2 {
		t.Fatalf("create --graph --json: %+v (%v)", graph, err)
	}
	if got := field(graph.IDs["g1"], "metadata.approval"); got != "pending" || !strings.Contains(field(graph.IDs["g1"], "labels"), "needs-approval") {
		t.Fatalf("graph g1: approval %q, labels %q", got, field(graph.IDs["g1"], "labels"))
	}
	if got := field(graph.IDs["g2"], "metadata.approval"); got != "" {
		t.Errorf("a needs-decision graph node was stamped: %q", got)
	}
	var graphApproved GraphApplyResult
	if err := json.Unmarshal([]byte(jsonPart(ok("create", "--graph", plan, "--approved", "--json"))), &graphApproved); err != nil || len(graphApproved.IDs) != 2 {
		t.Fatalf("create --graph --approved --json: %+v (%v)", graphApproved, err)
	}
	if got := field(graphApproved.IDs["g1"], "metadata.approval"); got != "approved" || strings.Contains(field(graphApproved.IDs["g1"], "labels"), "needs-approval") {
		t.Errorf("graph --approved g1: approval %q", got)
	}

	if readyHas(a.ID) || readyHas(q) || !readyHas(before.ID) || !readyHas(approved.ID) {
		t.Errorf("ready: pending listed or approved missing")
	}
	if out := fails("update", a.ID, "--claim"); !strings.Contains(out, "awaits the user's approval (bd approval "+a.ID+" --approve)") {
		t.Errorf("claim refusal = %s", out)
	}
	if st := field(a.ID, "status"); st != "open" {
		t.Errorf("refused claim wrote: status %q", st)
	}
	if show := ok("show", a.ID); !strings.Contains(show, "APPROVAL: pending") {
		t.Errorf("show lacks the APPROVAL line:\n%s", show)
	}
	if out := ok("approval", a.ID); !strings.Contains(out, "approval: pending") {
		t.Errorf("approval = %s", out)
	}
	if prime := ok("prime"); !strings.Contains(prime, "bead(s) await the user's approval") {
		t.Errorf("prime lacks the pending count:\n%s", prime)
	}

	var results []approvalResult
	if err := json.Unmarshal([]byte(jsonPart(ok("approval", a.ID, q, "--approve", "--json"))), &results); err != nil || len(results) != 2 || results[0].Approval != "approved" || results[1].Approval != "approved" {
		t.Fatalf("approve --json = %+v (%v)", results, err)
	}
	if !readyHas(a.ID) {
		t.Errorf("an approved bead is not ready")
	}
	ok("update", a.ID, "--claim")

	r := bdProxiedCreate(t, bd, p.dir, "To reject")
	ok("approval", r.ID, "--reject", "--note", "not now")
	if field(r.ID, "status") != "closed" || field(r.ID, "metadata.approval") != "rejected" || field(r.ID, "metadata.approval_note") != "not now" {
		t.Errorf("reject: status %q, approval %q", field(r.ID, "status"), field(r.ID, "metadata.approval"))
	}
	ok("approval", before.ID, "--request")
	if field(before.ID, "metadata.approval") != "pending" || readyHas(before.ID) {
		t.Errorf("request: approval %q", field(before.ID, "metadata.approval"))
	}
}

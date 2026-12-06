//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestEmbeddedApprovalRevise drives bd approval --revise end to end: the note
// requirement, the metadata and label it writes, the kind user comment, the
// ready, claim and list gates, and the way back with --request and --approve.
func TestEmbeddedApprovalRevise(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "rv")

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
	ids := func(args ...string) []string {
		t.Helper()
		var rows []struct{ ID string }
		if err := json.Unmarshal([]byte(jsonPart(ok(args...))), &rows); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	contains := func(list []string, id string) bool {
		for _, v := range list {
			if v == id {
				return true
			}
		}
		return false
	}

	ok("config", "set", "approval.required", "true")
	a := bdCreate(t, bd, dir, "Sent back")
	if state(a.ID) != "pending" {
		t.Fatalf("precondition: state %q", state(a.ID))
	}

	// --revise needs --note, and takes no other verdict.
	if out := fails("approval", a.ID, "--revise"); !strings.Contains(out, "--revise needs --note") {
		t.Errorf("--revise without a note: %s", out)
	}
	fails("approval", a.ID, "--revise", "--approve", "--note", "x")
	if state(a.ID) != "pending" {
		t.Fatalf("a refused --revise changed the state to %q", state(a.ID))
	}

	// The verdict: metadata, label, and the note as a kind user comment.
	var results []approvalResult
	out := ok("--actor", "the-user", "approval", a.ID, "--revise", "--note", "split the API part", "--json")
	if err := json.Unmarshal([]byte(jsonPart(out)), &results); err != nil || len(results) != 1 ||
		results[0].Approval != "changes_requested" || results[0].Note != "split the API part" || results[0].Error != "" {
		t.Fatalf("revise --json = %+v (%v)", results, err)
	}
	if state(a.ID) != "changes_requested" || !hasLabel(a.ID) {
		t.Errorf("after revise: state %q, label %t", state(a.ID), hasLabel(a.ID))
	}
	if field(a.ID, "metadata.approval_note") != "split the API part" ||
		field(a.ID, "metadata.approval_by") != "the-user" || field(a.ID, "metadata.approval_at") == "" {
		t.Errorf("approval metadata: note %q by %q at %q", field(a.ID, "metadata.approval_note"),
			field(a.ID, "metadata.approval_by"), field(a.ID, "metadata.approval_at"))
	}
	var last kindedComment
	if err := json.Unmarshal([]byte(jsonPart(ok("comments", a.ID, "--kind", "user", "--last", "--json"))), &last); err != nil {
		t.Fatal(err)
	}
	if last.Kind != "user" || last.Author != "the-user" || strings.TrimSpace(string(last.Data)) != `"split the API part"` {
		t.Errorf("user comment = %+v", last)
	}
	if show := ok("show", a.ID); !strings.Contains(show, "APPROVAL: changes_requested (split the API part)") {
		t.Errorf("show lacks the verdict:\n%s", show)
	}
	if got := ok("approval", a.ID); !strings.Contains(got, "approval: changes_requested") {
		t.Errorf("approval show = %s", got)
	}

	// Out of bd ready; --claim refused with the new wording; list filter.
	if contains(ids("ready", "--json"), a.ID) {
		t.Errorf("bd ready lists a changes_requested bead")
	}
	if out := fails("update", a.ID, "--claim"); !strings.Contains(out, "has changes requested by the user") ||
		!strings.Contains(out, "bd approval "+a.ID+" --request") {
		t.Errorf("claim refusal = %s", out)
	}
	if got := ids("list", "--json", "--flat", "--approval", "changes_requested"); !contains(got, a.ID) {
		t.Errorf("list --approval changes_requested = %v", got)
	}
	if got := ids("list", "--json", "--flat", "--approval", "pending"); contains(got, a.ID) {
		t.Errorf("list --approval pending = %v lists the sent-back bead", got)
	}

	// prime counts it and says what to do.
	if prime := ok("prime"); !strings.Contains(prime, "**Approval changes:** 1 bead(s)") ||
		!strings.Contains(prime, "bd approval <id> --request") {
		t.Errorf("prime lacks the changes note:\n%s", prime)
	} else if strings.Contains(prime, "await the user's approval") {
		t.Errorf("prime counts the sent-back bead as pending:\n%s", prime)
	}

	// Another round is allowed; the agent's way back is --request.
	ok("approval", a.ID, "--revise", "--note", "and rename it")
	if field(a.ID, "metadata.approval_note") != "and rename it" {
		t.Errorf("second round note = %q", field(a.ID, "metadata.approval_note"))
	}
	ok("approval", a.ID, "--request")
	if state(a.ID) != "pending" || !hasLabel(a.ID) {
		t.Errorf("after --request: state %q, label %t", state(a.ID), hasLabel(a.ID))
	}
	if got := ids("list", "--json", "--flat", "--approval", "changes_requested"); contains(got, a.ID) {
		t.Errorf("list --approval changes_requested = %v still lists it", got)
	}

	// The user can approve straight from changes_requested.
	ok("approval", a.ID, "--revise", "--note", "once more")
	ok("approval", a.ID, "--approve")
	if state(a.ID) != "approved" || hasLabel(a.ID) || !contains(ids("ready", "--json"), a.ID) {
		t.Errorf("after --approve: state %q, label %t", state(a.ID), hasLabel(a.ID))
	}

	// A closed bead can't be sent back.
	c := bdCreate(t, bd, dir, "Closed one", "--approved")
	ok("close", c.ID)
	fails("approval", c.ID, "--revise", "--note", "too late")
}

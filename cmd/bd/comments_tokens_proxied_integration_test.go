//go:build cgo

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestProxiedServerCommentsTokens checks that `bd comments --tokens` answers
// the same on the proxied-server route as on the embedded one: the roll-up walks
// children through the unit-of-work reader and reads each comment list with Get,
// because the listing's comment hydration is not available there.
func TestProxiedServerCommentsTokens(t *testing.T) {
	requireSharedProxiedServer(t)
	t.Parallel()

	bd := buildEmbeddedBD(t)
	p := newSharedProxiedProject(t, bd, "ct")
	epic := bdProxiedCreate(t, bd, p.dir, "Epic", "--type", "epic")
	child := bdProxiedCreate(t, bd, p.dir, "Child", "--type", "task", "--parent", epic.ID)
	grand := bdProxiedCreate(t, bd, p.dir, "Grandchild", "--type", "task", "--parent", child.ID)

	ok := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, args...)
		if err != nil {
			t.Fatalf("bd %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout, stderr)
		}
		return stdout
	}

	ok("comments", "add", epic.ID, "--kind", "tokens", "--author", "tester", `{"agent_type":"advisor","agent_id":"v1","tokens":10,"tool_uses":1,"minutes":1}`)
	ok("comments", "add", child.ID, "--kind", "tokens", "--author", "tester", `{"agent_type":"coder","agent_id":"c1","tokens":100,"tool_uses":2,"minutes":2}`)
	ok("comments", "add", child.ID, "--kind", "tokens", "--author", "tester", `{"agent_type":"coder","agent_id":"c1","tokens":400,"tool_uses":3,"minutes":3}`)
	ok("comments", "add", grand.ID, "--kind", "tokens", "--author", "tester", `{"agent_type":"coder","agent_id":"c2","tokens":1000}`)

	out := ok("comments", epic.ID, "--tokens", "--json")
	var rep tokensReport
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &rep); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if rep.Self.Tokens != 10 || rep.Descendants.Issues != 2 || rep.Descendants.Tokens != 1400 || rep.Total.Tokens != 1410 {
		t.Errorf("report = self %d, descendants %d over %d issues, total %d", rep.Self.Tokens, rep.Descendants.Tokens, rep.Descendants.Issues, rep.Total.Tokens)
	}
	if rep.Total.ByRole["coder"].Agents != 2 || rep.Total.ByRole["advisor"].Agents != 1 {
		t.Errorf("by_role = %+v", rep.Total.ByRole)
	}

	if stdout, stderr, err := bdProxiedRunBuffers(t, bd, p.dir, "comments", epic.ID, "--tokens", "--kind", "tokens"); err == nil || !strings.Contains(stdout+stderr, "--tokens cannot be combined") {
		t.Errorf("--tokens with --kind: err %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
}

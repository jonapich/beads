//go:build cgo

package main

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestEmbeddedCommentsTokensBundle drives the bundle roll-up of
// `bd comments <id> --tokens`: a bundle of three (metadata bundle=<primary> on
// each), records on two of its members, read from a member that holds none.
func TestEmbeddedCommentsTokensBundle(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "bt")

	a := bdCreate(t, bd, dir, "Bundle primary", "--type", "task")
	b := bdCreate(t, bd, dir, "Bundle second", "--type", "task")
	c := bdCreate(t, bd, dir, "Bundle third", "--type", "task")
	d := bdCreate(t, bd, dir, "Not bundled", "--type", "task")
	solo := bdCreate(t, bd, dir, "Bundle of one", "--type", "task")

	bdUpdate(t, bd, dir, a.ID, b.ID, c.ID, "--set-metadata", "bundle="+a.ID)
	bdUpdate(t, bd, dir, solo.ID, "--set-metadata", "bundle="+solo.ID)

	post := func(id, body string) {
		t.Helper()
		bdRunOK(t, bd, dir, "comments", "add", id, "--kind", "tokens", "--author", "pong", body)
	}
	// The same agent reports on two members: the newest record counts, once.
	post(a.ID, `{"agent_type":"coder","agent_id":"ag1","tokens":100,"tool_uses":1,"minutes":1}`)
	post(c.ID, `{"agent_type":"coder","agent_id":"ag1","tokens":300,"tool_uses":3,"minutes":3}`)
	post(c.ID, `{"agent_type":"advisor","agent_id":"ag2","tokens":50,"tool_uses":2,"minutes":2}`)
	post(d.ID, `{"agent_type":"coder","agent_id":"ag3","tokens":9999}`)

	report := func(id string) (tokensReport, map[string]json.RawMessage) {
		t.Helper()
		out := bdRunOK(t, bd, dir, "comments", id, "--tokens", "--json")
		start := strings.Index(out, "{")
		if start < 0 {
			t.Fatalf("no JSON object in bd comments %s --tokens --json:\n%s", id, out)
		}
		var rep tokensReport
		if err := json.Unmarshal([]byte(out[start:]), &rep); err != nil {
			t.Fatalf("unmarshal report: %v\n%s", err, out)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out[start:]), &raw); err != nil {
			t.Fatal(err)
		}
		return rep, raw
	}

	t.Run("a non-primary member without records shows the bundle block", func(t *testing.T) {
		rep, _ := report(b.ID)
		if rep.Total.Agents != 0 || rep.Self.Agents != 0 || rep.Descendants.Issues != 0 {
			t.Errorf("the bead's own blocks must stay its own: self %+v total %+v", rep.Self.tokenRoleTotals, rep.Total.tokenRoleTotals)
		}
		bun := rep.Bundle
		if bun == nil {
			t.Fatal("no bundle block")
		}
		// Primary first, then the others by id (ids are generated, so sort them here).
		others := []string{b.ID, c.ID}
		sort.Strings(others)
		if want := append([]string{a.ID}, others...); bun.Primary != a.ID || !reflect.DeepEqual(bun.Members, want) {
			t.Errorf("primary %q members %v, want %v", bun.Primary, bun.Members, want)
		}
		if bun.Tokens != 350 || bun.Agents != 2 || bun.UnknownAgents != 0 || bun.ToolUses != 5 || bun.Minutes != 5 {
			t.Errorf("bundle totals = %+v", bun.tokenRoleTotals)
		}
		if bun.ByRole["coder"].Tokens != 300 || bun.ByRole["advisor"].Tokens != 50 {
			t.Errorf("by_role = %+v", bun.ByRole)
		}
	})

	t.Run("every member reads the same bundle block", func(t *testing.T) {
		_, fromPrimary := report(a.ID)
		_, fromThird := report(c.ID)
		_, fromSecond := report(b.ID)
		if string(fromPrimary["bundle"]) != string(fromSecond["bundle"]) || string(fromThird["bundle"]) != string(fromSecond["bundle"]) {
			t.Errorf("bundle blocks differ:\n%s\n%s\n%s", fromPrimary["bundle"], fromSecond["bundle"], fromThird["bundle"])
		}
		// A member's own total is still just its own tree: a sees only its ag1 record (100).
		rep, _ := report(a.ID)
		if rep.Total.Tokens != 100 || rep.Total.Agents != 1 {
			t.Errorf("primary total = %+v, want its own 100 tokens over 1 agent", rep.Total.tokenRoleTotals)
		}
	})

	t.Run("text output gets one extra line", func(t *testing.T) {
		text := bdRunOK(t, bd, dir, "comments", b.ID, "--tokens")
		want := "bundle " + a.ID + " (3 beads): 350 tokens · 2 agents"
		if !strings.Contains(text, want) {
			t.Errorf("text output lacks %q:\n%s", want, text)
		}
	})

	t.Run("an unbundled bead and a bundle of one are unchanged", func(t *testing.T) {
		for _, id := range []string{d.ID, solo.ID} {
			_, raw := report(id)
			if _, ok := raw["bundle"]; ok {
				t.Errorf("%s: --json must not carry a bundle key: %s", id, raw["bundle"])
			}
			if text := bdRunOK(t, bd, dir, "comments", id, "--tokens"); strings.Contains(text, "bundle ") {
				t.Errorf("%s: text output must not mention a bundle:\n%s", id, text)
			}
		}
	})

	t.Run("a closed member still counts", func(t *testing.T) {
		bdClose(t, bd, dir, c.ID)
		rep, _ := report(b.ID)
		if rep.Bundle == nil || rep.Bundle.Tokens != 350 {
			t.Errorf("bundle after closing %s = %+v", c.ID, rep.Bundle)
		}
	})
}

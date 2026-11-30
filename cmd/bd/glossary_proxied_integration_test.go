//go:build cgo

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func bdProxiedGlossary(t *testing.T, bd, dir string, args ...string) string {
	t.Helper()
	fullArgs := append([]string{"glossary"}, args...)
	stdout, stderr, err := bdProxiedRunBuffers(t, bd, dir, fullArgs...)
	if err != nil {
		t.Fatalf("bd glossary %s failed: %v\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), err, stdout, stderr)
	}
	return stdout
}

func bdProxiedGlossaryFail(t *testing.T, bd, dir string, args ...string) string {
	t.Helper()
	fullArgs := append([]string{"glossary"}, args...)
	stdout, stderr, err := bdProxiedRunBuffers(t, bd, dir, fullArgs...)
	if err == nil {
		t.Fatalf("expected bd glossary %s to fail; got stdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), stdout, stderr)
	}
	return stdout + stderr
}

// glossaryListJSON runs `bd glossary list --json` and decodes the array.
func glossaryListJSON(t *testing.T, bd, dir string) []glossaryEntry {
	t.Helper()
	out := bdProxiedGlossary(t, bd, dir, "list", "--json")
	s := strings.TrimSpace(out)
	start := strings.Index(s, "[")
	if start < 0 {
		t.Fatalf("no JSON array in glossary list output: %s", s)
	}
	var entries []glossaryEntry
	if err := json.Unmarshal([]byte(s[start:]), &entries); err != nil {
		t.Fatalf("glossary list --json did not parse: %v\n%s", err, s)
	}
	return entries
}

func TestProxiedServerGlossary(t *testing.T) {
	requireSharedProxiedServer(t)
	t.Parallel()
	bd := buildEmbeddedBD(t)

	t.Run("set_get_list_remove", func(t *testing.T) {
		t.Parallel()
		p := newSharedProxiedProject(t, bd, "pgl")

		if got := glossaryListJSON(t, bd, p.dir); len(got) != 0 {
			t.Fatalf("a fresh glossary must list as [], got %+v", got)
		}

		bdProxiedGlossary(t, bd, p.dir, "set", "Lifeline", "The lease that keeps a claim alive")
		bdProxiedGlossary(t, bd, p.dir, "set", "adr", "Architecture decision record")

		if out := bdProxiedGlossary(t, bd, p.dir, "get", "LIFELINE"); out != "The lease that keeps a claim alive\n" {
			t.Errorf("get = %q", out)
		}

		got := glossaryListJSON(t, bd, p.dir)
		if len(got) != 2 || got[0].Term != "adr" || got[1].Term != "Lifeline" {
			t.Fatalf("list = %+v, want adr then Lifeline", got)
		}

		bdProxiedGlossary(t, bd, p.dir, "remove", "ADR")
		if got := glossaryListJSON(t, bd, p.dir); len(got) != 1 || got[0].Term != "Lifeline" {
			t.Fatalf("list after remove = %+v", got)
		}
		if out := bdProxiedGlossaryFail(t, bd, p.dir, "remove", "adr"); !strings.Contains(out, `no glossary term "adr"`) {
			t.Errorf("remove of a missing term: %q", out)
		}
		if out := bdProxiedGlossaryFail(t, bd, p.dir, "get", "adr"); !strings.Contains(out, "adr (not in glossary)") {
			t.Errorf("get of a missing term: %q", out)
		}
	})

	t.Run("case_rename_keeps_one_entry", func(t *testing.T) {
		t.Parallel()
		p := newSharedProxiedProject(t, bd, "pglr")

		bdProxiedGlossary(t, bd, p.dir, "set", "Lifeline", "first")
		bdProxiedGlossary(t, bd, p.dir, "set", "lifeline", "second")

		got := glossaryListJSON(t, bd, p.dir)
		if len(got) != 1 || got[0].Term != "lifeline" || got[0].Definition != "second" {
			t.Fatalf("list = %+v, want the one renamed entry", got)
		}
	})

	t.Run("kv_reservation", func(t *testing.T) {
		t.Parallel()
		p := newSharedProxiedProject(t, bd, "pglk")

		out := bdProxiedKVFail(t, bd, p.dir, "set", "glossary.x", "1")
		if !strings.Contains(out, "bd glossary") {
			t.Errorf("kv set glossary.x must name bd glossary: %q", out)
		}
	})
}

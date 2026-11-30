package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeGlossaryTerm(t *testing.T) {
	ok := []struct{ in, want string }{
		{"Lifeline", "Lifeline"},
		{"  ADR  ", "ADR"},
		{"unit   of   work", "unit of work"},
		{"Node.js", "Node.js"},
		{"C++", "C++"},
		{"3D", "3D"},
		{"bateau-ivre", "bateau-ivre"},
		{"é", "é"},
		{strings.Repeat("é", 64), strings.Repeat("é", 64)},
	}
	for _, tc := range ok {
		got, err := normalizeGlossaryTerm(tc.in)
		if err != nil {
			t.Errorf("normalizeGlossaryTerm(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeGlossaryTerm(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	bad := map[string]string{
		"empty":            "",
		"whitespace only":  "   ",
		"newline inside":   "two\nlines",
		"tab inside":       "a\tb",
		"control char":     "a\x00b",
		"no letter/digit":  "+-*",
		"punctuation only": "...",
		"too long":         strings.Repeat("a", 65),
		"too long runes":   strings.Repeat("é", 65),
	}
	for name, in := range bad {
		if got, err := normalizeGlossaryTerm(in); err == nil {
			t.Errorf("%s: normalizeGlossaryTerm(%q) = %q, want an error", name, in, got)
		}
	}
}

func TestNormalizeGlossaryDefinition(t *testing.T) {
	got, err := normalizeGlossaryDefinition("  First line\n\nSecond.\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := "First line\n\nSecond."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := normalizeGlossaryDefinition(" \n\t "); err == nil {
		t.Error("whitespace-only definition: want an error")
	}
	if _, err := normalizeGlossaryDefinition(strings.Repeat("x", glossaryMaxDefinitionBytes)); err != nil {
		t.Errorf("a definition at the limit must pass: %v", err)
	}
	if _, err := normalizeGlossaryDefinition(strings.Repeat("x", glossaryMaxDefinitionBytes+1)); err == nil {
		t.Error("a definition over the limit: want an error")
	}
}

func TestGlossaryEntriesFromConfigSortsAndFilters(t *testing.T) {
	cfg := map[string]string{
		"kv.glossary.beta":      "b",
		"kv.glossary.Alpha":     "a",
		"kv.glossary.ADR":       "adr",
		"kv.glossary.adr-two":   "x",
		"kv.glossary.":          "empty term is skipped",
		"kv.memory.glossary.x":  "not a glossary row",
		"kv.mykey":              "not a glossary row",
		"issue_prefix":          "bd",
		"kv.glossary.Lifeline":  "l",
		"kv.glossary.lifeline2": "l2",
	}
	got := glossaryEntriesFromConfig(cfg)
	var terms []string
	for _, e := range got {
		terms = append(terms, e.Term)
	}
	want := []string{"ADR", "adr-two", "Alpha", "beta", "Lifeline", "lifeline2"}
	if !reflect.DeepEqual(terms, want) {
		t.Fatalf("terms = %v, want %v", terms, want)
	}

	// Equal when lowercased: upper case sorts before lower case.
	got = glossaryEntriesFromConfig(map[string]string{
		"kv.glossary.adr": "lower",
		"kv.glossary.ADR": "upper",
	})
	if len(got) != 2 || got[0].Term != "ADR" || got[1].Term != "adr" {
		t.Fatalf("tie-break order = %+v, want ADR then adr", got)
	}

	if got := glossaryEntriesFromConfig(nil); got == nil || len(got) != 0 {
		t.Fatalf("empty config must give a non-nil empty slice, got %#v", got)
	}
}

func TestGlossaryMatchesAndStaleKeys(t *testing.T) {
	entries := glossaryEntriesFromConfig(map[string]string{
		"kv.glossary.Lifeline": "x",
		"kv.glossary.LIFELINE": "y", // a merge can leave two spellings
		"kv.glossary.Other":    "z",
	})
	if got := glossaryMatches(entries, "lifeLine"); len(got) != 2 {
		t.Fatalf("matches = %+v, want both Lifeline spellings", got)
	}
	if got := glossaryMatches(entries, "missing"); len(got) != 0 {
		t.Fatalf("matches = %+v, want none", got)
	}

	// Setting "lifeline" replaces both other spellings; setting an existing
	// spelling keeps its own row and drops only the other.
	stale := glossaryStaleKeys(entries, "lifeline")
	if want := []string{"kv.glossary.LIFELINE", "kv.glossary.Lifeline"}; !reflect.DeepEqual(stale, want) {
		t.Fatalf("stale = %v, want %v", stale, want)
	}
	stale = glossaryStaleKeys(entries, "Lifeline")
	if want := []string{"kv.glossary.LIFELINE"}; !reflect.DeepEqual(stale, want) {
		t.Fatalf("stale = %v, want %v", stale, want)
	}
	if stale := glossaryStaleKeys(entries, "Brand new"); len(stale) != 0 {
		t.Fatalf("stale = %v, want none", stale)
	}
}

func TestGlossaryListLine(t *testing.T) {
	if got, want := glossaryListLine(glossaryEntry{Term: "ADR", Definition: "Architecture decision record\n\nMore detail."}), "ADR — Architecture decision record"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	long := glossaryListLine(glossaryEntry{Term: "Lifeline", Definition: strings.Repeat("word ", 40)})
	if n := len([]rune(long)); n > glossaryListColumns {
		t.Errorf("line is %d columns, want at most %d: %q", n, glossaryListColumns, long)
	}
	if !strings.HasSuffix(long, "…") {
		t.Errorf("a cut line must end with an ellipsis: %q", long)
	}
	// A line of exactly the limit is not cut.
	exact := "T — " + strings.Repeat("y", glossaryListColumns-len([]rune("T — ")))
	if got := glossaryListLine(glossaryEntry{Term: "T", Definition: strings.TrimPrefix(exact, "T — ")}); got != exact {
		t.Errorf("a line at the limit must pass unchanged: %q", got)
	}
}

func TestGlossaryJSONShapes(t *testing.T) {
	prev := jsonOutput
	jsonOutput = true
	t.Cleanup(func() { jsonOutput = prev })

	// list: an array, [] when empty (never null), sorted by the caller.
	out := captureStdout(t, func() error { return printGlossaryListResult(nil) })
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("empty list = %q, want []", out)
	}
	entries := glossaryEntriesFromConfig(map[string]string{
		"kv.glossary.beta":  "B def",
		"kv.glossary.Alpha": "A def",
	})
	out = captureStdout(t, func() error { return printGlossaryListResult(entries) })
	var list []map[string]string
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("list output is not a JSON array of objects: %v\n%s", err, out)
	}
	want := []map[string]string{
		{"term": "Alpha", "definition": "A def"},
		{"term": "beta", "definition": "B def"},
	}
	if !reflect.DeepEqual(list, want) {
		t.Errorf("list = %v, want %v", list, want)
	}

	// set: {term, definition}.
	out = captureStdout(t, func() error { return printGlossarySetResult("Lifeline", "def") })
	var set map[string]interface{}
	if err := json.Unmarshal([]byte(out), &set); err != nil {
		t.Fatal(err)
	}
	delete(set, "schema_version") // outputJSON stamps every JSON object with it
	if !reflect.DeepEqual(set, map[string]interface{}{"term": "Lifeline", "definition": "def"}) {
		t.Errorf("set = %v", set)
	}

	// get: {term, definition, found}; a miss prints found:false then exits silently.
	out = captureStdout(t, func() error {
		return printGlossaryGetResult("Lifeline", true, glossaryEntry{Term: "Lifeline", Definition: "def"})
	})
	var got map[string]interface{}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	delete(got, "schema_version")
	if !reflect.DeepEqual(got, map[string]interface{}{"term": "Lifeline", "definition": "def", "found": true}) {
		t.Errorf("get = %v", got)
	}
	out, err := captureStdoutWithError(t, func() error {
		return printGlossaryGetResult("nope", false, glossaryEntry{})
	})
	if err == nil {
		t.Error("a missing term must return the silent-exit error")
	}
	got = nil
	if jerr := json.Unmarshal([]byte(out), &got); jerr != nil {
		t.Fatal(jerr)
	}
	delete(got, "schema_version")
	if !reflect.DeepEqual(got, map[string]interface{}{"term": "nope", "definition": "", "found": false}) {
		t.Errorf("get miss = %v", got)
	}
}

func TestGlossaryHumanOutput(t *testing.T) {
	prev := jsonOutput
	jsonOutput = false
	t.Cleanup(func() { jsonOutput = prev })

	if out := captureStdout(t, func() error { return printGlossaryListResult(nil) }); strings.TrimSpace(out) != "No glossary terms" {
		t.Errorf("empty list = %q", out)
	}
	if out := captureStdout(t, func() error { return printGlossarySetResult("Lifeline", "def") }); strings.TrimSpace(out) != `Set glossary term "Lifeline"` {
		t.Errorf("set = %q", out)
	}
	if out := captureStdout(t, func() error {
		return printGlossaryGetResult("Lifeline", true, glossaryEntry{Term: "Lifeline", Definition: "multi\nline"})
	}); out != "multi\nline\n" {
		t.Errorf("get = %q", out)
	}
}

func TestValidateKVKeyReservesGlossary(t *testing.T) {
	err := validateKVKey("glossary.x")
	if err == nil {
		t.Fatal("kv key glossary.x must be refused")
	}
	if !strings.Contains(err.Error(), "bd glossary") {
		t.Errorf("error %q must name bd glossary", err)
	}
	if err := validateKVKey("glossaryish"); err != nil {
		t.Errorf("a key that merely starts with the letters must pass: %v", err)
	}
}

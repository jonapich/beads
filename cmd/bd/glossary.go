package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/steveyegge/beads/internal/metrics"
	"github.com/steveyegge/beads/internal/storage"
	"github.com/steveyegge/beads/internal/storage/kvkeys"
)

// The glossary is a set of project terms with Markdown definitions. Each term
// is one row in the synced config table under kv.glossary.<term as entered>, so
// it is Dolt-versioned and travels with dolt push/pull like a memory. This file
// is the mode-independent body; glossary_proxied_server.go is the proxied route.
//
// Terms are unique case-insensitively: the stored key keeps the spelling the
// user entered, and `set` removes any other spelling in the same command.

const (
	// glossaryConfigPrefix is the config-table key prefix every glossary row carries.
	glossaryConfigPrefix = kvkeys.GlossaryConfigKeyPrefix

	// glossaryMaxTermRunes bounds a term's length.
	glossaryMaxTermRunes = 64

	// glossaryMaxDefinitionBytes bounds a definition's size.
	glossaryMaxDefinitionBytes = 4000

	// glossaryListColumns is the width the human `list` output is cut at.
	glossaryListColumns = 80
)

// glossaryEntry is one glossary term. The JSON tags are the `--json` wire shape
// of `bd glossary list` (an array of these) that bv reads.
type glossaryEntry struct {
	Term       string `json:"term"`
	Definition string `json:"definition"`
}

// normalizeGlossaryTerm trims a term and collapses inner whitespace runs to one
// space. It rejects an empty term, one over 64 runes, one holding a control
// character (newline and tab included), and one with no letter or digit.
func normalizeGlossaryTerm(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("term cannot be empty")
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("term cannot contain control characters (newline, tab and the like)")
		}
	}
	term := strings.Join(strings.Fields(trimmed), " ")
	if n := utf8.RuneCountInString(term); n > glossaryMaxTermRunes {
		return "", fmt.Errorf("term is %d characters long; the limit is %d", n, glossaryMaxTermRunes)
	}
	hasWordChar := false
	for _, r := range term {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			hasWordChar = true
			break
		}
	}
	if !hasWordChar {
		return "", fmt.Errorf("term must contain at least one letter or digit")
	}
	return term, nil
}

// normalizeGlossaryDefinition trims a definition and enforces its limits.
func normalizeGlossaryDefinition(raw string) (string, error) {
	def := strings.TrimSpace(raw)
	if def == "" {
		return "", fmt.Errorf("definition cannot be empty")
	}
	if len(def) > glossaryMaxDefinitionBytes {
		return "", fmt.Errorf("definition is %d bytes long; the limit is %d", len(def), glossaryMaxDefinitionBytes)
	}
	return def, nil
}

// sortGlossaryEntries orders entries by lowercased term, then by term, so the
// output is stable across runs and across both routes.
func sortGlossaryEntries(entries []glossaryEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		li, lj := strings.ToLower(entries[i].Term), strings.ToLower(entries[j].Term)
		if li != lj {
			return li < lj
		}
		return entries[i].Term < entries[j].Term
	})
}

// glossaryEntriesFromConfig filters a config map down to the glossary rows,
// strips the prefix and returns the entries sorted. Never nil.
func glossaryEntriesFromConfig(cfg map[string]string) []glossaryEntry {
	entries := make([]glossaryEntry, 0, len(cfg))
	for k, v := range cfg {
		term, ok := strings.CutPrefix(k, glossaryConfigPrefix)
		if !ok || term == "" {
			continue
		}
		entries = append(entries, glossaryEntry{Term: term, Definition: v})
	}
	sortGlossaryEntries(entries)
	return entries
}

// glossaryMatches returns the entries whose term equals term case-insensitively.
func glossaryMatches(entries []glossaryEntry, term string) []glossaryEntry {
	var out []glossaryEntry
	for _, e := range entries {
		if strings.EqualFold(e.Term, term) {
			out = append(out, e)
		}
	}
	return out
}

// glossaryStaleKeys returns the full config keys of every stored spelling of
// term other than term itself: the rows a `set` replaces.
func glossaryStaleKeys(entries []glossaryEntry, term string) []string {
	var keys []string
	for _, e := range glossaryMatches(entries, term) {
		if e.Term != term {
			keys = append(keys, glossaryConfigPrefix+e.Term)
		}
	}
	return keys
}

// errGlossaryTermMissing is returned from a proxied unit of work that finds no
// term to remove, so the transaction rolls back and the caller can say so.
var errGlossaryTermMissing = errors.New("glossary term not found")

// glossaryGetJSON is the `bd glossary get --json` shape.
type glossaryGetJSON struct {
	Term       string `json:"term"`
	Definition string `json:"definition"`
	Found      bool   `json:"found"`
}

// printGlossarySetResult renders the `bd glossary set` output. Shared by both routes.
func printGlossarySetResult(term, definition string) error {
	if jsonOutput {
		return outputJSON(glossaryEntry{Term: term, Definition: definition})
	}
	fmt.Printf("Set glossary term %q\n", term)
	return nil
}

// printGlossaryGetResult renders the `bd glossary get` output, including the
// not-found contract of printKVGetResult: a message on stderr (human) or
// found:false on stdout (--json), then SilentExit.
func printGlossaryGetResult(term string, found bool, entry glossaryEntry) error {
	if jsonOutput {
		payload := glossaryGetJSON{Term: term, Found: found}
		if found {
			payload.Term, payload.Definition = entry.Term, entry.Definition
		}
		if jerr := outputJSON(payload); jerr != nil {
			return jerr
		}
		if !found {
			return SilentExit()
		}
		return nil
	}
	if !found {
		fmt.Fprintf(os.Stderr, "%s (not in glossary)\n", term)
		return SilentExit()
	}
	fmt.Println(entry.Definition)
	return nil
}

// glossaryListLine renders one human `list` line: the term, a dash and the first
// line of the definition, cut at glossaryListColumns columns.
func glossaryListLine(e glossaryEntry) string {
	first, _, _ := strings.Cut(e.Definition, "\n")
	line := e.Term + " — " + strings.TrimSpace(first)
	if utf8.RuneCountInString(line) <= glossaryListColumns {
		return line
	}
	runes := []rune(line)
	return strings.TrimRight(string(runes[:glossaryListColumns-1]), " ") + "…"
}

// printGlossaryListResult renders the `bd glossary list` output. --json is
// always an array, [] when empty, never null.
func printGlossaryListResult(entries []glossaryEntry) error {
	if entries == nil {
		entries = []glossaryEntry{}
	}
	if jsonOutput {
		return outputJSON(entries)
	}
	if len(entries) == 0 {
		fmt.Println("No glossary terms")
		return nil
	}
	for _, e := range entries {
		fmt.Println(glossaryListLine(e))
	}
	return nil
}

// printGlossaryRemoveResult renders the `bd glossary remove` success output.
func printGlossaryRemoveResult(term string) error {
	if jsonOutput {
		return outputJSON(map[string]interface{}{
			"term":    term,
			"deleted": true,
		})
	}
	fmt.Printf("Removed glossary term %q\n", term)
	return nil
}

// readGlossaryConfig is the direct-mode read behind every glossary verb: only
// the rows under the glossary prefix when the store offers the prefix fast
// path, the whole config table otherwise. glossaryEntriesFromConfig narrows the
// result either way, so the two arms differ only in cost.
func readGlossaryConfig(ctx context.Context, s storage.DoltStorage) (map[string]string, error) {
	if pr, ok := configPrefixReaderFor(s); ok {
		return pr.GetConfigByPrefix(ctx, glossaryConfigPrefix)
	}
	return s.GetAllConfig(ctx)
}

// commitGlossaryWrite is commitMemoryWrite for glossary rows: the Dolt commit on
// the direct SQL-server route takes only user kv.* config rows with it. It is a
// no-op on the embedded route (the auto-commit epilogue owns that) and on the
// proxied route (the role's unit of work committed).
func commitGlossaryWrite(ctx context.Context, st storage.DoltStorage, command string) error {
	if err := commitConfigTable(ctx, st, command, storage.DoltStorage.CommitConfigUserKVOnly); err != nil {
		return fmt.Errorf("committing glossary write: %w", err)
	}
	return nil
}

// readGlossaryDefinitionArg returns the definition argument, reading stdin when
// it is "-" so a multi-line Markdown definition can be piped in.
func readGlossaryDefinitionArg(cmd *cobra.Command, arg string) (string, error) {
	if arg != "-" {
		return arg, nil
	}
	b, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return "", fmt.Errorf("reading definition from stdin: %w", err)
	}
	return string(b), nil
}

var glossaryCmd = &cobra.Command{
	Use:     "glossary",
	GroupID: "setup",
	Short:   "Project glossary commands",
	Long: `Commands for the project glossary: terms with Markdown definitions.

Each term is stored in the synced config table (kv.glossary.<term>), so the
glossary travels with dolt push/pull. Terms are unique case-insensitively.

Enter terms in the singular; plurals match automatically.

Examples:
  bd glossary set Lifeline "The lease that keeps a claim alive"
  bd glossary get lifeline
  bd glossary list --json
  bd glossary remove Lifeline`,
}

var glossarySetCmd = &cobra.Command{
	Use:   "set <term> <definition>",
	Short: "Create or replace a glossary term",
	Long: `Create or replace a glossary term.

The definition is Markdown. A definition of "-" reads it from stdin, which is
how to enter several lines. Terms are unique case-insensitively: setting
"lifeline" when "Lifeline" exists replaces it and stores the new spelling.

Terms are trimmed, inner whitespace is collapsed, and a term holds at most 64
characters, at least one letter or digit, and no control characters. A
definition holds at most 4000 bytes. Enter terms in the singular; plurals
match automatically.

Examples:
  bd glossary set ADR "Architecture decision record"
  bd glossary set "Unit of work" "One transaction that commits atomically"
  printf 'First line\n\nMore detail' | bd glossary set Lifeline -`,
	Args:          cobra.ExactArgs(2),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		CheckReadonly("glossary set")

		evt := metrics.NewCommandEvent("glossary-set")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		term, err := normalizeGlossaryTerm(args[0])
		if err != nil {
			return HandleErrorRespectJSON("invalid term: %v", err)
		}
		rawDef, err := readGlossaryDefinitionArg(cmd, args[1])
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		definition, err := normalizeGlossaryDefinition(rawDef)
		if err != nil {
			return HandleErrorRespectJSON("invalid definition: %v", err)
		}

		if usesProxiedServer() {
			return runGlossarySetProxiedServer(rootCtx, term, definition)
		}
		if err := ensureDirectMode("glossary set requires direct database access"); err != nil {
			return HandleError("%v", err)
		}

		ctx := rootCtx
		cfg, err := readGlossaryConfig(ctx, store)
		if err != nil {
			return HandleErrorRespectJSON("reading glossary: %v", err)
		}
		// Remove the other spellings first: whatever the config table's key
		// collation is, the new spelling then lands on a clean slate.
		for _, key := range glossaryStaleKeys(glossaryEntriesFromConfig(cfg), term) {
			if err := store.DeleteConfig(ctx, key); err != nil {
				return HandleErrorRespectJSON("replacing glossary term: %v", err)
			}
		}
		if err := store.SetConfig(ctx, glossaryConfigPrefix+term, definition); err != nil {
			return HandleErrorRespectJSON("setting glossary term: %v", err)
		}
		noteDirectConfigWrite()
		// The term is stored by now, so a refused or failed Dolt commit is a
		// warning, as for bd remember.
		if err := commitGlossaryWrite(ctx, store, "glossary set"); err != nil {
			WarnError("%v", err)
		}

		return printGlossarySetResult(term, definition)
	},
}

var glossaryGetCmd = &cobra.Command{
	Use:   "get <term>",
	Short: "Print a glossary term's definition",
	Long: `Print the definition of a glossary term. The lookup is case-insensitive.

A missing term prints "<term> (not in glossary)" to stderr and exits 1.

Examples:
  bd glossary get lifeline
  bd glossary get ADR --json`,
	Args:          cobra.ExactArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		evt := metrics.NewCommandEvent("glossary-get")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		term, err := normalizeGlossaryTerm(args[0])
		if err != nil {
			return HandleErrorRespectJSON("invalid term: %v", err)
		}

		if usesProxiedServer() {
			return runGlossaryGetProxiedServer(rootCtx, term)
		}
		if err := ensureDirectMode("glossary get requires direct database access"); err != nil {
			return HandleError("%v", err)
		}

		cfg, err := readGlossaryConfig(rootCtx, store)
		if err != nil {
			return HandleErrorRespectJSON("reading glossary: %v", err)
		}
		matches := glossaryMatches(glossaryEntriesFromConfig(cfg), term)
		if len(matches) == 0 {
			return printGlossaryGetResult(term, false, glossaryEntry{})
		}
		return printGlossaryGetResult(term, true, matches[0])
	},
}

var glossaryListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all glossary terms",
	Long: `List all glossary terms, sorted case-insensitively.

The human output is one "term — first line of the definition" line per term,
cut at 80 columns. With --json the output is always an array of
{"term", "definition"} objects, [] when the glossary is empty.

Examples:
  bd glossary list
  bd glossary list --json`,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		evt := metrics.NewCommandEvent("glossary-list")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		if usesProxiedServer() {
			return runGlossaryListProxiedServer(rootCtx)
		}
		if err := ensureDirectMode("glossary list requires direct database access"); err != nil {
			return HandleError("%v", err)
		}

		cfg, err := readGlossaryConfig(rootCtx, store)
		if err != nil {
			return HandleErrorRespectJSON("listing glossary: %v", err)
		}
		return printGlossaryListResult(glossaryEntriesFromConfig(cfg))
	},
}

var glossaryRemoveCmd = &cobra.Command{
	Use:     "remove <term>",
	Aliases: []string{"rm", "delete"},
	Short:   "Remove a glossary term",
	Long: `Remove a glossary term. The lookup is case-insensitive.

A missing term exits 1 with: no glossary term "<term>".

Examples:
  bd glossary remove Lifeline
  bd glossary rm lifeline`,
	Args:          cobra.ExactArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		CheckReadonly("glossary remove")

		evt := metrics.NewCommandEvent("glossary-remove")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		term, err := normalizeGlossaryTerm(args[0])
		if err != nil {
			return HandleErrorRespectJSON("invalid term: %v", err)
		}

		if usesProxiedServer() {
			return runGlossaryRemoveProxiedServer(rootCtx, term)
		}
		if err := ensureDirectMode("glossary remove requires direct database access"); err != nil {
			return HandleError("%v", err)
		}

		ctx := rootCtx
		cfg, err := readGlossaryConfig(ctx, store)
		if err != nil {
			return HandleErrorRespectJSON("reading glossary: %v", err)
		}
		matches := glossaryMatches(glossaryEntriesFromConfig(cfg), term)
		if len(matches) == 0 {
			return HandleErrorRespectJSON("no glossary term %q", term)
		}
		for _, m := range matches {
			if err := store.DeleteConfig(ctx, glossaryConfigPrefix+m.Term); err != nil {
				return HandleErrorRespectJSON("removing glossary term: %v", err)
			}
		}
		noteDirectConfigWrite()
		if err := commitGlossaryWrite(ctx, store, "glossary remove"); err != nil {
			WarnError("%v", err)
		}

		return printGlossaryRemoveResult(matches[0].Term)
	},
}

func init() {
	glossaryCmd.AddCommand(glossarySetCmd)
	glossaryCmd.AddCommand(glossaryGetCmd)
	glossaryCmd.AddCommand(glossaryListCmd)
	glossaryCmd.AddCommand(glossaryRemoveCmd)
	rootCmd.AddCommand(glossaryCmd)
}

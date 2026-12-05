package main

// choices.go: how a question bead declares its answers.
//
// A bead that waits on the user (a needs-decision label) says how it is
// answered, so a viewer never has to guess the options from prose:
//
//	bd create "Mask or no mask?" --label needs-decision \
//	    --choice "Keep the mask" --choice "Drop it" --recommended a
//	bd create "Which name?" --label needs-decision --free-text
//	bd update <id> --choice "Keep" --choice "Drop"     replaces the choices
//	bd update <id> --clear-choices
//
// Two issue-metadata keys carry it (no schema column, see agent_surface.go):
//
//	choices     [{"key":"a","text":"Keep the mask","recommended":true},
//	             {"key":"b","text":"Drop it"}]   2 to 8 entries, keys a..h in order
//	free_text   true: the answer is prose, there are no buttons to offer
//
// The two are mutually exclusive: writing one drops the other. A bead carrying
// one of config choices.labels (default needs-decision) with neither draws a
// warning at bd create and bd update, a refusal when choices.on-missing is
// error, and a line in bd lint.

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/ui"
)

const (
	metaChoices  = "choices"
	metaFreeText = "free_text"

	// opSetMetadataRaw is a CLI-local key of bd update's field map: metadata
	// values that are already JSON (a map[string]json.RawMessage), merged into
	// the patch's Set. --set-metadata cannot carry an array: its values are typed
	// from their spelling, so a choice written 42 would become a number.
	opSetMetadataRaw = "_set_metadata_raw"

	minChoices = 2
	maxChoices = 8

	// lintChoicesHeading is the entry bd lint adds to a question's Missing list.
	lintChoicesHeading = "Choices (--choice or --free-text)"
)

// Config keys (yaml-only, see config.YamlOnlyKeys).
const (
	cfgChoicesOnMissing = "choices.on-missing" // warn (default) | error | none
	cfgChoicesLabels    = "choices.labels"     // labels that must declare their answers
)

// defaultChoicesLabels: only needs-decision is a choice between options. The
// other awaiting-user labels answer from a mock, a capture or a build.
var defaultChoicesLabels = []string{"needs-decision"}

// issueChoice is one entry of the choices metadata array; its JSON shape is the
// one bv's agent desk reads.
type issueChoice struct {
	Key         string `json:"key"`
	Text        string `json:"text"`
	Recommended bool   `json:"recommended,omitempty"`
}

// registerChoiceFlags adds --choice, --recommended and --free-text to a command,
// and --clear-choices when clearable (bd update).
func registerChoiceFlags(cmd *cobra.Command, clearable bool) {
	cmd.Flags().StringArray("choice", nil, "Offer an answer to a question bead (repeatable, 2-8; stored as metadata choices; bv shows one button each)")
	cmd.Flags().String("recommended", "", "Mark one --choice as the recommended default: its letter (a-h, in --choice order) or 1-based number; needs --choice in the same command")
	cmd.Flags().Bool("free-text", false, "Say the question is answered in prose, not by picking a choice (stored as metadata free_text); cannot combine with --choice")
	if clearable {
		cmd.Flags().Bool("clear-choices", false, "Remove the choices or the free-text mark (unsets metadata choices and free_text); cannot combine with --choice, --recommended or --free-text")
	}
}

// choiceKey is the key of the i-th choice: a, b, c...
func choiceKey(i int) string { return string(rune('a' + i)) }

// parseRecommended resolves --recommended (a letter or a 1-based number) to the
// index of a choice among n.
func parseRecommended(raw string, n int) (int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0, fmt.Errorf("--recommended is empty: give a letter (a-%s) or a number (1-%d)", choiceKey(n-1), n)
	}
	idx := -1
	if num, err := strconv.Atoi(s); err == nil {
		idx = num - 1
	} else if len(s) == 1 && s[0] >= 'a' && s[0] <= 'z' {
		idx = int(s[0] - 'a')
	}
	if idx < 0 || idx >= n {
		return 0, fmt.Errorf("--recommended %q names no choice: give a letter (a-%s) or a number (1-%d)", raw, choiceKey(n-1), n)
	}
	return idx, nil
}

// choiceFlagEdits reads --choice, --recommended, --free-text and --clear-choices
// of a command. set holds metadata values that are already JSON, unset the
// metadata keys to drop, touched whether any of the flags was given. Writing
// choices drops free_text and writing free_text drops choices.
func choiceFlagEdits(cmd *cobra.Command) (set map[string]json.RawMessage, unset []string, touched bool, err error) {
	choiceFlags, _ := cmd.Flags().GetStringArray("choice")
	haveChoices := cmd.Flags().Changed("choice")
	haveRecommended := cmd.Flags().Changed("recommended")
	freeText, _ := cmd.Flags().GetBool("free-text")
	clearChoices := false
	if cmd.Flags().Lookup("clear-choices") != nil {
		clearChoices, _ = cmd.Flags().GetBool("clear-choices")
	}
	if !haveChoices && !haveRecommended && !freeText && !clearChoices {
		return nil, nil, false, nil
	}
	if clearChoices {
		if haveChoices || haveRecommended || freeText {
			return nil, nil, false, fmt.Errorf("--clear-choices cannot be combined with --choice, --recommended or --free-text")
		}
		return nil, []string{metaChoices, metaFreeText}, true, nil
	}
	if freeText {
		if haveChoices || haveRecommended {
			return nil, nil, false, fmt.Errorf("--free-text cannot be combined with --choice or --recommended")
		}
		return map[string]json.RawMessage{metaFreeText: json.RawMessage("true")}, []string{metaChoices}, true, nil
	}
	if !haveChoices {
		msg := "--recommended needs --choice in the same command"
		if cmd.Flags().Lookup("clear-choices") != nil {
			msg += "; the choices are replaced as a whole"
		}
		return nil, nil, false, fmt.Errorf("%s", msg)
	}
	if len(choiceFlags) < minChoices {
		return nil, nil, false, fmt.Errorf("a question needs at least two --choice, or --free-text")
	}
	if len(choiceFlags) > maxChoices {
		return nil, nil, false, fmt.Errorf("a question takes at most %d --choice (got %d)", maxChoices, len(choiceFlags))
	}
	choices := make([]issueChoice, len(choiceFlags))
	for i, text := range choiceFlags {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, nil, false, fmt.Errorf("--choice text cannot be empty")
		}
		choices[i] = issueChoice{Key: choiceKey(i), Text: text}
	}
	if haveRecommended {
		raw, _ := cmd.Flags().GetString("recommended")
		idx, err := parseRecommended(raw, len(choices))
		if err != nil {
			return nil, nil, false, err
		}
		choices[idx].Recommended = true
	}
	encoded, err := json.Marshal(choices)
	if err != nil {
		return nil, nil, false, err
	}
	return map[string]json.RawMessage{metaChoices: encoded}, []string{metaFreeText}, true, nil
}

// issueChoices returns the choices and the free-text mark recorded on an issue's
// metadata. A choices value that is not an array of 2 to 8 entries with text
// reads as absent.
func issueChoices(meta json.RawMessage) (choices []issueChoice, freeText bool) {
	m := metadataMap(meta)
	if raw, ok := m[metaChoices]; ok {
		var decoded []issueChoice
		if err := json.Unmarshal(raw, &decoded); err == nil && len(decoded) >= minChoices && len(decoded) <= maxChoices {
			valid := true
			for i := range decoded {
				decoded[i].Text = strings.TrimSpace(decoded[i].Text)
				if decoded[i].Text == "" {
					valid = false
					break
				}
				if decoded[i].Key == "" {
					decoded[i].Key = choiceKey(i)
				}
			}
			if valid {
				choices = decoded
			}
		}
	}
	if raw, ok := m[metaFreeText]; ok {
		_ = json.Unmarshal(raw, &freeText)
	}
	return choices, freeText
}

// choicesOnMissing is the policy for a question that declares no answers:
// warn (the default, and what an unknown value reads as), error or none.
func choicesOnMissing() string {
	switch mode := strings.ToLower(strings.TrimSpace(config.GetString(cfgChoicesOnMissing))); mode {
	case "error", "none":
		return mode
	}
	return "warn"
}

// missingChoicesLabel returns the label that makes the bead a question to
// declare answers for, "" when it has none or already declares them.
func missingChoicesLabel(labels []string, meta json.RawMessage) string {
	required := configList(cfgChoicesLabels, defaultChoicesLabels)
	label := ""
	for _, l := range labels {
		if containsString(required, l) {
			label = l
			break
		}
	}
	if label == "" {
		return ""
	}
	if choices, freeText := issueChoices(meta); len(choices) > 0 || freeText {
		return ""
	}
	return label
}

// choicesMissing reports whether a bead carries a choices label but declares
// neither choices nor free text.
func choicesMissing(labels []string, meta json.RawMessage) bool {
	return missingChoicesLabel(labels, meta) != ""
}

// checkChoices applies choices.on-missing to one bead's final labels and
// metadata: nil when it is fine or the mode is none, a warning on stderr in warn
// mode (nothing under --json or quiet), an error in error mode.
func checkChoices(id string, labels []string, meta json.RawMessage) error {
	mode := choicesOnMissing()
	if mode == "none" {
		return nil
	}
	label := missingChoicesLabel(labels, meta)
	if label == "" {
		return nil
	}
	if id == "" {
		id = "the new bead" // a create that has no id yet
	}
	if mode == "error" {
		return fmt.Errorf("%s carries %s but has no --choice or --free-text (choices.on-missing is error); give it two or more --choice, or --free-text for an answer in prose", id, label)
	}
	if !jsonOutput && !isQuiet() {
		fmt.Fprintf(os.Stderr, "warning: %s carries %s but has no --choice or --free-text; bv will guess its options from the description (choices.on-missing: error refuses this)\n", id, label) //nolint:gosec // G705: stderr, not a browser context
	}
	return nil
}

// applyChoicesOnCreate folds --choice/--recommended/--free-text into a new
// bead's metadata and applies choices.on-missing to its final labels. It runs
// after the approval stamp, so the check sees what will be written.
func applyChoicesOnCreate(cmd *cobra.Command, id string, labels []string, metadata json.RawMessage) (json.RawMessage, error) {
	set, unset, _, err := choiceFlagEdits(cmd)
	if err != nil {
		return nil, err
	}
	if len(set) > 0 {
		metadata, err = mergeMetadataKeys(metadata, set)
		if err != nil {
			return nil, err
		}
		// The flags are exclusive: drop what they unset, even when --metadata
		// brought it in (--metadata '{"free_text":true}' with --choice).
		metadata, err = unsetMetadataKeys(metadata, unset)
		if err != nil {
			return nil, err
		}
	}
	if err := checkChoices(id, labels, metadata); err != nil {
		return nil, err
	}
	return metadata, nil
}

// unsetMetadataKeys drops keys from a metadata JSON object.
func unsetMetadataKeys(base json.RawMessage, keys []string) (json.RawMessage, error) {
	if len(keys) == 0 {
		return base, nil
	}
	m := metadataMap(base)
	for _, k := range keys {
		delete(m, k)
	}
	return json.Marshal(m)
}

// choiceEdits is what an update command does to a bead's choices.
type choiceEdits struct {
	set     map[string]json.RawMessage
	unset   []string
	touched bool
}

// checkChoicesOnUpdate applies choices.on-missing to one bead an update is about
// to write, on its current labels and metadata with the command's label and
// choice edits applied. It runs only when the command adds or sets labels or
// touches choices; a command that does not touch the choices is judged only on
// the labels it brings in, so an old question that already carries the label is
// never refused for an unrelated label edit.
func checkChoicesOnUpdate(id string, labels []string, meta json.RawMessage, add, remove []string, replace *[]string, edits choiceEdits) error {
	if len(add) == 0 && replace == nil && !edits.touched {
		return nil
	}
	final := labels
	if replace != nil {
		final = *replace
	}
	final = append(append([]string(nil), final...), add...)
	if len(remove) > 0 {
		var kept []string
		for _, l := range final {
			if !containsString(remove, l) {
				kept = append(kept, l)
			}
		}
		final = kept
	}
	// A command that leaves the choices alone is judged only on the labels it
	// brings in: an old question that already carries the label is never
	// refused for an unrelated label edit.
	judged := final
	if !edits.touched {
		judged = nil
		for _, l := range final {
			if !containsString(labels, l) {
				judged = append(judged, l)
			}
		}
		if len(judged) == 0 {
			return nil
		}
	}
	m := metadataMap(meta)
	for k, v := range edits.set {
		m[k] = v
	}
	for _, k := range edits.unset {
		delete(m, k)
	}
	finalMeta, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return checkChoices(id, judged, finalMeta)
}

// choicesCheckNeeded reports whether an update command touches what
// choices.on-missing cares about: its labels (added or replaced) or its choices.
func choicesCheckNeeded(updates map[string]interface{}, edits choiceEdits) bool {
	if edits.touched {
		return true
	}
	if add, _ := updates["add_labels"].([]string); len(add) > 0 {
		return true
	}
	_, replaced := updates["set_labels"]
	return replaced
}

// mergeMetadataSet folds src into a patch's Set map, allocating it when nil.
// bd update builds its patch from a map, so two metadata edits that both write
// Set must merge rather than overwrite one another.
func mergeMetadataSet(dst *map[string]json.RawMessage, src map[string]json.RawMessage) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]json.RawMessage, len(src))
	}
	for k, v := range src {
		(*dst)[k] = v
	}
}

// formatChoicesBlock renders the CHOICES (or ANSWER) block bd show prints under
// the approval line. Empty for a bead that declares neither.
func formatChoicesBlock(issue *types.Issue) string {
	choices, freeText := issueChoices(issue.Metadata)
	if len(choices) > 0 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "\n%s\n", ui.RenderBold("CHOICES:"))
		for _, c := range choices {
			fmt.Fprintf(&sb, "  (%s) %s%s\n", c.Key, c.Text, choiceRecommendedSuffix(c))
		}
		return sb.String()
	}
	if freeText {
		return fmt.Sprintf("\n%s free text\n", ui.RenderBold("ANSWER:"))
	}
	return ""
}

func choiceRecommendedSuffix(c issueChoice) string {
	if c.Recommended {
		return "  [recommended]"
	}
	return ""
}

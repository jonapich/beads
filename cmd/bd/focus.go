package main

import (
	"fmt"
	"os"
	"strings"
	"unicode"

	storageissueops "github.com/steveyegge/beads/internal/storage/issueops"
)

// focusEnv names the environment variable a harness sets once per agent session
// to say which beads that session is working on. A process, and the hooks and
// subagents it starts, inherit it, so nothing has to guess the bead from prompt
// text. It is env-only on purpose: nothing is stored in the database or in the
// workspace, so parallel sessions in one checkout cannot overwrite each other.
//
// Grammar (documented word for word in docs/reference/configuration.md):
//   - ids are separated by any run of whitespace and/or commas
//   - order matters, and the first id is the primary
//   - a repeated id is dropped; the first occurrence keeps its place
//   - a blank value counts as unset
//   - a token that is not shaped like an issue id is an error naming the variable
//
// The ids are full ids: a command that takes the focus resolves them exactly,
// so a stale or mistyped id fails instead of landing on a neighbouring bead.
const focusEnv = "BEADS_FOCUS"

// focusHint is the hint on a resolution failure when focus is set but the id
// was typed, because a one-word hyphenated comment ("follow-up") is
// indistinguishable from an id by its shape.
const focusHint = focusEnv + " is set, so a first argument shaped like an issue id is taken as one; to comment on $" + focusEnv + ", pass the text with -f / --json-file, or name the id"

// focusIDs returns $BEADS_FOCUS's ids in order without repeats; nil when it is
// unset or blank. A token that is not id-shaped is an error naming the variable.
func focusIDs() ([]string, error) {
	raw := os.Getenv(focusEnv)
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	tokens := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	var ids []string
	seen := make(map[string]bool, len(tokens))
	for _, tok := range tokens {
		if !storageissueops.LooksLikeIssueID(tok) {
			return nil, fmt.Errorf("%s: %q is not an issue id", focusEnv, tok)
		}
		if seen[tok] {
			continue
		}
		seen[tok] = true
		ids = append(ids, tok)
	}
	return ids, nil
}

// splitFocusID decides whether args[0] is the issue id, for a command whose
// first positional is the id. With focus unset it is exactly what the command
// did before: args[0] is the id (len(args)==0 is left to the caller's own
// validator). With focus set, args[0] is the id when it is id-shaped; otherwise
// every positional is text and the id is the focus's primary. fromFocus tells
// the caller to name the variable in errors.
//
// Shape decides because a quoted sentence or here-string contains spaces and so
// is never id-shaped, while a mistyped id is, and still fails resolution loudly
// instead of becoming text on the focus bead.
func splitFocusID(args []string) (id string, rest []string, fromFocus bool, err error) {
	focus, err := focusIDs()
	if err != nil {
		return "", nil, false, err
	}
	if len(focus) == 0 {
		if len(args) == 0 {
			return "", nil, false, nil
		}
		return args[0], args[1:], false, nil
	}
	if len(args) > 0 && storageissueops.LooksLikeIssueID(args[0]) {
		return args[0], args[1:], false, nil
	}
	return focus[0], args, true, nil
}

// focusDecorate adds the focus context to a direct-route resolution failure:
// the variable is named when the id came from it, and a hint is returned when
// focus is set but the id was typed. With focus unset msg is returned
// unchanged and the hint is empty, so those errors stay byte-identical.
func focusDecorate(msg, id string, fromFocus bool) (decorated, hint string) {
	if fromFocus {
		return fmt.Sprintf("%s names %s: %s", focusEnv, id, msg), ""
	}
	if ids, _ := focusIDs(); len(ids) > 0 {
		return msg, focusHint
	}
	return msg, ""
}

// focusFail reports a direct-route resolution failure with focusDecorate's
// context. The hint travels as the hint, not inside the message, so under
// --json the error string stays clean and the hint is its own field.
func focusFail(msg, id string, fromFocus bool) error {
	decorated, hint := focusDecorate(msg, id, fromFocus)
	if hint == "" {
		return HandleErrorRespectJSON("%s", decorated)
	}
	return HandleErrorWithHintRespectJSON(decorated, hint)
}

package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestFocusIDs pins the BEADS_FOCUS grammar: ids split on any run of
// whitespace and/or commas, order kept (the first is the primary), repeats
// dropped, a blank value counts as unset, and a token that is not id-shaped is
// an error naming the variable.
func TestFocusIDs(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		want    []string
		wantErr string
	}{
		{name: "empty is unset", env: "", want: nil},
		{name: "blank is unset", env: "  \t ", want: nil},
		{name: "separators only is unset", env: " , ,, ", want: nil},
		{name: "one id", env: "bd-1", want: []string{"bd-1"}},
		{name: "surrounding space is dropped", env: "  bd-1\n", want: []string{"bd-1"}},
		{name: "spaces", env: "bd-1 bd-2", want: []string{"bd-1", "bd-2"}},
		{name: "commas", env: "bd-1,bd-2", want: []string{"bd-1", "bd-2"}},
		{name: "mixed commas and whitespace", env: "bd-1, bd-2 ,\tbd-3\n,bd-4", want: []string{"bd-1", "bd-2", "bd-3", "bd-4"}},
		{name: "dotted child ids", env: "bd-1.2 bd-1.2.3", want: []string{"bd-1.2", "bd-1.2.3"}},
		{name: "first occurrence keeps its place", env: "bd-2 bd-1 bd-2,bd-3 bd-1", want: []string{"bd-2", "bd-1", "bd-3"}},
		{name: "a quote is not an id", env: "x'y", wantErr: `BEADS_FOCUS: "x'y" is not an issue id`},
		{name: "a bad token among good ones", env: "bd-1 oops bd-2", wantErr: `BEADS_FOCUS: "oops" is not an issue id`},
		{name: "a leading hyphen is not an id", env: "-bd-1", wantErr: "is not an issue id"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(focusEnv, tc.env)
			got, err := focusIDs()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("focusIDs() error = %v, want it to contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("focusIDs() error = %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("focusIDs() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSplitFocusID(t *testing.T) {
	tests := []struct {
		name         string
		env          string
		args         []string
		wantID       string
		wantRest     []string
		wantFromFcs  bool
		wantErrMatch string
	}{
		{name: "unset: first arg is the id", args: []string{"bd-1", "hello", "world"}, wantID: "bd-1", wantRest: []string{"hello", "world"}},
		{name: "unset: a sentence first is still the id", args: []string{"a sentence", "x"}, wantID: "a sentence", wantRest: []string{"x"}},
		{name: "unset: no args is left to the caller", args: nil, wantID: "", wantRest: nil},
		{name: "blank focus counts as unset", env: "   ", args: []string{"hello"}, wantID: "hello", wantRest: []string{}},
		{name: "set: id-shaped first arg wins", env: "bd-9 bd-8", args: []string{"bd-1", "text"}, wantID: "bd-1", wantRest: []string{"text"}},
		{name: "set: a sentence is text for the primary", env: "bd-9 bd-8", args: []string{"Working on this now"}, wantID: "bd-9", wantRest: []string{"Working on this now"}, wantFromFcs: true},
		{name: "set: several words are all text", env: "bd-9", args: []string{"Working", "on", "this"}, wantID: "bd-9", wantRest: []string{"Working", "on", "this"}, wantFromFcs: true},
		{name: "set: a hyphen-less word is text", env: "bd-9", args: []string{"done"}, wantID: "bd-9", wantRest: []string{"done"}, wantFromFcs: true},
		{name: "set: no args is the primary with no text", env: "bd-9 bd-8", args: nil, wantID: "bd-9", wantRest: nil, wantFromFcs: true},
		{name: "set: a one-word hyphenated text is taken as an id", env: "bd-9", args: []string{"follow-up"}, wantID: "follow-up", wantRest: []string{}},
		{name: "a malformed focus is an error", env: "bad'id", args: []string{"bd-1"}, wantErrMatch: "BEADS_FOCUS"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(focusEnv, tc.env)
			id, rest, fromFocus, err := splitFocusID(tc.args)
			if tc.wantErrMatch != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrMatch) {
					t.Fatalf("splitFocusID error = %v, want it to contain %q", err, tc.wantErrMatch)
				}
				return
			}
			if err != nil {
				t.Fatalf("splitFocusID error = %v", err)
			}
			if id != tc.wantID || fromFocus != tc.wantFromFcs || len(rest) != len(tc.wantRest) {
				t.Fatalf("splitFocusID(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.args, id, rest, fromFocus, tc.wantID, tc.wantRest, tc.wantFromFcs)
			}
			for i := range rest {
				if rest[i] != tc.wantRest[i] {
					t.Errorf("rest[%d] = %q, want %q", i, rest[i], tc.wantRest[i])
				}
			}
		})
	}
}

func TestFocusDecorate(t *testing.T) {
	t.Run("unset leaves the message alone", func(t *testing.T) {
		t.Setenv(focusEnv, "")
		if got, hint := focusDecorate("issue x-1 not found", "x-1", false); got != "issue x-1 not found" || hint != "" {
			t.Errorf("got %q, hint %q", got, hint)
		}
	})
	t.Run("an id from focus names the variable", func(t *testing.T) {
		t.Setenv(focusEnv, "x-1")
		got, hint := focusDecorate("issue x-1 not found", "x-1", true)
		if got != "BEADS_FOCUS names x-1: issue x-1 not found" || hint != "" {
			t.Errorf("got %q, hint %q", got, hint)
		}
	})
	t.Run("a typed id with focus set gets the hint, apart from the message", func(t *testing.T) {
		t.Setenv(focusEnv, "x-9")
		got, hint := focusDecorate("issue follow-up not found", "follow-up", false)
		if got != "issue follow-up not found" || !strings.Contains(hint, "-f / --json-file") || strings.HasPrefix(hint, "\nHint:") {
			t.Errorf("got %q, hint %q", got, hint)
		}
	})
}

// TestFocusFailKeepsTheHintApartUnderJSON pins that the id-vs-text hint is the
// error's hint, not part of its message: --json gets a clean error string and a
// separate hint field, and text mode still prints Error: then Hint: on stderr.
func TestFocusFailKeepsTheHintApartUnderJSON(t *testing.T) {
	oldJSON := jsonOutput
	t.Cleanup(func() { jsonOutput = oldJSON })
	t.Setenv(focusEnv, "x-9")

	t.Run("json", func(t *testing.T) {
		jsonOutput = true
		var err error
		stdout, _ := captureStdio(t, func() { err = focusFail("issue follow-up not found", "follow-up", false) })
		if err == nil {
			t.Fatal("focusFail returned nil")
		}
		var got map[string]any
		if jerr := json.Unmarshal([]byte(stdout), &got); jerr != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", jerr, stdout)
		}
		if data, ok := got["data"].(map[string]any); ok { // the JSON envelope, when enabled
			got = data
		}
		if got["error"] != "issue follow-up not found" {
			t.Errorf("error = %q, want the bare message", got["error"])
		}
		if hint, _ := got["hint"].(string); !strings.Contains(hint, "-f / --json-file") {
			t.Errorf("hint = %q", got["hint"])
		}
	})

	t.Run("text", func(t *testing.T) {
		jsonOutput = false
		var err error
		_, stderr := captureStdio(t, func() { err = focusFail("issue follow-up not found", "follow-up", false) })
		if err == nil {
			t.Fatal("focusFail returned nil")
		}
		if !strings.HasPrefix(stderr, "Error: issue follow-up not found\nHint: BEADS_FOCUS is set") {
			t.Errorf("stderr = %q", stderr)
		}
	})
}

// TestCommentArgsAcceptNoIdOnlyWithFocus pins the Args validators: with the
// variable unset an omitted id is the error it always was; with it set zero
// positionals pass, and the reserved words still fail in both modes.
func TestCommentArgsAcceptNoIdOnlyWithFocus(t *testing.T) {
	validators := map[string]func(args []string) error{
		"comments add": func(args []string) error { return validateCommentsAddArgs(commentsAddCmd, args) },
		"comment":      func(args []string) error { return validateCommentArgs(commentCmd, args) },
	}
	for name, validate := range validators {
		t.Run(name, func(t *testing.T) {
			t.Run("unset, no args is today's error", func(t *testing.T) {
				t.Setenv(focusEnv, "")
				err := validate(nil)
				if err == nil || !strings.Contains(err.Error(), "requires at least 1 arg(s), only received 0") {
					t.Errorf("error = %v, want cobra's MinimumNArgs message", err)
				}
			})
			t.Run("set, no args passes", func(t *testing.T) {
				t.Setenv(focusEnv, "bd-1")
				if err := validate(nil); err != nil {
					t.Errorf("error = %v, want nil", err)
				}
			})
			t.Run("set, text first passes", func(t *testing.T) {
				t.Setenv(focusEnv, "bd-1")
				if err := validate([]string{"some text"}); err != nil {
					t.Errorf("error = %v, want nil", err)
				}
			})
			for _, word := range []string{"list", "add", "rm", "delete"} {
				for _, env := range []string{"", "bd-1"} {
					t.Run("reserved word "+word+" with focus "+env, func(t *testing.T) {
						t.Setenv(focusEnv, env)
						if err := validate([]string{word, "x"}); err == nil {
							t.Errorf("%q was accepted as an id", word)
						}
					})
				}
			}
			t.Run("a malformed focus is refused", func(t *testing.T) {
				t.Setenv(focusEnv, "x'y")
				if err := validate([]string{"bd-1", "text"}); err == nil {
					t.Error("a malformed BEADS_FOCUS was accepted")
				}
			})
		})
	}
}

func TestHeartbeatArgs(t *testing.T) {
	t.Run("unset, no args is the ExactArgs error", func(t *testing.T) {
		t.Setenv(focusEnv, "")
		err := validateHeartbeatArgs(heartbeatCmd, nil)
		if err == nil || !strings.Contains(err.Error(), "accepts 1 arg(s), received 0") {
			t.Errorf("error = %v, want cobra's ExactArgs message", err)
		}
	})
	t.Run("unset, one id passes and two fail", func(t *testing.T) {
		t.Setenv(focusEnv, "")
		if err := validateHeartbeatArgs(heartbeatCmd, []string{"bd-1"}); err != nil {
			t.Errorf("one id: %v", err)
		}
		if err := validateHeartbeatArgs(heartbeatCmd, []string{"bd-1", "bd-2"}); err == nil {
			t.Error("two ids were accepted")
		}
	})
	t.Run("set, no args and one id pass", func(t *testing.T) {
		t.Setenv(focusEnv, "bd-1 bd-2")
		if err := validateHeartbeatArgs(heartbeatCmd, nil); err != nil {
			t.Errorf("no args: %v", err)
		}
		if err := validateHeartbeatArgs(heartbeatCmd, []string{"bd-3"}); err != nil {
			t.Errorf("one id: %v", err)
		}
		if err := validateHeartbeatArgs(heartbeatCmd, []string{"bd-3", "bd-4"}); err == nil {
			t.Error("two ids were accepted")
		}
	})
	t.Run("a malformed focus is refused", func(t *testing.T) {
		t.Setenv(focusEnv, "x'y")
		if err := validateHeartbeatArgs(heartbeatCmd, []string{"bd-1"}); err == nil {
			t.Error("a malformed BEADS_FOCUS was accepted")
		}
	})
}

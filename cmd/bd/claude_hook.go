package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/claudetranscript"
	storageissueops "github.com/steveyegge/beads/internal/storage/issueops"
)

// claude_hook.go: `bd claude-hook <event>`, the hidden entry point Claude Code
// runs for a lifecycle hook. Today it handles one event, SubagentStop: it
// records the stopped subagent's token cost on a bead as a kind `tokens`
// comment (read back, deduplicated by agent_id, with `bd comments <id>
// --tokens`). It does nothing unless BEADS_FOCUS names the candidate beads.
//
// It never opens the store and never fails the agent: nothing is printed, the
// exit status is always 0, and every failure goes to a log file. The comment
// itself is posted by re-executing `bd comments add`, the way cursor-hook
// re-executes `bd prime`, so the direct, proxied-server and routing paths of
// that command apply unchanged.

const (
	claudeHookSubagentStop = "SubagentStop"

	// claudeHookAuthor signs the comments the hook posts. It is passed
	// explicitly so an inherited BEADS_COMMENT_AUTHOR (the lead session's) does
	// not sign the hook's comments.
	claudeHookAuthor = "hook · bd claude-hook"

	// claudeHookTokensKind is the comment kind the figures are stored under.
	claudeHookTokensKind = "tokens"

	// claudeHookNoUsage is the error recorded when a readable transcript has no
	// assistant line carrying usage: the figures stay null and drift shows up on
	// the bead instead of vanishing.
	claudeHookNoUsage = "no assistant usage in the transcript"
)

// claudeHookLogDirOverride redirects the log directory for tests.
var claudeHookLogDirOverride string

// claudeHookInput is the part of Claude Code's SubagentStop payload used here.
type claudeHookInput struct {
	SessionID           string `json:"session_id"`
	TranscriptPath      string `json:"transcript_path"`
	HookEventName       string `json:"hook_event_name"`
	AgentID             string `json:"agent_id"`
	AgentType           string `json:"agent_type"`
	AgentTranscriptPath string `json:"agent_transcript_path"`
}

// claudeHookRecord is the JSON body of the kind tokens comment. The field order
// matches the records the pong slice dispatcher already writes; model, usage and
// error are additions at the end. tokens, tool_uses and minutes are null when
// they could not be read.
type claudeHookRecord struct {
	AgentType string                  `json:"agent_type"`
	AgentID   string                  `json:"agent_id"`
	Tokens    *int64                  `json:"tokens"`
	ToolUses  *int                    `json:"tool_uses"`
	Minutes   *float64                `json:"minutes"`
	Model     string                  `json:"model,omitempty"`
	Usage     *claudetranscript.Usage `json:"usage,omitempty"`
	Error     string                  `json:"error,omitempty"`
}

var claudeHookCmd = &cobra.Command{
	Use:    "claude-hook <event>",
	Hidden: true,
	Short:  "Run an internal Claude Code lifecycle hook",
	Args:   cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Never an error: a non-zero exit from a SubagentStop hook would block the subagent.
		runClaudeHook(cmd.Context(), args[0], os.Stdin, claudeHookLogPath())
		return nil
	},
}

func init() {
	rootCmd.AddCommand(claudeHookCmd)
}

// claudeHookPostTokens posts one record on one bead. A var so tests can stub
// the subprocess; production runs `bd comments add` through tokensCommentCommand.
var claudeHookPostTokens = func(ctx context.Context, id string, record []byte) error {
	cmd, err := tokensCommentCommand(ctx, id)
	if err != nil {
		return err
	}
	cmd.Stdin = bytes.NewReader(record)
	// The child's output is captured, never forwarded: the hook prints nothing.
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// tokensCommentCommand builds the `bd comments add <id> --kind tokens
// --json-file - --author ...` command without running it, so a test can assert
// the exec target and argv. The id is re-checked here because it ends up in a
// subprocess argument.
func tokensCommentCommand(ctx context.Context, id string) (*exec.Cmd, error) {
	if !storageissueops.LooksLikeIssueID(id) {
		return nil, fmt.Errorf("claude-hook: %q is not an issue id", id)
	}
	exe, err := primeExecutable()
	if err != nil {
		return nil, fmt.Errorf("claude-hook: resolve executable: %w", err)
	}
	// #nosec G204 - exe is this bd binary re-invoking itself (see
	// resolvePrimeExecutable); the argv is fixed except for id, which passed
	// LooksLikeIssueID above.
	return exec.CommandContext(ctx, exe, "comments", "add", id,
		"--kind", claudeHookTokensKind, "--json-file", "-", "--author", claudeHookAuthor), nil
}

// claudeHookLogPath is the one log file the hook writes failures and outcomes to.
func claudeHookLogPath() string {
	return filepath.Join(agentHookMarkerBaseDir("claude-hooks", claudeHookLogDirOverride), "subagent-stop.log")
}

// claudeHookLog appends one UTC-stamped line to the log. A failure to write it
// is swallowed: the hook has nowhere else to report it.
func claudeHookLog(path, format string, args ...any) {
	msg := strings.NewReplacer("\r\n", " | ", "\n", " | ", "\r", " | ").Replace(fmt.Sprintf(format, args...))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- user-private cache log
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format("2006-01-02T15:04:05Z"), msg)
}

// runClaudeHook handles one hook event. It prints nothing and returns nothing:
// every failure is logged and swallowed, and with BEADS_FOCUS unset it returns
// before reading anything.
func runClaudeHook(ctx context.Context, event string, stdin io.Reader, logPath string) {
	// A Go panic exits with status 2, which on SubagentStop blocks the subagent.
	defer func() {
		if r := recover(); r != nil {
			claudeHookLog(logPath, "panic: %v", r)
		}
	}()
	ids, err := focusIDs()
	if err != nil {
		claudeHookLog(logPath, "%v", err)
		return
	}
	if len(ids) == 0 {
		return
	}

	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var in claudeHookInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		claudeHookLog(logPath, "unreadable hook payload: %v", err)
		return
	}
	if in.HookEventName != "" {
		event = in.HookEventName
	}
	if event != claudeHookSubagentStop {
		claudeHookLog(logPath, "unsupported hook event %q", event)
		return
	}

	path := claudeHookTranscriptPath(in)
	rec := claudeHookRecord{AgentType: in.AgentType, AgentID: in.AgentID}
	var prompt string
	if path == "" {
		rec.Error = "no transcript path in the hook payload"
	} else if figs, err := claudetranscript.ReadFigures(path); err != nil {
		rec.Error = fmt.Sprintf("reading the transcript: %v", err)
	} else {
		prompt = figs.Prompt
		toolUses := figs.ToolUses
		rec.ToolUses = &toolUses
		rec.Minutes = figs.Minutes
		if figs.Usage == nil {
			rec.Error = claudeHookNoUsage
		} else {
			total := figs.Usage.Total()
			rec.Tokens = &total
			rec.Usage = figs.Usage
			rec.Model = figs.Model
		}
	}
	if rec.AgentType == "" {
		rec.AgentType = claudeHookAgentType(path)
	}

	bead := selectFocusBead(ids, prompt)
	body, err := json.Marshal(rec)
	if err != nil {
		claudeHookLog(logPath, "encoding the record for %s: %v", bead, err)
		return
	}
	if err := claudeHookPostTokens(ctx, bead, body); err != nil {
		claudeHookLog(logPath, "posting on %s failed (%v); the record was %s", bead, err, body)
		return
	}
	tokens := "null"
	if rec.Tokens != nil {
		tokens = fmt.Sprint(*rec.Tokens)
	}
	claudeHookLog(logPath, "posted on %s: %s %s tokens %s", bead, rec.AgentType, rec.AgentID, tokens)
}

// claudeHookTranscriptPath is the subagent's transcript: agent_transcript_path
// of the payload, else <session transcript folder>/subagents/agent-<agent_id>.jsonl
// beside the session's transcript_path, else "".
func claudeHookTranscriptPath(in claudeHookInput) string {
	if in.AgentTranscriptPath != "" {
		return in.AgentTranscriptPath
	}
	if in.AgentID == "" || in.TranscriptPath == "" {
		return ""
	}
	stem := strings.TrimSuffix(filepath.Base(in.TranscriptPath), filepath.Ext(in.TranscriptPath))
	return filepath.Join(filepath.Dir(in.TranscriptPath), stem, "subagents", "agent-"+in.AgentID+".jsonl")
}

// claudeHookAgentType reads agentType from the .meta.json beside the transcript
// (agent-x.jsonl -> agent-x.meta.json); "" when there is none.
func claudeHookAgentType(transcriptPath string) string {
	if transcriptPath == "" {
		return ""
	}
	meta := strings.TrimSuffix(transcriptPath, filepath.Ext(transcriptPath)) + ".meta.json"
	raw, err := os.ReadFile(meta) // #nosec G304 -- derived from the hook payload's own transcript path
	if err != nil {
		return ""
	}
	var m struct {
		AgentType string `json:"agentType"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return m.AgentType
}

// selectFocusBead is the bead a subagent's figures go to: the first id of ids
// (BEADS_FOCUS order) that prompt names as a whole id, else ids[0]. An id the
// prompt names that ids does not hold never counts. "" when ids is empty.
func selectFocusBead(ids []string, prompt string) string {
	for _, id := range ids {
		if promptNamesID(prompt, id) {
			return id
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// promptNamesID reports whether prompt names id as a whole id: never the start
// or the end of a longer one (pong-a.1 never matches pong-a.12, pong-a.1.2 or
// xpong-a.1), while a sentence's full stop after it still matches. It is the
// regexp
//
//	(?<![0-9A-Za-z.-])ID([^0-9A-Za-z.]|\.([^0-9A-Za-z]|$)|$)
//
// written as a scan, because Go's regexp has no lookbehind. ASCII, byte by byte.
func promptNamesID(prompt, id string) bool {
	if id == "" {
		return false
	}
	for from := 0; from <= len(prompt)-len(id); {
		i := strings.Index(prompt[from:], id)
		if i < 0 {
			return false
		}
		i += from
		from = i + 1
		if i > 0 && (isAlnum(prompt[i-1]) || prompt[i-1] == '.' || prompt[i-1] == '-') {
			continue
		}
		end := i + len(id)
		if end == len(prompt) {
			return true
		}
		switch next := prompt[end]; {
		case next == '.':
			// A full stop ends the id when it closes the text or is followed
			// by something that is not a letter or digit.
			if end+1 == len(prompt) || !isAlnum(prompt[end+1]) {
				return true
			}
		case !isAlnum(next):
			return true
		}
	}
	return false
}

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

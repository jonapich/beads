package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// claudeHookPost is one call the hook made to the posting seam.
type claudeHookPost struct {
	bead string
	data map[string]any
	raw  string
}

// claudeHookHarness stubs the posting seam and points the log at a temp dir.
type claudeHookHarness struct {
	t      *testing.T
	dir    string
	posts  []claudeHookPost
	failIt error
}

func newClaudeHookHarness(t *testing.T) *claudeHookHarness {
	t.Helper()
	h := &claudeHookHarness{t: t, dir: t.TempDir()}
	claudeHookLogDirOverride = filepath.Join(h.dir, "log")
	origPost := claudeHookPostTokens
	claudeHookPostTokens = func(_ context.Context, id string, record []byte) error {
		var data map[string]any
		if err := json.Unmarshal(record, &data); err != nil {
			t.Errorf("record is not a JSON object: %v\n%s", err, record)
		}
		h.posts = append(h.posts, claudeHookPost{bead: id, data: data, raw: string(record)})
		return h.failIt
	}
	t.Cleanup(func() {
		claudeHookLogDirOverride = ""
		claudeHookPostTokens = origPost
	})
	return h
}

func (h *claudeHookHarness) logText() string {
	b, err := os.ReadFile(claudeHookLogPath())
	if err != nil {
		return ""
	}
	return string(b)
}

// transcript writes a subagent transcript whose prompt is the given text.
func (h *claudeHookHarness) transcript(name, prompt string) string {
	h.t.Helper()
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	lines := []string{
		fmt.Sprintf(`{"type":"user","timestamp":"2026-12-12T10:00:00.000Z","message":{"role":"user","content":%s}}`, enc(prompt)),
		`{"type":"assistant","timestamp":"2026-12-12T10:01:00.000Z","message":{"model":"claude-x","usage":{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4},"content":[{"type":"tool_use","id":"toolu_a","name":"Read"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-12T10:01:00.000Z","message":{"model":"claude-x","usage":{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4},"content":[{"type":"tool_use","id":"toolu_a","name":"Read"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-12T10:06:00.000Z","message":{"model":"claude-x","usage":{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":40},"content":[{"type":"tool_use","id":"toolu_b","name":"Grep"}]}}`,
	}
	path := filepath.Join(h.dir, name)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return path
}

func (h *claudeHookHarness) run(event, payload string) {
	h.t.Helper()
	runClaudeHook(context.Background(), event, strings.NewReader(payload), claudeHookLogPath())
}

func stopPayload(agentID, agentType, transcript string) string {
	b, _ := json.Marshal(map[string]string{
		"hook_event_name":       "SubagentStop",
		"agent_id":              agentID,
		"agent_type":            agentType,
		"agent_transcript_path": transcript,
	})
	return string(b)
}

func TestClaudeHookBeadsFocusUnsetDoesNothing(t *testing.T) {
	h := newClaudeHookHarness(t)
	path := h.transcript("agent-a1.jsonl", "explain x-1")
	for _, value := range []string{"", "   "} {
		t.Setenv(focusEnv, value)
		h.run("SubagentStop", stopPayload("a1", "coder", path))
	}
	if len(h.posts) != 0 {
		t.Errorf("posted %d records with BEADS_FOCUS unset", len(h.posts))
	}
	if _, err := os.Stat(claudeHookLogPath()); !os.IsNotExist(err) {
		t.Errorf("a log file exists for a session without BEADS_FOCUS (stat err %v)", err)
	}
}

func TestClaudeHookBadFocusTokenIsLoggedAndNotPosted(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1 not an id!")
	h.run("SubagentStop", stopPayload("a1", "coder", h.transcript("agent-a1.jsonl", "x-1")))
	if len(h.posts) != 0 {
		t.Errorf("posted %d records with a bad BEADS_FOCUS", len(h.posts))
	}
	if log := h.logText(); !strings.Contains(log, focusEnv) {
		t.Errorf("log does not name the variable: %q", log)
	}
}

func TestClaudeHookPostsTheFiguresInTheRecordOrder(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1")
	h.run("SubagentStop", stopPayload("a1", "coder", h.transcript("agent-a1.jsonl", "do x-1")))
	if len(h.posts) != 1 {
		t.Fatalf("%d posts, want 1", len(h.posts))
	}
	p := h.posts[0]
	if p.bead != "x-1" {
		t.Errorf("bead = %q", p.bead)
	}
	want := `{"agent_type":"coder","agent_id":"a1","tokens":3250,"tool_uses":2,"minutes":6,` +
		`"model":"claude-x","usage":{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":40}}`
	if p.raw != want {
		t.Errorf("record =\n%s\nwant\n%s", p.raw, want)
	}
	if log := h.logText(); !strings.Contains(log, "posted on x-1: coder a1 tokens 3250") {
		t.Errorf("log = %q", log)
	}
}

func TestClaudeHookBundlePrefersTheFirstFocusIDThePromptNames(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "pong-q.1 pong-q.2 pong-q.3")
	path := h.transcript("agent-a1.jsonl", "Build slice pong-q.3: read kind plan. Siblings: see pong-q.2 too.")
	h.run("SubagentStop", stopPayload("a1", "coder", path))
	if len(h.posts) != 1 || h.posts[0].bead != "pong-q.2" {
		t.Fatalf("posts = %+v, want one on pong-q.2 (the focus order decides, not the prompt's)", h.posts)
	}
}

func TestClaudeHookFallsBackToTheFirstFocusID(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "pong-q.1 pong-q.2")
	// pong-z.9 is named by the prompt but is outside the focus: it never counts.
	h.run("SubagentStop", stopPayload("a1", "coder", h.transcript("agent-a1.jsonl", "Explain pong-z.9 to me.")))
	if len(h.posts) != 1 || h.posts[0].bead != "pong-q.1" {
		t.Fatalf("posts = %+v, want one on pong-q.1", h.posts)
	}
}

func TestClaudeHookSelectFocusBead(t *testing.T) {
	if got := selectFocusBead(nil, "x"); got != "" {
		t.Errorf("no ids: %q", got)
	}
	if got := selectFocusBead([]string{"pong-a.4", "pong-a.1"}, "Read pong-a.41, then close pong-a.1."); got != "pong-a.1" {
		t.Errorf("pong-a.41 must not name pong-a.4: got %q", got)
	}
}

func TestPromptNamesIDWholeIDsOnly(t *testing.T) {
	for _, text := range []string{"pong-a.1", "(pong-a.1)", "`pong-a.1`", "bead pong-a.1, done", "close pong-a.1.", "see pong-a.1.\nnext", "a pong-a.12 and pong-a.1"} {
		if !promptNamesID(text, "pong-a.1") {
			t.Errorf("does not name it in %q", text)
		}
	}
	for _, text := range []string{"pong-a.12", "pong-a.1.2", "xpong-a.1", "big-pong-a.1", "pong-a.1a", "pong-aa1", "", "pong-a."} {
		if promptNamesID(text, "pong-a.1") {
			t.Errorf("names it in %q", text)
		}
	}
	if promptNamesID("anything", "") {
		t.Error("an empty id is never named")
	}
}

func TestClaudeHookUnreadableTranscriptPostsNullsOnTheFirstFocusID(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "pong-u.1 pong-u.2")
	h.run("SubagentStop", stopPayload("a1", "coder", filepath.Join(h.dir, "missing.jsonl")))
	if len(h.posts) != 1 {
		t.Fatalf("%d posts, want a record anyway", len(h.posts))
	}
	p := h.posts[0]
	if p.bead != "pong-u.1" {
		t.Errorf("bead = %q, want the first focus id", p.bead)
	}
	for _, k := range []string{"tokens", "tool_uses", "minutes"} {
		if v, ok := p.data[k]; !ok || v != nil {
			t.Errorf("%s = %v (present %v), want null", k, v, ok)
		}
	}
	if e, _ := p.data["error"].(string); e == "" {
		t.Error("error is empty")
	}
	if p.data["agent_type"] != "coder" || p.data["agent_id"] != "a1" {
		t.Errorf("identity lost: %v", p.data)
	}
}

func TestClaudeHookTranscriptWithoutUsagePostsNullTokensAndAnError(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1")
	path := filepath.Join(h.dir, "agent-n1.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"user","timestamp":"2026-12-12T10:00:00Z","message":{"content":"x-1"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.run("SubagentStop", stopPayload("n1", "coder", path))
	if len(h.posts) != 1 {
		t.Fatalf("%d posts", len(h.posts))
	}
	p := h.posts[0]
	if v, ok := p.data["tokens"]; !ok || v != nil {
		t.Errorf("tokens = %v, want null", v)
	}
	if p.data["error"] != claudeHookNoUsage {
		t.Errorf("error = %v", p.data["error"])
	}
	if p.data["tool_uses"] != float64(0) {
		t.Errorf("tool_uses = %v, want 0 from the readable transcript", p.data["tool_uses"])
	}
}

func TestClaudeHookAgentTypeFromMetaFile(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1")
	path := h.transcript("agent-m1.jsonl", "x-1")
	if err := os.WriteFile(filepath.Join(h.dir, "agent-m1.meta.json"), []byte(`{"agentType":"scout"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.run("SubagentStop", stopPayload("m1", "", path))
	h.run("SubagentStop", stopPayload("m1", "planner", path))
	if len(h.posts) != 2 {
		t.Fatalf("%d posts", len(h.posts))
	}
	if got := h.posts[0].data["agent_type"]; got != "scout" {
		t.Errorf("agent_type without the payload's = %v, want scout (meta file)", got)
	}
	if got := h.posts[1].data["agent_type"]; got != "planner" {
		t.Errorf("agent_type with the payload's = %v, want planner (payload wins)", got)
	}
}

func TestClaudeHookTranscriptPathFallsBackToTheSessionFolder(t *testing.T) {
	if got := claudeHookTranscriptPath(claudeHookInput{AgentTranscriptPath: "/t/agent-a1.jsonl", AgentID: "a1", TranscriptPath: "/p/s1.jsonl"}); got != "/t/agent-a1.jsonl" {
		t.Errorf("the payload's path: %q", got)
	}
	want := filepath.Join("/p", "s1", "subagents", "agent-a1.jsonl")
	if got := claudeHookTranscriptPath(claudeHookInput{AgentID: "a1", TranscriptPath: "/p/s1.jsonl"}); got != want {
		t.Errorf("derived path = %q, want %q", got, want)
	}
	if got := claudeHookTranscriptPath(claudeHookInput{AgentID: "a1"}); got != "" {
		t.Errorf("nothing to go on: %q", got)
	}
}

func TestClaudeHookAFailingPostIsLoggedAndSwallowed(t *testing.T) {
	h := newClaudeHookHarness(t)
	h.failIt = errors.New("exit status 1: bd is down")
	t.Setenv(focusEnv, "x-1")
	h.run("SubagentStop", stopPayload("a1", "coder", h.transcript("agent-a1.jsonl", "x-1")))
	log := h.logText()
	for _, want := range []string{"posting on x-1 failed", "bd is down", `"agent_id":"a1"`} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q: %q", want, log)
		}
	}
}

func TestClaudeHookAPanicIsLoggedAndSwallowed(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1")
	claudeHookPostTokens = func(context.Context, string, []byte) error { panic("boom") }
	// A panic escaping would exit with status 2, which blocks a SubagentStop.
	h.run("SubagentStop", stopPayload("a1", "coder", h.transcript("agent-a1.jsonl", "x-1")))
	if log := h.logText(); !strings.Contains(log, "panic: boom") {
		t.Errorf("log = %q", log)
	}
}

func TestClaudeHookUnsupportedEventIsLoggedAndNotPosted(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1")
	h.run("Stop", `{"hook_event_name":"Stop","agent_id":"a1"}`)
	// The argument is used only when the payload names no event.
	h.run("Stop", `{"agent_id":"a1"}`)
	if len(h.posts) != 0 {
		t.Errorf("posted %d records for an unsupported event", len(h.posts))
	}
	if log := h.logText(); !strings.Contains(log, `unsupported hook event "Stop"`) {
		t.Errorf("log = %q", log)
	}
}

func TestClaudeHookEmptyStdinUsesTheEventArgument(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1")
	h.run("SubagentStop", "")
	if len(h.posts) != 1 || h.posts[0].bead != "x-1" {
		t.Fatalf("posts = %+v, want one null-figure record on x-1", h.posts)
	}
	if e, _ := h.posts[0].data["error"].(string); !strings.Contains(e, "no transcript path") {
		t.Errorf("error = %q", e)
	}
}

func TestClaudeHookGarbagePayloadIsLoggedAndNotPosted(t *testing.T) {
	h := newClaudeHookHarness(t)
	t.Setenv(focusEnv, "x-1")
	h.run("SubagentStop", "{not json")
	if len(h.posts) != 0 {
		t.Errorf("posted %d records for an unreadable payload", len(h.posts))
	}
	if !strings.Contains(h.logText(), "unreadable hook payload") {
		t.Errorf("log = %q", h.logText())
	}
}

func TestTokensCommentCommandArgv(t *testing.T) {
	orig := primeExecutable
	primeExecutable = func() (string, error) { return "/sentinel/bd", nil }
	t.Cleanup(func() { primeExecutable = orig })

	cmd, err := tokensCommentCommand(context.Background(), "x-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/sentinel/bd", "comments", "add", "x-1", "--kind", "tokens", "--json-file", "-", "--author", "hook · bd claude-hook"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Errorf("argv = %q, want %q", cmd.Args, want)
	}
}

func TestTokensCommentCommandRefusesANonID(t *testing.T) {
	orig := primeExecutable
	primeExecutable = func() (string, error) {
		t.Error("the executable was resolved for an id that is not an issue id")
		return "", errors.New("unexpected")
	}
	t.Cleanup(func() { primeExecutable = orig })

	for _, id := range []string{"", "--help", "x 1", "x-1; rm"} {
		if _, err := tokensCommentCommand(context.Background(), id); err == nil {
			t.Errorf("tokensCommentCommand(%q) succeeded", id)
		}
	}
}

func TestTokensCommentCommandRefusesATestBinary(t *testing.T) {
	// Unstubbed, the resolver refuses a test binary so the suite cannot fork-bomb itself.
	if _, err := tokensCommentCommand(context.Background(), "x-1"); err == nil {
		t.Error("tokensCommentCommand resolved a test binary")
	}
}

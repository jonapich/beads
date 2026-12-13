//go:build cgo

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bdTokensRun runs bd with extra environment entries and stdin, and returns
// stdout, stderr and the exit code without failing the test.
func bdTokensRun(t *testing.T, bd, dir string, env []string, stdin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bd, args...)
	cmd.Dir = dir
	cmd.Env = append(bdEnv(dir), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("bd %s: %v", strings.Join(args, " "), err)
		}
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

// TestEmbeddedCommentsTokens records agent token cost with the hidden
// `bd claude-hook SubagentStop` command, then reads it back with
// `bd comments --tokens`: a re-fire of the same agent replaces rather than adds,
// the roll-up reaches two levels down, and the hook stays silent and exits 0.
func TestEmbeddedCommentsTokens(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "tk")
	epic := bdCreate(t, bd, dir, "Epic", "--type", "epic")
	child := bdCreate(t, bd, dir, "Child", "--type", "task", "--parent", epic.ID)
	grand := bdCreate(t, bd, dir, "Grandchild", "--type", "task", "--parent", child.ID)

	cacheEnv := []string{"XDG_CACHE_HOME=" + filepath.Join(dir, "cache"), "LOCALAPPDATA=" + filepath.Join(dir, "cache")}

	transcript := filepath.Join(t.TempDir(), "agent-a1.jsonl")
	writeTranscript := func(lastUsage string) {
		t.Helper()
		lines := []string{
			`{"type":"user","timestamp":"2026-12-12T10:00:00.000Z","message":{"role":"user","content":"Work on ` + child.ID + `"}}`,
			`{"type":"assistant","timestamp":"2026-12-12T10:05:00.000Z","message":{"model":"claude-x","usage":` + lastUsage + `,"content":[{"type":"tool_use","id":"toolu_a","name":"Read"}]}}`,
		}
		if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	payload := `{"hook_event_name":"SubagentStop","agent_id":"a1","agent_type":"coder","agent_transcript_path":` + jsonString(transcript) + `}`
	report := func(id string) tokensReport {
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
		return rep
	}

	t.Run("without BEADS_FOCUS the hook records nothing and says nothing", func(t *testing.T) {
		writeTranscript(`{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4}`)
		stdout, stderr, code := bdTokensRun(t, bd, dir, cacheEnv, payload, "claude-hook", "SubagentStop")
		if code != 0 || stdout != "" || stderr != "" {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		if got := report(child.ID).Total.Agents; got != 0 {
			t.Errorf("%d agents recorded without BEADS_FOCUS", got)
		}
	})

	t.Run("a re-fire for the same agent replaces rather than adds", func(t *testing.T) {
		env := append([]string{"BEADS_FOCUS=" + child.ID}, cacheEnv...)
		writeTranscript(`{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4}`)
		stdout, stderr, code := bdTokensRun(t, bd, dir, env, payload, "claude-hook", "SubagentStop")
		if code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("first fire: exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		if got := report(child.ID).Total.Tokens; got != 10 {
			t.Fatalf("after the first fire tokens = %d, want 10", got)
		}
		writeTranscript(`{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":40}`)
		if _, stderr, code := bdTokensRun(t, bd, dir, env, payload, "claude-hook", "SubagentStop"); code != 0 {
			t.Fatalf("second fire: exit %d: %s", code, stderr)
		}

		rep := report(child.ID)
		if rep.Self.Agents != 1 || rep.Self.Tokens != 3250 || rep.Self.ToolUses != 1 || rep.Self.Minutes != 5 {
			t.Errorf("self = %+v, want one agent with the larger running total", rep.Self.tokenRoleTotals)
		}
		if got := rep.Self.ByRole["coder"].Tokens; got != 3250 {
			t.Errorf("coder tokens = %d", got)
		}
		// Storage keeps both records as history.
		if recs := bdRunOK(t, bd, dir, "comments", child.ID, "--kind", "tokens", "--json"); strings.Count(recs, `"a1"`) != 2 {
			t.Errorf("want both records kept as history:\n%s", recs)
		}
		var author struct {
			Author string `json:"author"`
		}
		last := bdRunOK(t, bd, dir, "comments", child.ID, "--kind", "tokens", "--last", "--json")
		if err := json.Unmarshal([]byte(last[strings.Index(last, "{"):]), &author); err != nil || author.Author != claudeHookAuthor {
			t.Errorf("author = %q (%v), want %q", author.Author, err, claudeHookAuthor)
		}
	})

	t.Run("the roll-up reaches descendants and pong-shaped records count", func(t *testing.T) {
		bdRunOK(t, bd, dir, "comments", "add", grand.ID, "--kind", "tokens", "--author", "pong",
			`{"agent_type":"advisor","agent_id":"v1","tokens":1000,"tool_uses":4,"minutes":2.5}`)
		bdRunOK(t, bd, dir, "comments", "add", grand.ID, "--kind", "tokens", "--author", "pong",
			`{"agent_type":"advisor","agent_id":"nofigure","tokens":null}`)

		rep := report(epic.ID)
		if rep.IssueID != epic.ID || rep.Self.Agents != 0 {
			t.Errorf("epic self = %+v", rep.Self.tokenRoleTotals)
		}
		if rep.Descendants.Issues != 2 || rep.Descendants.Tokens != 4250 || rep.Descendants.Agents != 3 || rep.Descendants.UnknownAgents != 1 {
			t.Errorf("descendants = issues %d, %+v", rep.Descendants.Issues, rep.Descendants.tokenRoleTotals)
		}
		if rep.Total.Tokens != 4250 || rep.Total.ByRole["advisor"].Agents != 2 || rep.Total.ByRole["coder"].Tokens != 3250 {
			t.Errorf("total = %+v by_role %+v", rep.Total.tokenRoleTotals, rep.Total.ByRole)
		}

		text := bdRunOK(t, bd, dir, "comments", epic.ID, "--tokens")
		for _, want := range []string{epic.ID, "4,250 tokens", "coder", "advisor", "(1 agent without figures)", "incl. 2 descendants: 4,250 tokens · 3 agents"} {
			if !strings.Contains(text, want) {
				t.Errorf("text output lacks %q:\n%s", want, text)
			}
		}
	})

	t.Run("--tokens cannot be combined with --kind or --last", func(t *testing.T) {
		for _, args := range [][]string{
			{"comments", epic.ID, "--tokens", "--kind", "tokens"},
			{"comments", epic.ID, "--tokens", "--last"},
		} {
			_, stderr, code := bdTokensRun(t, bd, dir, nil, "", args...)
			if code == 0 || !strings.Contains(stderr, "--tokens cannot be combined") {
				t.Errorf("bd %s: exit %d, stderr %q", strings.Join(args, " "), code, stderr)
			}
		}
	})

	t.Run("the hook swallows a post that fails", func(t *testing.T) {
		env := append([]string{"BEADS_FOCUS=tk-nope"}, cacheEnv...)
		stdout, stderr, code := bdTokensRun(t, bd, dir, env, payload, "claude-hook", "SubagentStop")
		if code != 0 || stdout != "" || stderr != "" {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

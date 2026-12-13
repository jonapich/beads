package claudetranscript

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTranscript writes lines to a fresh transcript file and returns its path.
func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent-a1.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func userLine(ts, content string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":%s}}`, ts, content)
}

func assistantLine(ts, model, usage, content string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"model":%q,"usage":%s,"content":%s}}`, ts, model, usage, content)
}

const usageA = `{"input_tokens":7,"cache_creation_input_tokens":1500,"cache_read_input_tokens":30000,"output_tokens":900}`

func TestReadFiguresSumsTheFourCountsOfTheLastUsage(t *testing.T) {
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00.000Z", `"do the thing"`),
		assistantLine("2026-12-12T10:01:00.000Z", "claude-a", `{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4}`, `[]`),
		assistantLine("2026-12-12T10:02:00.000Z", "claude-b", usageA, `[]`),
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Usage == nil {
		t.Fatal("Usage is nil")
	}
	if got, want := figs.Usage.Total(), int64(7+1500+30000+900); got != want {
		t.Errorf("Total = %d, want %d", got, want)
	}
	if *figs.Usage != (Usage{InputTokens: 7, CacheCreationInputTokens: 1500, CacheReadInputTokens: 30000, OutputTokens: 900}) {
		t.Errorf("Usage = %+v", *figs.Usage)
	}
	if figs.Model != "claude-b" {
		t.Errorf("Model = %q, want the model of the last usage line", figs.Model)
	}
}

func TestReadFiguresUsageRepeatedPerContentBlockCountsOnce(t *testing.T) {
	// Claude Code writes one line per content block, each repeating the turn's usage.
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00Z", `"go"`),
		assistantLine("2026-12-12T10:00:01Z", "m", usageA, `[{"type":"text","text":"a"}]`),
		assistantLine("2026-12-12T10:00:02Z", "m", usageA, `[{"type":"tool_use","id":"toolu_1","name":"Read"}]`),
		assistantLine("2026-12-12T10:00:03Z", "m", usageA, `[{"type":"tool_use","id":"toolu_1","name":"Read"}]`),
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := figs.Usage.Total(); got != 32407 {
		t.Errorf("Total = %d, want 32407", got)
	}
	if figs.ToolUses != 1 {
		t.Errorf("ToolUses = %d, want 1 distinct id", figs.ToolUses)
	}
}

func TestReadFiguresCountsDistinctToolUseIDs(t *testing.T) {
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00Z", `"go"`),
		assistantLine("2026-12-12T10:00:01Z", "m", usageA, `[{"type":"tool_use","id":"toolu_1","name":"Read"},{"type":"tool_use","id":"toolu_2","name":"Edit"}]`),
		assistantLine("2026-12-12T10:00:02Z", "m", usageA, `[{"type":"tool_use","id":"toolu_3","name":"Bash"},{"type":"tool_use","id":"toolu_1","name":"Read"}]`),
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.ToolUses != 3 {
		t.Errorf("ToolUses = %d, want 3", figs.ToolUses)
	}
}

func TestReadFiguresIgnoresToolResultTextMentioningToolUse(t *testing.T) {
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00Z", `"go"`),
		assistantLine("2026-12-12T10:00:01Z", "m", usageA, `[{"type":"tool_use","id":"toolu_1","name":"Grep"}]`),
		// A tool result whose text says "tool_use" is a user line, never a tool call.
		`{"type":"user","timestamp":"2026-12-12T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"{\"type\":\"tool_use\",\"id\":\"toolu_9\"}"}]}}`,
		assistantLine("2026-12-12T10:00:03Z", "m", usageA, `[{"type":"text","text":"a \"type\":\"tool_use\" mention"}]`),
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.ToolUses != 1 {
		t.Errorf("ToolUses = %d, want 1", figs.ToolUses)
	}
}

func TestReadFiguresMinutesIsTheTimestampSpan(t *testing.T) {
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00.000Z", `"go"`),
		assistantLine("2026-12-12T10:05:00.500Z", "m", usageA, `[]`),
		`{"type":"system","timestamp":"2026-12-12T10:12:30.000Z"}`,
		`{"type":"system","timestamp":"not a time"}`,
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Minutes == nil || *figs.Minutes != 12.5 {
		t.Errorf("Minutes = %v, want 12.5", figs.Minutes)
	}
}

func TestReadFiguresMinutesNilWithoutTimestamps(t *testing.T) {
	path := writeTranscript(t, `{"type":"user","message":{"content":"hi"}}`)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Minutes != nil {
		t.Errorf("Minutes = %v, want nil", *figs.Minutes)
	}
}

func TestReadFiguresPrompt(t *testing.T) {
	t.Run("string content", func(t *testing.T) {
		path := writeTranscript(t, userLine("2026-12-12T10:00:00Z", `"Work on beads-zun.3 please"`))
		figs, _ := ReadFigures(path)
		if figs.Prompt != "Work on beads-zun.3 please" {
			t.Errorf("Prompt = %q", figs.Prompt)
		}
	})
	t.Run("text blocks are joined by a newline", func(t *testing.T) {
		path := writeTranscript(t, userLine("2026-12-12T10:00:00Z",
			`[{"type":"text","text":"first"},{"type":"image","source":{}},{"type":"text","text":"second"}]`))
		figs, _ := ReadFigures(path)
		if figs.Prompt != "first\nsecond" {
			t.Errorf("Prompt = %q", figs.Prompt)
		}
	})
	t.Run("the first user line wins", func(t *testing.T) {
		path := writeTranscript(t,
			userLine("2026-12-12T10:00:00Z", `"first"`),
			userLine("2026-12-12T10:00:01Z", `"second"`))
		figs, _ := ReadFigures(path)
		if figs.Prompt != "first" {
			t.Errorf("Prompt = %q", figs.Prompt)
		}
	})
}

func TestReadFiguresNoUsageGivesNilUsage(t *testing.T) {
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00Z", `"go"`),
		`{"type":"assistant","timestamp":"2026-12-12T10:00:01Z","message":{"model":"m","content":[]}}`,
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Usage != nil {
		t.Errorf("Usage = %+v, want nil", *figs.Usage)
	}
}

func TestReadFiguresMissingFileIsAnError(t *testing.T) {
	if _, err := ReadFigures(filepath.Join(t.TempDir(), "nope.jsonl")); err == nil {
		t.Fatal("want an error for a missing file")
	}
}

func TestReadFiguresSkipsATrailingSyntheticLine(t *testing.T) {
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00Z", `"go"`),
		assistantLine("2026-12-12T10:00:01Z", "claude-real", usageA, `[]`),
		assistantLine("2026-12-12T10:00:02Z", "<synthetic>", `{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}`, `[{"type":"text","text":"API Error"}]`),
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Usage == nil || figs.Usage.Total() != 32407 || figs.Model != "claude-real" {
		t.Errorf("Usage/Model = %+v / %q, want the real turn", figs.Usage, figs.Model)
	}
}

func TestReadFiguresParsesAOneMiBLine(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00Z", `"go"`),
		fmt.Sprintf(`{"type":"user","timestamp":"2026-12-12T10:00:01Z","message":{"content":[{"type":"tool_result","content":%q}]}}`, big),
		assistantLine("2026-12-12T10:00:02Z", "m", usageA, `[]`),
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Usage == nil || figs.Usage.Total() != 32407 {
		t.Errorf("Usage after a 1 MiB line = %+v", figs.Usage)
	}
}

func TestReadFiguresSkipsUndecodableLines(t *testing.T) {
	path := writeTranscript(t,
		userLine("2026-12-12T10:00:00Z", `"go"`),
		`{"type":"assistant", this is not json`,
		``,
		`[1,2,3]`,
		`{"type":"assistant","timestamp":"2026-12-12T10:00:01Z","message":"a string, not an object"}`,
		assistantLine("2026-12-12T10:00:02Z", "m", usageA, `[]`),
	)
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Usage == nil || figs.Usage.Total() != 32407 {
		t.Errorf("Usage = %+v", figs.Usage)
	}
	if figs.Prompt != "go" {
		t.Errorf("Prompt = %q", figs.Prompt)
	}
}

func TestReadFiguresLastLineWithoutNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.jsonl")
	body := userLine("2026-12-12T10:00:00Z", `"go"`) + "\n" + assistantLine("2026-12-12T10:00:01Z", "m", usageA, `[]`)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	figs, err := ReadFigures(path)
	if err != nil {
		t.Fatal(err)
	}
	if figs.Usage == nil {
		t.Error("the final line without a newline was dropped")
	}
}

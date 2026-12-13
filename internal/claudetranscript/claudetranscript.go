// Package claudetranscript reads the few figures bd records from a Claude Code
// subagent transcript: the prompt the agent was given, the token usage of its
// last model turn, how many distinct tools it called, and how long it ran.
//
// A transcript is a JSONL file with one event per line. Its format belongs to
// Claude Code and is not a contract, so this package is deliberately tolerant:
// it keeps minimal structs, ignores every field it does not know, skips a line
// it cannot decode, and reports a missing figure as absent (a nil Usage, a nil
// Minutes) instead of failing. ReadFigures errors only when the file itself
// cannot be read.
package claudetranscript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"time"
)

// syntheticModel is the model name Claude Code writes on assistant lines it
// fabricates itself (API errors, interruptions). Their usage is all zeros, so
// counting one as "the last turn" would record 0 tokens.
const syntheticModel = "<synthetic>"

// Usage is the token usage of one model turn, under the Anthropic field names.
type Usage struct {
	InputTokens              int64 `json:"input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
}

// Total is input + cache creation + cache read + output, the figure Claude
// Code reports as a subagent's tokens.
func (u Usage) Total() int64 {
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens + u.OutputTokens
}

// Figures is what ReadFigures extracts from one transcript.
type Figures struct {
	// Prompt is the text of the first user line, the prompt the agent was given.
	Prompt string
	// Usage is the usage of the last non-synthetic assistant line that carries
	// one. Claude Code writes a running total, so it is also the total over every
	// resume of the agent. Nil when no assistant line carries usage.
	Usage *Usage
	// Model is the model of that same line.
	Model string
	// ToolUses counts the distinct tool_use blocks in assistant content. The same
	// block repeats on every content-block line of one turn, so blocks are
	// counted by id. A block with no id cannot be matched and counts once per
	// appearance.
	ToolUses int
	// Minutes is the span from the first to the last parseable timestamp,
	// rounded to 0.1. Nil when no timestamp parses.
	Minutes *float64
}

// line is the part of a transcript line this package looks at. Message stays
// raw so that a line whose "message" is not an object (a format drift, or an
// event type with another shape) still contributes its timestamp.
type line struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
}

type message struct {
	Model   string          `json:"model"`
	Usage   *Usage          `json:"usage"`
	Content json.RawMessage `json:"content"`
}

type contentBlock struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Text string `json:"text"`
}

// ReadFigures reads the transcript at path. It returns an error only when the
// file cannot be opened or read; a transcript with no usable lines yields
// zero-valued Figures with a nil Usage.
//
// Lines are read with bufio.Reader.ReadBytes rather than a Scanner: a tool
// result line can run to megabytes, past any token cap a Scanner imposes.
func ReadFigures(path string) (Figures, error) {
	f, err := os.Open(path)
	if err != nil {
		return Figures{}, err
	}
	defer f.Close()

	var figs Figures
	var havePrompt, haveTime bool
	var first, last time.Time
	var anonymous int
	toolIDs := map[string]struct{}{}
	r := bufio.NewReader(f)
	for {
		raw, readErr := r.ReadBytes('\n')
		if raw = bytes.TrimSpace(raw); len(raw) > 0 {
			var l line
			if json.Unmarshal(raw, &l) == nil {
				if ts, ok := parseTimestamp(l.Timestamp); ok {
					if !haveTime || ts.Before(first) {
						first = ts
					}
					if !haveTime || ts.After(last) {
						last = ts
					}
					haveTime = true
				}
				switch l.Type {
				case "user":
					if !havePrompt {
						if text, ok := userPrompt(l.Message); ok {
							figs.Prompt = text
							havePrompt = true
						}
					}
				case "assistant":
					var m message
					if json.Unmarshal(l.Message, &m) == nil {
						if m.Usage != nil && m.Model != syntheticModel {
							u := *m.Usage
							figs.Usage = &u
							figs.Model = m.Model
						}
						for _, b := range blocks(m.Content) {
							if b.Type != "tool_use" {
								continue
							}
							if b.ID == "" {
								anonymous++
								continue
							}
							toolIDs[b.ID] = struct{}{}
						}
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return Figures{}, readErr
		}
	}

	figs.ToolUses = len(toolIDs) + anonymous
	if haveTime {
		mins := math.Round(last.Sub(first).Minutes()*10) / 10
		figs.Minutes = &mins
	}
	return figs, nil
}

// parseTimestamp accepts RFC 3339 with or without fractional seconds.
func parseTimestamp(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// userPrompt extracts the text of a user message: its content is either a
// string or an array of blocks, whose text blocks are joined by a newline.
func userPrompt(raw json.RawMessage) (string, bool) {
	var m message
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil || len(m.Content) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s, true
	}
	var parts []string
	for _, b := range blocks(m.Content) {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n"), true
}

// blocks decodes a content array, dropping any element that is not an object.
func blocks(raw json.RawMessage) []contentBlock {
	if len(raw) == 0 {
		return nil
	}
	var elems []json.RawMessage
	if json.Unmarshal(raw, &elems) != nil {
		return nil
	}
	out := make([]contentBlock, 0, len(elems))
	for _, e := range elems {
		var b contentBlock
		if json.Unmarshal(e, &b) == nil {
			out = append(out, b)
		}
	}
	return out
}

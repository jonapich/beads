package main

// agent_surface.go holds the shared vocabulary of the agent-memory surface:
// stages, typed links, kinded comments and claim records. None of it adds a
// schema column. Stages, links and claim records live in issue metadata under
// the keys below, and a comment's kind rides in a header line of its text, so
// every one of them survives export, import and federation unchanged.
//
// Metadata layout (keys must match storage.ValidateMetadataKey, so no hyphens):
//
//	stage               current stage name, e.g. "code"
//	stage_changed_at    RFC3339 UTC time of the last stage change
//	stage_at.<stage>    RFC3339 UTC time the issue last entered <stage>
//	link.<kind>         [{"url","note","at","by"}], dropped when empty
//	claim.session       session that made the last --claim
//	claim.at            RFC3339 UTC time of the last --claim
//	wait                link kind a question waits on before the user can answer
//	                    (one of link.kinds: mock, capture, build, artifact...)
//	wait_note           short free text saying what exactly; unset when not given
//	wait_at             RFC3339 UTC time bd update --wait-on set the wait
//	wait_by             actor that set the wait
//	choices             [{"key","text","recommended"}], 2 to 8 answers a question offers
//	free_text           true when the question is answered in prose (see choices.go)
//
// The four wait keys are set together by bd update --wait-on and dropped
// together by bd update --clear-wait, or by bd link add of the same kind. A
// question with no wait key is ready to answer.

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/config"
)

const (
	metaStage          = "stage"
	metaStageChangedAt = "stage_changed_at"
	metaStageAtPrefix  = "stage_at."
	metaLinkPrefix     = "link."
	metaClaimSession   = "claim.session"
	metaClaimAt        = "claim.at"
	metaWait           = "wait"
	metaWaitNote       = "wait_note"
	metaWaitAt         = "wait_at"
	metaWaitBy         = "wait_by"

	// commentKindHeader starts the first line of a kinded comment's text.
	commentKindHeader = "bd-kind: "

	// commentKindUser marks a comment that carries the user's own words.
	commentKindUser = "user"
)

// Config keys (yaml-only, see config.YamlOnlyKeys).
const (
	cfgStageValues        = "stage.values"
	cfgLinkKinds          = "link.kinds"
	cfgAwaitingUserLabels = "awaiting_user.labels"
	cfgReadyExcludeLabels = "ready.exclude_labels"
)

var (
	defaultLinkKinds = []string{"mock", "artifact", "capture", "build", "commit", "doc"}
	// defaultAwaitingUserLabels: needs-decision is answerable from the text,
	// needs-spec needs the feature defined first, needs-design needs the user to
	// look at something, needs-playtest needs the user to play a build.
	defaultAwaitingUserLabels = []string{"needs-decision", "needs-spec", "needs-design", "needs-playtest"}
	// readyToJudgeLinkKinds are the link kinds that make an awaiting-user
	// issue "ready to judge": there is something for the human to look at.
	readyToJudgeLinkKinds = []string{"mock", "artifact", "capture"}
	// waitMetadataKeys are the four keys a wait is made of.
	waitMetadataKeys = []string{metaWait, metaWaitNote, metaWaitAt, metaWaitBy}

	agentNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

	// commentKindRe is agentNameRe plus a hyphen after the first character, so
	// a comment kind can be code-review. Stages and link kinds keep agentNameRe.
	commentKindRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
)

// configList reads a list-valued config key in either YAML-list or
// comma-separated form, falling back to def when unset.
func configList(key string, def []string) []string {
	var out []string
	for _, entry := range config.GetStringSlice(key) {
		for _, part := range strings.Split(entry, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	if len(out) == 0 {
		return def
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// validateStage checks a stage name against stage.values when it is set, and
// against the metadata key alphabet otherwise.
func validateStage(stage string) error {
	if !agentNameRe.MatchString(stage) {
		return fmt.Errorf("invalid stage %q: must match %s", stage, agentNameRe.String())
	}
	if allowed := configList(cfgStageValues, nil); len(allowed) > 0 && !containsString(allowed, stage) {
		return fmt.Errorf("invalid stage %q: %s allows %s", stage, cfgStageValues, strings.Join(allowed, ", "))
	}
	return nil
}

// stageMetadataEdits returns the --set-metadata pairs a stage change writes.
func stageMetadataEdits(stage string, now time.Time) []string {
	ts := now.UTC().Format(time.RFC3339)
	return []string{
		metaStage + "=" + stage,
		metaStageChangedAt + "=" + ts,
		metaStageAtPrefix + stage + "=" + ts,
	}
}

// claimMetadataEdits returns the --set-metadata pairs a --claim by session
// writes.
func claimMetadataEdits(session string, now time.Time) []string {
	return []string{
		metaClaimSession + "=" + session,
		metaClaimAt + "=" + now.UTC().Format(time.RFC3339),
	}
}

// waitMetadataEdits returns the --set-metadata pairs and the --unset-metadata
// keys a wait on a link kind writes. The note key is unset when no note is
// given, so a new wait never keeps the previous wait's note.
func waitMetadataEdits(kind, note, actor string, now time.Time) (set, unset []string) {
	set = []string{
		metaWait + "=" + kind,
		metaWaitAt + "=" + now.UTC().Format(time.RFC3339),
		metaWaitBy + "=" + actor,
	}
	if note != "" {
		set = append(set, metaWaitNote+"="+note)
	} else {
		unset = []string{metaWaitNote}
	}
	return set, unset
}

// issueWait returns the wait recorded on the issue: the link kind it waits on
// (empty when it is not waiting), the note, when it was set and by whom.
func issueWait(meta json.RawMessage) (kind, note, at, by string) {
	return waitFromMap(metadataMap(meta))
}

// waitFromMap is issueWait on already decoded metadata.
func waitFromMap(m map[string]json.RawMessage) (kind, note, at, by string) {
	get := func(key string) string {
		if v, ok := m[key]; ok {
			return metadataString(v)
		}
		return ""
	}
	return get(metaWait), get(metaWaitNote), get(metaWaitAt), get(metaWaitBy)
}

// agentUpdateMetadataEdits turns bd update's --stage, --wait-on, --clear-wait,
// and --claim with a known session, into extra --set-metadata pairs and
// --unset-metadata keys. Both routes of bd update append them to the user's own
// lists, so they land in the same patch.
func agentUpdateMetadataEdits(cmd *cobra.Command) (set, unset []string, err error) {
	stage, claim, unset, err := agentUpdateMetadataEditsSplit(cmd)
	if err != nil {
		return nil, nil, err
	}
	return append(stage, claim...), unset, nil
}

// agentUpdateMetadataEditsSplit is agentUpdateMetadataEdits with the kinds of
// edit kept apart: the stage and wait edits (--stage, --wait-on; set), the keys
// to unset (--clear-wait, and the note a --wait-on without --wait-note drops),
// and the claim attribution (claim.session and claim.at, written beside a
// --claim when a session id is known). The claim pair is attribution only, so a
// caller that must can drop it and still make the claim (see
// updateWithoutClaimAttribution).
func agentUpdateMetadataEditsSplit(cmd *cobra.Command) (stage, claim, unset []string, err error) {
	now := time.Now()
	if cmd.Flags().Changed("stage") {
		s, _ := cmd.Flags().GetString("stage")
		s = strings.TrimSpace(s)
		if err := validateStage(s); err != nil {
			return nil, nil, nil, err
		}
		stage = stageMetadataEdits(s, now)
	}
	waitSet, waitUnset, err := waitFlagEdits(cmd, now)
	if err != nil {
		return nil, nil, nil, err
	}
	stage = append(stage, waitSet...)
	unset = waitUnset
	if isClaim, _ := cmd.Flags().GetBool("claim"); isClaim {
		session, _ := cmd.Flags().GetString("session")
		if session == "" {
			session = os.Getenv("CLAUDE_SESSION_ID")
		}
		if session = strings.TrimSpace(session); session != "" {
			claim = claimMetadataEdits(session, now)
		}
	}
	return stage, claim, unset, nil
}

// waitFlagEdits reads --wait-on, --wait-note and --clear-wait of bd update.
func waitFlagEdits(cmd *cobra.Command, now time.Time) (set, unset []string, err error) {
	waitOn := cmd.Flags().Changed("wait-on")
	waitNote := cmd.Flags().Changed("wait-note")
	if clearWait, _ := cmd.Flags().GetBool("clear-wait"); clearWait {
		if waitOn || waitNote {
			return nil, nil, fmt.Errorf("--clear-wait cannot be combined with --wait-on or --wait-note")
		}
		return nil, append([]string(nil), waitMetadataKeys...), nil
	}
	if waitNote && !waitOn {
		return nil, nil, fmt.Errorf("--wait-note needs --wait-on")
	}
	if !waitOn {
		return nil, nil, nil
	}
	kind, _ := cmd.Flags().GetString("wait-on")
	kind = strings.TrimSpace(kind)
	if err := validateLinkKind(kind); err != nil {
		return nil, nil, err
	}
	note, _ := cmd.Flags().GetString("wait-note")
	set, unset = waitMetadataEdits(kind, strings.TrimSpace(note), currentActor(), now)
	return set, unset, nil
}

// metadataMap decodes issue metadata into raw top-level values. A missing or
// non-object value reads as empty.
func metadataMap(meta json.RawMessage) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if len(meta) == 0 {
		return out
	}
	_ = json.Unmarshal(meta, &out)
	return out
}

// metadataString returns a metadata value as a plain string: a JSON string is
// unquoted, anything else is returned as compact JSON.
func metadataString(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}

// issueStage returns the issue's stage and when it changed, both possibly empty.
func issueStage(meta json.RawMessage) (stage, changedAt string) {
	m := metadataMap(meta)
	if v, ok := m[metaStage]; ok {
		stage = metadataString(v)
	}
	if v, ok := m[metaStageChangedAt]; ok {
		changedAt = metadataString(v)
	}
	return stage, changedAt
}

// typedLink is one entry of a link.<kind> metadata array. Kind is not stored
// in the entry (the key names it) but is filled in on the way out.
//
// Branch and Repo belong to kind commit (bd close --commit): the branch the
// commit was made on, and the git repo it lives in, relative to the tracker's
// project directory ("" is the tracker's own repo). Entries round-trip through
// this struct on every bd link add and rm, so a field it lacked would be
// dropped from the entry on the next edit.
type typedLink struct {
	Kind   string `json:"kind,omitempty"`
	URL    string `json:"url"`
	Note   string `json:"note,omitempty"`
	At     string `json:"at,omitempty"`
	By     string `json:"by,omitempty"`
	Branch string `json:"branch,omitempty"`
	Repo   string `json:"repo,omitempty"`
}

func validateLinkKind(kind string) error {
	if !agentNameRe.MatchString(kind) {
		return fmt.Errorf("invalid link kind %q: must match %s", kind, agentNameRe.String())
	}
	if allowed := configList(cfgLinkKinds, defaultLinkKinds); !containsString(allowed, kind) {
		return fmt.Errorf("invalid link kind %q: %s allows %s", kind, cfgLinkKinds, strings.Join(allowed, ", "))
	}
	return nil
}

// issueLinks returns every typed link on the issue, ordered by kind and then
// by insertion order within a kind.
func issueLinks(meta json.RawMessage) []typedLink {
	m := metadataMap(meta)
	kinds := make([]string, 0)
	for key := range m {
		if strings.HasPrefix(key, metaLinkPrefix) {
			kinds = append(kinds, strings.TrimPrefix(key, metaLinkPrefix))
		}
	}
	sort.Strings(kinds)
	var out []typedLink
	for _, kind := range kinds {
		for _, l := range linksOfKind(m, kind) {
			l.Kind = kind
			out = append(out, l)
		}
	}
	return out
}

func linksOfKind(m map[string]json.RawMessage, kind string) []typedLink {
	raw, ok := m[metaLinkPrefix+kind]
	if !ok {
		return nil
	}
	var links []typedLink
	if err := json.Unmarshal(raw, &links); err != nil {
		return nil
	}
	for i := range links {
		links[i].Kind = ""
	}
	return links
}

func hasLinkOfKind(meta json.RawMessage, kinds ...string) bool {
	m := metadataMap(meta)
	for _, kind := range kinds {
		if len(linksOfKind(m, kind)) > 0 {
			return true
		}
	}
	return false
}

// splitCommentKind separates a kinded comment's header from its body. A
// comment without the header has kind "" and its whole text as body.
func splitCommentKind(text string) (kind, body string) {
	if !strings.HasPrefix(text, commentKindHeader) {
		return "", text
	}
	rest := text[len(commentKindHeader):]
	line, body, _ := strings.Cut(rest, "\n")
	kind = strings.TrimSpace(line)
	if !commentKindRe.MatchString(kind) {
		return "", text
	}
	return kind, body
}

// joinCommentKind builds the stored text of a kinded comment.
func joinCommentKind(kind, body string) string {
	return commentKindHeader + kind + "\n" + body
}

// commentData returns a kinded comment body as JSON: parsed when it is valid
// JSON, otherwise as a JSON string.
func commentData(body string) json.RawMessage {
	trimmed := strings.TrimSpace(body)
	if trimmed != "" && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	b, _ := json.Marshal(body)
	return b
}

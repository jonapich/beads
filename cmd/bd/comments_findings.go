package main

// comments_findings.go: the review register, `bd comments <id> --findings`.
//
// Review findings and the lead's triage decisions are kinded comments whose
// body is a JSON record (kinds review and code-review for findings, triage for
// decisions). Storage is append-only, like the tokens kind: nothing is edited,
// and the register (what is open, fixed or dropped, by round) is a read-time
// fold over the bead's comments. Two reviewers append without touching each
// other, and the history of every finding is the list of comments that
// mention it. The shapes, the validation and the fold rules are documented
// word for word in docs/workflows/review-register.md; bv folds the same
// comments itself and must stay identical to foldFindings.
//
// A comment of these kinds whose body is prose (or JSON that is not a record)
// is not validated by validateReviewRecord and the fold ignores it, except that
// a review or code-review one is counted in unstructured_reviews. Such a
// comment is no longer accepted when it is added: registerPreflight refuses it
// (and a confirmed / still_open / decision id that names no raised finding)
// unless review.register-check is warn or none. Comments stored before that
// check keep folding as before.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

// cfgReviewRegisterCheck is what a write of the review, code-review or triage
// kinds does when the register cannot use it (a body that is not a register
// record, or an id that names no raised finding).
const cfgReviewRegisterCheck = "review.register-check" // error (default) | warn | none

// The comment kinds of the register.
const (
	reviewKind     = "review"
	codeReviewKind = "code-review"
	triageKind     = "triage"
)

// Finding statuses.
const (
	findingOpen    = "open"
	findingFixed   = "fixed"
	findingDropped = "dropped"
)

// Triage decisions.
const (
	decisionFix   = "fix"
	decisionDrop  = "drop"
	decisionFixed = "fixed"
)

// History events of a finding.
const (
	eventRaised    = "raised"
	eventConfirmed = "confirmed"
	eventStillOpen = "still_open"
)

const severityWant = "want blocking, should-fix or nit"

var (
	// findingIDRe is the shape of a finding id: R1-3, C4, A2-1.
	findingIDRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-?[0-9]+(-[0-9]+)?$`)
	// findingIDRoundRe finds the round in an id that has two numbers (R2-1 is
	// round 2); an id with one number (C3) says nothing about its round.
	findingIDRoundRe = regexp.MustCompile(`^[A-Za-z]+-?([0-9]+)-[0-9]+$`)
	lineDigitsRe     = regexp.MustCompile(`^[0-9]+$`)
)

func isFindingKind(kind string) bool { return kind == reviewKind || kind == codeReviewKind }

// jsonObject parses s as a JSON object; ok is false for prose and for any
// other JSON value.
func jsonObject(s string) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(s)), &obj) != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

// jsonField returns a present, non-null field.
func jsonField(obj map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	raw, ok := obj[key]
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return nil, false
	}
	return raw, true
}

// jsonArray decodes raw as an array of raw values.
func jsonArray(raw json.RawMessage) ([]json.RawMessage, bool) {
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil || arr == nil {
		return nil, false
	}
	return arr, true
}

// rawString reads a string field (no coercion), trimmed.
func rawString(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return strings.TrimSpace(s), true
}

// jsonLine reads a line number: a whole number from 1 to 2^31-1, given as a
// JSON number or as a string of digits (normalised to the number). The same
// bound holds on both paths, and in bv.
func jsonLine(raw json.RawMessage) (int, bool) {
	if n, ok := wholeJSONNumber(raw); ok {
		return int(n), n >= 1 && n < 1<<31
	}
	if s, ok := rawString(raw); ok && lineDigitsRe.MatchString(s) {
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= 1 && n < 1<<31
	}
	return 0, false
}

// validateReviewRecord checks the body of a comment about to be stored with
// kind review, code-review or triage. Only a JSON object that is a record is
// checked (see the doc): prose, non-object JSON, an object with none of the
// record's arrays, and every other kind pass untouched. Unknown fields pass.
func validateReviewRecord(kind, body string) error {
	if !isFindingKind(kind) && kind != triageKind {
		return nil
	}
	obj, ok := jsonObject(body)
	if !ok {
		return nil
	}
	keys := []string{"findings", "confirmed", "still_open"}
	if kind == triageKind {
		keys = []string{"decisions"}
	}
	isRecord := false
	for _, k := range keys {
		if _, ok := jsonField(obj, k); ok {
			isRecord = true
		}
	}
	if !isRecord {
		return nil
	}
	fail := func(format string, a ...any) error {
		return fmt.Errorf("invalid %s record: %s", kind, fmt.Sprintf(format, a...))
	}
	if raw, ok := jsonField(obj, "round"); ok {
		if n, ok := wholeJSONNumber(raw); !ok || n < 1 || n >= 1<<31 {
			return fail("round %s (want a whole number >= 1)", strings.TrimSpace(string(raw)))
		}
	}
	arrays := map[string][]json.RawMessage{}
	for _, k := range keys {
		raw, ok := jsonField(obj, k)
		if !ok {
			continue
		}
		arr, ok := jsonArray(raw)
		if !ok {
			return fail("%s must be an array", k)
		}
		arrays[k] = arr
	}
	if kind == triageKind {
		return validateDecisions(arrays["decisions"], fail)
	}
	if err := validateFindings(arrays["findings"], fail); err != nil {
		return err
	}
	for _, k := range []string{"confirmed", "still_open"} {
		for i, raw := range arrays[k] {
			if _, err := idOfRef(raw); err != nil {
				return fail("%s #%d: %v", k, i+1, err)
			}
		}
	}
	return nil
}

// checkFindingID returns the id, or an error that names what is wrong.
func checkFindingID(raw json.RawMessage, present bool) (string, error) {
	if !present {
		return "", fmt.Errorf("id is required")
	}
	id, ok := rawString(raw)
	if !ok || id == "" {
		return "", fmt.Errorf("id is required")
	}
	return id, checkIDShape(id)
}

func checkIDShape(id string) error {
	if !findingIDRe.MatchString(id) {
		return fmt.Errorf("id %q (want a letter prefix and a number, like R1-3, C4 or A2-1)", id)
	}
	return nil
}

// idOfRef reads a confirmed / still_open entry: an id string, or an object
// with an id.
func idOfRef(raw json.RawMessage) (string, error) {
	if s, ok := rawString(raw); ok {
		if s == "" {
			return "", fmt.Errorf("id is required")
		}
		return s, checkIDShape(s)
	}
	obj, ok := jsonObject(string(raw))
	if !ok {
		return "", fmt.Errorf("want an id string or an object with an id")
	}
	idRaw, present := jsonField(obj, "id")
	return checkFindingID(idRaw, present)
}

func validateFindings(items []json.RawMessage, fail func(string, ...any) error) error {
	seen := map[string]bool{}
	for i, raw := range items {
		obj, ok := jsonObject(string(raw))
		if !ok {
			return fail("finding #%d is not an object", i+1)
		}
		idRaw, present := jsonField(obj, "id")
		id, err := checkFindingID(idRaw, present)
		if err != nil {
			return fail("finding #%d: %v", i+1, err)
		}
		if seen[id] {
			return fail("finding %s: id is used twice in this record", id)
		}
		seen[id] = true
		sev, present := jsonField(obj, "severity")
		s, isString := rawString(sev)
		switch {
		case !present:
			return fail("finding %s: severity is required (%s)", id, severityWant)
		case !isString || !validSeverity(s):
			return fail("finding %s: severity %s (%s)", id, strings.TrimSpace(string(sev)), severityWant)
		}
		sum, _ := jsonField(obj, "summary")
		if s, ok := rawString(sum); !ok || s == "" {
			return fail("finding %s: summary is required", id)
		}
		if file, ok := jsonField(obj, "file"); ok {
			if _, isString := rawString(file); !isString {
				return fail("finding %s: file must be a string", id)
			}
		}
		if line, ok := jsonField(obj, "line"); ok {
			if _, ok := jsonLine(line); !ok {
				return fail("finding %s: line %s (want a whole number >= 1)", id, strings.TrimSpace(string(line)))
			}
		}
	}
	return nil
}

func validateDecisions(items []json.RawMessage, fail func(string, ...any) error) error {
	for i, raw := range items {
		obj, ok := jsonObject(string(raw))
		if !ok {
			return fail("decision #%d is not an object", i+1)
		}
		idRaw, present := jsonField(obj, "id")
		id, err := checkFindingID(idRaw, present)
		if err != nil {
			return fail("decision #%d: %v", i+1, err)
		}
		dRaw, present := jsonField(obj, "decision")
		d, isString := rawString(dRaw)
		if !present || !isString || (d != decisionFix && d != decisionDrop && d != decisionFixed) {
			shown := "is required"
			if present {
				shown = strings.TrimSpace(string(dRaw))
			}
			return fail("decision %s: decision %s (want fix, drop or fixed)", id, shown)
		}
		reasonRaw, hasReason := jsonField(obj, "reason")
		reason, reasonIsString := rawString(reasonRaw)
		if hasReason && !reasonIsString {
			return fail("decision %s: reason must be a string", id)
		}
		if d == decisionDrop && reason == "" {
			return fail("decision %s: a drop needs a reason", id)
		}
	}
	return nil
}

func validSeverity(s string) bool { return s == "blocking" || s == "should-fix" || s == "nit" }

// reviewRegisterCheck is the policy for a review, code-review or triage comment
// the register cannot use: error (the default, and what an unknown value
// reads as) refuses it, warn stores it with a warning, none stores it silently.
func reviewRegisterCheck() string {
	switch mode := strings.ToLower(strings.TrimSpace(config.GetString(cfgReviewRegisterCheck))); mode {
	case "warn", "none":
		return mode
	}
	return "error"
}

// jsonSyntaxWhere describes a JSON parse error of body with the line and column
// it stopped at, so the position maps onto what the author wrote. An error
// that is not a syntax error is returned as it reads.
func jsonSyntaxWhere(body string, err error) string {
	var se *json.SyntaxError
	if !errors.As(err, &se) {
		return err.Error()
	}
	// Offset counts the bytes read, so the byte at fault is the one before it;
	// a body that ends too soon points just past its last byte.
	idx := int(se.Offset) - 1
	if strings.HasPrefix(se.Error(), "unexpected end") {
		idx = len(body)
	}
	idx = max(0, min(idx, len(body)))
	line := strings.Count(body[:idx], "\n") + 1
	col := utf8.RuneCountInString(body[strings.LastIndex(body[:idx], "\n")+1:idx]) + 1
	return fmt.Sprintf("%s at line %d, column %d", se.Error(), line, col)
}

// jsonTypeName names the JSON type of a decoded value.
func jsonTypeName(v any) string {
	switch v.(type) {
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return "object"
}

// checkRegisterBody is the strict layer on top of validateReviewRecord: the
// body of a comment of kind review, code-review or triage must be one JSON
// object that is a register record, the shape the fold reads. Prose, other
// JSON, trailing data and an object with none of the record's arrays all land
// in unstructured_reviews (or nowhere), so they are refused when written. The
// body is parsed as given, so the position it reports is the author's.
func checkRegisterBody(kind, body string) error {
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return fmt.Errorf("kind %s takes one JSON object (a register record); the body is not JSON: %s", kind, jsonSyntaxWhere(body, err))
	}
	if _, isObject := v.(map[string]any); !isObject {
		return fmt.Errorf("kind %s takes one JSON object (a register record); the body is a JSON %s", kind, jsonTypeName(v))
	}
	obj, _ := jsonObject(body)
	if kind == triageKind {
		if raw, ok := jsonField(obj, "decisions"); !ok || !isJSONArray(raw) {
			return fmt.Errorf("kind %s takes a register record: the object has no decisions array", kind)
		}
		return nil
	}
	for _, k := range []string{"findings", "confirmed", "still_open"} {
		if raw, ok := jsonField(obj, k); ok && isJSONArray(raw) {
			return nil
		}
	}
	return fmt.Errorf("kind %s takes a register record: the object has none of findings, confirmed or still_open (a %s with no findings says \"findings\": [])", kind, kind)
}

func isJSONArray(raw json.RawMessage) bool {
	_, ok := jsonArray(raw)
	return ok
}

// registerRef is one id of a record that points at a finding raised earlier.
type registerRef struct{ label, id string }

// registerRefs lists the ids a record being added must find already raised:
// a review's confirmed and still_open, a triage's decisions. A review's own
// findings are never refs (raising a new id, or re-raising an old one to
// update it, stays free).
func registerRefs(kind, body string) []registerRef {
	rec, ok := parseReviewRecord(kind, body)
	if !ok {
		return nil
	}
	var refs []registerRef
	for _, e := range rec.confirmed {
		refs = append(refs, registerRef{"confirmed", e.id})
	}
	for _, e := range rec.stillOpen {
		refs = append(refs, registerRef{"still_open", e.id})
	}
	for _, e := range rec.decisions {
		refs = append(refs, registerRef{"decision", e.id})
	}
	return refs
}

// raisedFindings lists, in order, the ids of the findings entries of the
// comments that fold as a review or code-review record: the rows foldFindings
// marks raised. Triage comments and ids seen only in a confirmed, still_open or
// decision (orphans) never count. unreadable counts the review and code-review
// comments that are not a record.
func raisedFindings(comments []findingComment) (ids []string, set map[string]bool, unreadable int) {
	set = map[string]bool{}
	for _, c := range comments {
		kind, body := splitCommentKind(c.Text)
		if !isFindingKind(kind) {
			continue
		}
		rec, ok := parseReviewRecord(kind, body)
		if !ok {
			unreadable++
			continue
		}
		for _, e := range rec.findings {
			if !set[e.id] {
				set[e.id] = true
				ids = append(ids, e.id)
			}
		}
	}
	return ids, set, unreadable
}

// maxRaisedListed caps the raised ids an error lists.
const maxRaisedListed = 20

// unknownRefsError is nil when every ref names a finding raised in comments
// (the bead's comments before the one being added); otherwise it names every
// ref that does not, once each, in record order.
func unknownRefsError(kind, issueID string, refs []registerRef, comments []findingComment) error {
	raised, set, unreadable := raisedFindings(comments)
	var bad []string
	seen := map[registerRef]bool{}
	for _, r := range refs {
		if set[r.id] || seen[r] {
			continue
		}
		seen[r] = true
		bad = append(bad, r.label+" "+r.id)
	}
	if len(bad) == 0 {
		return nil
	}
	verb := "name"
	if len(bad) == 1 {
		verb = "names"
	}
	where := fmt.Sprintf("no finding is raised on %s yet", issueID)
	if len(raised) > 0 {
		list := strings.Join(raised[:min(len(raised), maxRaisedListed)], ", ")
		if len(raised) > maxRaisedListed {
			list += ", ..."
		}
		where = "raised: " + list
	}
	msg := fmt.Sprintf("invalid %s record: %s %s no finding raised on %s (%s)", kind, strings.Join(bad, ", "), verb, issueID, where)
	if len(raised) == 0 && unreadable > 0 {
		msg += fmt.Sprintf("; its %s cannot be read as a register record, so post the review again as a JSON record first", countNoun(unreadable, "review comment"))
	}
	return errors.New(msg)
}

// registerPreflight checks the FINAL stored text of a comment about to be
// added to issueID, on both write routes (addCommentDirect and
// addCommentProxied), so a header typed into plain text is covered too. Only
// the kinds review, code-review and triage are looked at. review.register-check
// none returns at once; otherwise validateReviewRecord runs as it always did,
// then checkRegisterBody and the ids check, which error refuses and warn only
// reports.
//
// The ids check reads the bead's comments in a transaction of its own and the
// write is another. That is safe: comments are append-only, so the raised set
// only grows, and the worst case is a false refusal when a raise lands in
// between, which a retry passes.
func registerPreflight(ctx context.Context, reader func() (issueops.Reader, error), issueID, text string) error {
	kind, body := splitCommentKind(text)
	if !isFindingKind(kind) && kind != triageKind {
		return nil
	}
	mode := reviewRegisterCheck()
	if mode == "none" {
		return nil
	}
	if err := validateReviewRecord(kind, body); err != nil {
		return err
	}
	refuse := func(err error) error {
		if mode == "warn" {
			fmt.Fprintf(os.Stderr, "warning: %v (stored anyway: %s is warn)\n", err, cfgReviewRegisterCheck) //nolint:gosec // G705: stderr, not a browser context
			return nil
		}
		return err
	}
	if err := checkRegisterBody(kind, body); err != nil {
		return refuse(err)
	}
	refs := registerRefs(kind, body)
	if len(refs) == 0 {
		return nil // a pure raise reads nothing
	}
	rd, err := reader()
	if err != nil {
		return err
	}
	details, err := rd.Get(ctx, issueops.GetRequest{ID: issueID, IncludeComments: true, BriefDeps: true})
	if err != nil {
		return err
	}
	if details == nil {
		return fmt.Errorf("%s not found", issueID)
	}
	if err := unknownRefsError(kind, issueID, refs, toFindingComments(details.Comments)); err != nil {
		return refuse(err)
	}
	return nil
}

// findingComment is one comment of the bead, as the fold reads it.
type findingComment struct {
	Text      string
	Author    string
	CreatedAt time.Time
}

// findingEvent is one line of a finding's history.
type findingEvent struct {
	At     string `json:"at"`
	Author string `json:"author"`
	Kind   string `json:"kind"`
	Event  string `json:"event"`
	Note   string `json:"note,omitempty"`
}

// reviewFinding is one row of the register.
type reviewFinding struct {
	ID        string         `json:"id"`
	Round     int            `json:"round"`
	Severity  string         `json:"severity"`
	File      string         `json:"file,omitempty"`
	Line      int            `json:"line,omitempty"`
	Summary   string         `json:"summary"`
	Fix       string         `json:"fix,omitempty"`
	Kind      string         `json:"kind"`
	Author    string         `json:"author"`
	RaisedAt  string         `json:"raised_at"`
	Status    string         `json:"status"`
	Decision  string         `json:"decision,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	DecidedBy string         `json:"decided_by,omitempty"`
	DecidedAt string         `json:"decided_at,omitempty"`
	History   []findingEvent `json:"history"`
}

type findingCounts struct {
	Open    int `json:"open"`
	Fixed   int `json:"fixed"`
	Dropped int `json:"dropped"`
}

type findingRound struct {
	Round int `json:"round"`
	findingCounts
}

// findingsReport is the --json shape of `bd comments <id> --findings`.
type findingsReport struct {
	IssueID string        `json:"issue_id"`
	Counts  findingCounts `json:"counts"`
	// OpenBlocking counts the open findings whose severity is blocking or
	// should-fix: the commit gate.
	OpenBlocking        int             `json:"open_blocking"`
	UnstructuredReviews int             `json:"unstructured_reviews"`
	Orphans             int             `json:"orphans"`
	Rounds              []findingRound  `json:"rounds"`
	Findings            []reviewFinding `json:"findings"`
}

// reviewEntry is one decoded entry of a record, before it is applied.
type reviewEntry struct {
	id       string
	finding  *reviewFinding // a findings entry: severity, file, line, summary, fix
	decision string         // a triage decision
	reason   string
	summary  string // a still_open entry given as an object
}

// reviewRecord is one decoded review, code-review or triage comment.
type reviewRecord struct {
	round     int // 0 = the record says none
	findings  []reviewEntry
	confirmed []reviewEntry
	stillOpen []reviewEntry
	decisions []reviewEntry
}

// parseReviewRecord decodes the body of a comment of kind. ok is false when
// the body is not a record of that kind. It is lenient about content (an entry
// without an id is skipped) because comments written before validation, or by
// another tool, must still fold.
func parseReviewRecord(kind, body string) (reviewRecord, bool) {
	var rec reviewRecord
	obj, ok := jsonObject(body)
	if !ok {
		return rec, false
	}
	if raw, ok := jsonField(obj, "round"); ok {
		if n, ok := wholeJSONNumber(raw); ok && n >= 1 && n < 1<<31 {
			rec.round = int(n)
		}
	}
	array := func(key string) ([]json.RawMessage, bool) {
		raw, ok := jsonField(obj, key)
		if !ok {
			return nil, false
		}
		return jsonArray(raw)
	}
	if kind == triageKind {
		items, ok := array("decisions")
		if !ok {
			return rec, false
		}
		for _, raw := range items {
			e, ok := parseEntryObject(raw)
			if !ok {
				continue
			}
			e.decision, _ = fieldString(e.obj, "decision")
			e.reason, _ = fieldString(e.obj, "reason")
			if e.decision == decisionFix || e.decision == decisionDrop || e.decision == decisionFixed {
				rec.decisions = append(rec.decisions, e.reviewEntry)
			}
		}
		return rec, true
	}
	findings, hasFindings := array("findings")
	confirmed, hasConfirmed := array("confirmed")
	stillOpen, hasStillOpen := array("still_open")
	if !hasFindings && !hasConfirmed && !hasStillOpen {
		return rec, false
	}
	for _, raw := range findings {
		e, ok := parseEntryObject(raw)
		if !ok {
			continue
		}
		f := &reviewFinding{}
		f.Severity, _ = fieldString(e.obj, "severity")
		f.File, _ = fieldString(e.obj, "file")
		f.Summary, _ = fieldString(e.obj, "summary")
		f.Fix, _ = fieldString(e.obj, "fix")
		if raw, ok := jsonField(e.obj, "line"); ok {
			// An invalid line (jsonLine says no) is dropped, not kept as the
			// number it half-parsed to; bv shows no line for it either.
			if n, ok := jsonLine(raw); ok {
				f.Line = n
			}
		}
		e.finding = f
		rec.findings = append(rec.findings, e.reviewEntry)
	}
	for _, raw := range confirmed {
		if id := refID(raw); id != "" {
			rec.confirmed = append(rec.confirmed, reviewEntry{id: id})
		}
	}
	for _, raw := range stillOpen {
		e := reviewEntry{id: refID(raw)}
		if obj, ok := jsonObject(string(raw)); ok {
			e.summary, _ = fieldString(obj, "summary")
		}
		if e.id != "" {
			rec.stillOpen = append(rec.stillOpen, e)
		}
	}
	return rec, true
}

type parsedEntry struct {
	reviewEntry
	obj map[string]json.RawMessage
}

// parseEntryObject decodes an object entry that has an id.
func parseEntryObject(raw json.RawMessage) (parsedEntry, bool) {
	obj, ok := jsonObject(string(raw))
	if !ok {
		return parsedEntry{}, false
	}
	idRaw, present := jsonField(obj, "id")
	if !present {
		return parsedEntry{}, false
	}
	id, ok := rawString(idRaw)
	if !ok || id == "" {
		return parsedEntry{}, false
	}
	return parsedEntry{reviewEntry: reviewEntry{id: id}, obj: obj}, true
}

func fieldString(obj map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := jsonField(obj, key)
	if !ok {
		return "", false
	}
	return rawString(raw)
}

// refID reads the id of a confirmed / still_open entry, a string or an object.
func refID(raw json.RawMessage) string {
	if s, ok := rawString(raw); ok {
		return s
	}
	if obj, ok := jsonObject(string(raw)); ok {
		s, _ := fieldString(obj, "id")
		return s
	}
	return ""
}

// idRound is the round an id names: R2-1 is round 2. 0 when it names none.
func idRound(id string) int {
	m := findingIDRoundRe.FindStringSubmatch(id)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// entryRound is the round of a finding first seen in rec: the record's
// round, else the digits of the id, else 1.
func entryRound(rec reviewRecord, id string) int {
	if rec.round > 0 {
		return rec.round
	}
	if n := idRound(id); n > 0 {
		return n
	}
	return 1
}

type findingRow struct {
	reviewFinding
	raised bool // a review record has carried the finding itself
}

// foldFindings builds the register of a bead from its comments, in order.
//
//  1. Comments are read in the bead's order. Records are the JSON-object
//     bodies of kinds review and code-review (with a findings, confirmed or
//     still_open array) and triage (with a decisions array). Other comments
//     are ignored; a review or code-review comment that is not a record counts
//     in unstructured_reviews.
//  2. A finding first seen sets round (the record's round, else the digits
//     after the id's letters, else 1), kind, author, raised_at and status open.
//     A later entry with the same id updates the severity, file, line, summary
//     and fix it carries (newest wins, an omitted field is kept) and never the
//     round.
//  3. Triage fix leaves the status open and records the decision; drop sets
//     dropped; fixed sets fixed.
//  4. A later review's confirmed sets fixed; its still_open sets open (the
//     decision is kept) and adds the summary it carries to the history.
//  5. The newest event wins. A decision or confirmation for an id never raised
//     is kept as an orphan row with the status of the event and an empty
//     summary, and counts in orphans. If the finding is raised afterwards, the
//     row takes the raise's round, kind, author and raised_at and keeps its
//     status.
//  6. Ids are unique per bead, so parallel reviewers use distinct prefixes.
func foldFindings(issueID string, comments []findingComment) findingsReport {
	var rows []*findingRow
	byID := map[string]*findingRow{}
	unstructured := 0

	row := func(id string, round int) *findingRow {
		if r, ok := byID[id]; ok {
			return r
		}
		r := &findingRow{reviewFinding: reviewFinding{ID: id, Round: round, Status: findingOpen, History: []findingEvent{}}}
		byID[id] = r
		rows = append(rows, r)
		return r
	}

	for _, c := range comments {
		kind, body := splitCommentKind(c.Text)
		if !isFindingKind(kind) && kind != triageKind {
			continue
		}
		at := c.CreatedAt.UTC().Format("2006-01-02T15:04:05Z")
		rec, ok := parseReviewRecord(kind, body)
		if !ok {
			if isFindingKind(kind) {
				unstructured++
			}
			continue
		}
		event := func(r *findingRow, ev, note string) {
			r.History = append(r.History, findingEvent{At: at, Author: c.Author, Kind: kind, Event: ev, Note: note})
		}
		for _, e := range rec.findings {
			r := row(e.id, entryRound(rec, e.id))
			if !r.raised {
				r.raised = true
				r.Round = entryRound(rec, e.id)
				r.Kind, r.Author, r.RaisedAt = kind, c.Author, at
			}
			f := e.finding
			setIf(&r.Severity, f.Severity)
			setIf(&r.File, f.File)
			setIf(&r.Summary, f.Summary)
			setIf(&r.Fix, f.Fix)
			if f.Line > 0 {
				r.Line = f.Line
			}
			event(r, eventRaised, "")
		}
		for _, e := range rec.confirmed {
			r := row(e.id, entryRound(rec, e.id))
			r.Status = findingFixed
			event(r, eventConfirmed, "")
		}
		for _, e := range rec.stillOpen {
			r := row(e.id, entryRound(rec, e.id))
			r.Status = findingOpen
			event(r, eventStillOpen, e.summary)
		}
		for _, e := range rec.decisions {
			r := row(e.id, entryRound(rec, e.id))
			switch e.decision {
			case decisionDrop:
				r.Status = findingDropped
			case decisionFixed:
				r.Status = findingFixed
			default:
				r.Status = findingOpen
			}
			r.Decision, r.Reason, r.DecidedBy, r.DecidedAt = e.decision, e.reason, c.Author, at
			event(r, e.decision, e.reason)
		}
	}

	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Round < rows[j].Round })
	rep := findingsReport{
		IssueID:             issueID,
		UnstructuredReviews: unstructured,
		Rounds:              []findingRound{},
		Findings:            []reviewFinding{},
	}
	for _, r := range rows {
		rep.Findings = append(rep.Findings, r.reviewFinding)
		if !r.raised {
			rep.Orphans++
		}
		if n := len(rep.Rounds); n == 0 || rep.Rounds[n-1].Round != r.Round {
			rep.Rounds = append(rep.Rounds, findingRound{Round: r.Round})
		}
		round := &rep.Rounds[len(rep.Rounds)-1]
		switch r.Status {
		case findingFixed:
			rep.Counts.Fixed++
			round.Fixed++
		case findingDropped:
			rep.Counts.Dropped++
			round.Dropped++
		default:
			rep.Counts.Open++
			round.Open++
			if r.Severity == "blocking" || r.Severity == "should-fix" {
				rep.OpenBlocking++
			}
		}
	}
	return rep
}

func setIf(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

func toFindingComments(in []*types.Comment) []findingComment {
	out := make([]findingComment, 0, len(in))
	for _, c := range in {
		if c != nil {
			out = append(out, findingComment{Text: c.Text, Author: c.Author, CreatedAt: c.CreatedAt})
		}
	}
	return out
}

// runCommentsFindings is `bd comments <id> --findings`: the register of that
// bead only, with no descendants.
func runCommentsFindings(ctx context.Context, rawID string) error {
	id, err := resolveLabelTarget(ctx, rawID)
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	rd, err := openIssueReader()
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	details, err := rd.Get(ctx, issueops.GetRequest{ID: id, IncludeComments: true, BriefDeps: true})
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	if details == nil {
		return HandleErrorRespectJSON("%s not found", id)
	}
	rep := foldFindings(id, toFindingComments(details.Comments))
	if jsonOutput {
		return outputJSON(rep)
	}
	printFindingsReport(rep)
	return nil
}

// printFindingsReport renders the register as text, one block per round.
func printFindingsReport(rep findingsReport) {
	total := len(rep.Findings)
	fmt.Printf("%s  %s · %d open (%d blocking/should-fix) · %d fixed · %d dropped\n",
		rep.IssueID, countNoun(total, "finding"), rep.Counts.Open, rep.OpenBlocking, rep.Counts.Fixed, rep.Counts.Dropped)
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	idW, sevW, statusW, locW := 0, 0, 0, 0
	locs := make([]string, len(rep.Findings))
	for i, f := range rep.Findings {
		loc := f.File
		if loc != "" && f.Line > 0 {
			loc += ":" + strconv.Itoa(f.Line)
		}
		locs[i] = dash(loc)
		idW, sevW = max(idW, len(f.ID)), max(sevW, len(dash(f.Severity)))
		statusW, locW = max(statusW, len(f.Status)), max(locW, len(locs[i]))
	}
	round := 0
	for i, f := range rep.Findings {
		if f.Round != round {
			round = f.Round
			fmt.Printf("Round %d\n", round)
		}
		line := fmt.Sprintf("  %-*s  %-*s  %-*s  %-*s  %s", idW, f.ID, sevW, dash(f.Severity), statusW, f.Status, locW, locs[i], f.Summary)
		if f.Status == findingDropped && f.Decision == decisionDrop && f.Reason != "" {
			line += "  (drop: " + f.Reason + ")"
		}
		fmt.Println(strings.TrimRight(line, " "))
	}
	if rep.UnstructuredReviews > 0 {
		fmt.Printf("(%s without structured findings)\n", countNoun(rep.UnstructuredReviews, "review comment"))
	}
	if rep.Orphans > 0 {
		fmt.Printf("(%s decided or confirmed but never raised)\n", countNoun(rep.Orphans, "finding"))
	}
}

package main

// approval.go: a per-project approval gate on new beads.
//
// With config approval.required set, every new bead starts pending the user's
// approval: an agent must not start work the user never asked for. The user
// reviews the pending beads and approves or rejects them.
//
//	bd approval <id>                      show the state
//	bd approval <id>... --approve [--note "..."]
//	bd approval <id>... --reject [--note "reason"]   close it as rejected
//	bd approval <id>... --revise --note "what to change"   send it back to the agent
//	bd approval <id>... --revise --note "..." --wait-on capture   ... and let bd link
//	                                      add of that kind put it back (see link_typed.go)
//	bd approval <id>... --request         mark an open bead pending (also: put a
//	                                      revised bead back in the user's queue)
//	bd create ... --approved              create already approved (see below)
//	bd list --approval pending
//
// State lives in metadata (approval, approval_at, approval_by, approval_note),
// and the needs-approval label tracks "pending" so label views see it too.
// There is no new status and no auto-created gate. The label is the gate:
// bd ready and bd update --claim refuse a bead that carries it, whether or not
// the toggle is still on, so turning the toggle off leaves the beads already
// pending pending until someone approves them.
//
// Which creates are stamped: every create made through bd create (single,
// --file, --graph), bd create's proxied twin, bd q, bd todo add and bd
// create-form, except the exempt ones (approvalExemptOnCreate). --approved is
// accepted on each of them (on --graph it covers the whole plan). bd import,
// formula cooks and the follow-up bd signoff --dispute opens go through other
// doors and are never stamped.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/beads"
	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/remedy"
	"github.com/steveyegge/beads/internal/storage/sqlbuild"
	"github.com/steveyegge/beads/internal/storage/uow"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/ui"
	"github.com/steveyegge/beads/issueops"
)

const (
	metaApproval     = "approval"
	metaApprovalAt   = "approval_at"
	metaApprovalBy   = "approval_by"
	metaApprovalNote = "approval_note"

	// metaApprovalWait records the link kind a --revise --wait-on named. It is
	// the intent that lets bd link add of that kind put the bead back to pending;
	// a wait the agent sets itself (bd update --wait-on) never carries it.
	metaApprovalWait = "approval_wait"

	approvalPending  = "pending"
	approvalApproved = "approved"
	approvalRejected = "rejected"

	// approvalChangesRequested: the user sent the bead back to the agent with a
	// note. It stays open, keeps the needs-approval label and is out of bd ready
	// and --claim like a pending one; the agent revises it and runs --request.
	approvalChangesRequested = "changes_requested"

	labelNeedsApproval = "needs-approval"

	cfgApprovalRequired = "approval.required"

	// approvalAtCreateNote is the note a bead created with --approved carries.
	approvalAtCreateNote = "approved at create"

	// approvedFlagUsage is the --approved help text of the commands that
	// create beads one at a time (bd todo add, bd create-form).
	approvedFlagUsage = "With config approval.required: create the issue already approved (skips the needs-approval stamp); use only when the user asked for this exact issue in their own words. Ignored when approval.required is off"
)

var approvalStates = []string{approvalPending, approvalApproved, approvalRejected, approvalChangesRequested}

// approvalHeld reports whether the state keeps the bead behind the gate (not
// approved, not claimable): pending, or sent back for changes.
func approvalHeld(state string) bool {
	return state == approvalPending || state == approvalChangesRequested
}

// approvalState returns the bead's approval state ("" when none).
func approvalState(meta json.RawMessage) string {
	if v, ok := metadataMap(meta)[metaApproval]; ok {
		return metadataString(v)
	}
	return ""
}

// approvalNote returns the bead's approval note ("" when none).
func approvalNote(meta json.RawMessage) string {
	if v, ok := metadataMap(meta)[metaApprovalNote]; ok {
		return metadataString(v)
	}
	return ""
}

// approvalPatch builds the metadata and label edit for a state change.
func approvalPatch(state, note string, now time.Time) issueops.IssuePatch {
	patch := issueops.IssuePatch{}
	patch.Metadata.Set = map[string]json.RawMessage{
		metaApproval:   storageString(state),
		metaApprovalAt: storageString(now.UTC().Format(time.RFC3339)),
		metaApprovalBy: storageString(currentActor()),
	}
	if note != "" {
		patch.Metadata.Set[metaApprovalNote] = storageString(note)
	} else {
		patch.Metadata.Unset = append(patch.Metadata.Unset, metaApprovalNote)
	}
	if approvalHeld(state) {
		patch.Labels.Add = []string{labelNeedsApproval}
	} else {
		patch.Labels.Remove = []string{labelNeedsApproval}
	}
	return patch
}

// approvalWaitReq is the wait a --revise names: the link kind the user needs to
// see before the bead comes back, with an optional note.
type approvalWaitReq struct{ Kind, Note string }

// approvalWaitKind returns the link kind a revise named on this bead ("" when
// none).
func approvalWaitKind(meta map[string]json.RawMessage) string {
	if v, ok := meta[metaApprovalWait]; ok {
		return metadataString(v)
	}
	return ""
}

// approvalActPatch is approvalPatch plus the wait bookkeeping of an approval
// action. With wait (only --revise passes one) it records the wait and the
// approval_wait marker. Without one, a marker left by an earlier revise is
// dropped, and with it the wait it named (when that wait is still the one the
// marker names): the wait is obsolete once the user approves or rejects, the
// agent runs --request, or the user sends the bead back again without one. A
// wait with no marker is never touched.
func approvalActPatch(meta json.RawMessage, state, note string, wait *approvalWaitReq, now time.Time) issueops.IssuePatch {
	patch := approvalPatch(state, note, now)
	if wait != nil {
		waitSet, waitUnset := waitMetadataEdits(wait.Kind, wait.Note, currentActor(), now)
		for _, kv := range waitSet {
			k, v, _ := strings.Cut(kv, "=")
			patch.Metadata.Set[k] = storageString(v)
		}
		patch.Metadata.Unset = append(patch.Metadata.Unset, waitUnset...)
		patch.Metadata.Set[metaApprovalWait] = storageString(wait.Kind)
		return patch
	}
	m := metadataMap(meta)
	marker := approvalWaitKind(m)
	if _, has := m[metaApprovalWait]; !has {
		return patch
	}
	patch.Metadata.Unset = append(patch.Metadata.Unset, metaApprovalWait)
	if kind, _, _, _ := waitFromMap(m); kind != "" && kind == marker {
		patch.Metadata.Unset = append(patch.Metadata.Unset, waitMetadataKeys...)
	}
	return patch
}

// ---------------------------------------------------------------------------
// Stamping at create

// approvalRequired reports whether config approval.required is on.
func approvalRequired() bool {
	return config.GetBool(cfgApprovalRequired)
}

// approvalExemptOnCreate reports whether a new bead with these labels, type and
// plane is exempt from the gate: parked for a human already (an awaiting_user
// label), a wisp, or an infrastructure type (what bd ready skips too, plus the
// configured types.infra).
func approvalExemptOnCreate(labels []string, issueType types.IssueType, ephemeral bool) bool {
	if ephemeral {
		return true
	}
	var extra []types.IssueType
	for _, name := range config.GetInfraTypesFromYAML() {
		extra = append(extra, types.IssueType(name))
	}
	if slices.Contains(sqlbuild.ReadyWorkExcludeTypes(extra), issueType.Normalize()) {
		return true
	}
	awaiting := configList(cfgAwaitingUserLabels, defaultAwaitingUserLabels)
	for _, l := range labels {
		if containsString(awaiting, l) {
			return true
		}
	}
	return false
}

// approvalRequiredOnCreate is the stamping predicate: the toggle is on and the
// new bead is not exempt. There is no parent-approved shortcut: a child of an
// approved epic starts pending too.
func approvalRequiredOnCreate(labels []string, issueType types.IssueType, ephemeral bool) bool {
	return approvalRequired() && !approvalExemptOnCreate(labels, issueType, ephemeral)
}

// mergeMetadataKeys sets keys on a metadata JSON object (nil or empty reads as
// {}), overriding what was there.
func mergeMetadataKeys(base json.RawMessage, set map[string]json.RawMessage) (json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	if trimmed := strings.TrimSpace(string(base)); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
			return nil, fmt.Errorf("metadata must be a JSON object: %w", err)
		}
		if m == nil {
			m = map[string]json.RawMessage{}
		}
	}
	for k, v := range set {
		m[k] = v
	}
	return json.Marshal(m)
}

// stampApprovalOnCreate applies the gate to one new bead's labels and metadata.
// Toggle off: nothing changes (--approved is ignored). Toggle on and the bead
// not exempt: it starts pending (the label and approval=pending), or, with
// approved, records approval=approved and carries no label. Exempt beads are
// left alone either way.
func stampApprovalOnCreate(labels []string, metadata json.RawMessage, issueType types.IssueType, ephemeral, approved bool) ([]string, json.RawMessage, error) {
	if !approvalRequiredOnCreate(labels, issueType, ephemeral) {
		return labels, metadata, nil
	}
	now := storageString(time.Now().UTC().Format(time.RFC3339))
	by := storageString(currentActor())
	set := map[string]json.RawMessage{metaApprovalAt: now, metaApprovalBy: by}
	if approved {
		set[metaApproval] = storageString(approvalApproved)
		set[metaApprovalNote] = storageString(approvalAtCreateNote)
	} else {
		set[metaApproval] = storageString(approvalPending)
		if !containsString(labels, labelNeedsApproval) {
			labels = append(append([]string(nil), labels...), labelNeedsApproval)
		}
	}
	merged, err := mergeMetadataKeys(metadata, set)
	if err != nil {
		return nil, nil, err
	}
	return labels, merged, nil
}

// ---------------------------------------------------------------------------
// Claim gate

// approvalClaimRefusal is the refusal for a bd update --claim on a bead
// carrying the needs-approval label, nil for any other bead. Only the claim is
// gated; other edits are allowed.
func approvalClaimRefusal(id string, labels []string) error {
	if !containsString(labels, labelNeedsApproval) {
		return nil
	}
	idArg, idNote := remedy.CommandArg(runtime.GOOS, id, "<issue-id>")
	return fmt.Errorf("%s awaits the user's approval (bd approval %s --approve); it can't be claimed yet%s", id, idArg, idNote)
}

// approvalClaimRefusalFor is approvalClaimRefusal with the bead's metadata at
// hand: a bead the user sent back for changes gets a refusal that says so and
// names the way out. Any other bead gets approvalClaimRefusal's answer.
func approvalClaimRefusalFor(id string, labels []string, meta json.RawMessage) error {
	if containsString(labels, labelNeedsApproval) && approvalState(meta) == approvalChangesRequested {
		idArg, idNote := remedy.CommandArg(runtime.GOOS, id, "<issue-id>")
		if kind := approvalWaitKind(metadataMap(meta)); kind != "" {
			return fmt.Errorf("%s has changes requested by the user and waits on a %s (bd comments %s --kind user --last): bd link add %s --kind %s ... returns it to the user's queue; it can't be claimed yet%s", id, kind, idArg, idArg, kind, idNote)
		}
		return fmt.Errorf("%s has changes requested by the user (bd comments %s --kind user --last): revise it, then bd approval %s --request; it can't be claimed yet%s", id, idArg, idArg, idNote)
	}
	return approvalClaimRefusal(id, labels)
}

// ---------------------------------------------------------------------------
// Display

// formatApprovalBlock renders the APPROVAL line bd show prints near the top of
// a pending, changes-requested or rejected bead. Empty for any other state.
func formatApprovalBlock(issue *types.Issue) string {
	switch state := approvalState(issue.Metadata); state {
	case approvalPending:
		return fmt.Sprintf("\n%s %s\n", ui.RenderBold("APPROVAL:"), state)
	case approvalRejected, approvalChangesRequested:
		waiting := ""
		if state == approvalChangesRequested {
			if kind := approvalWaitKind(metadataMap(issue.Metadata)); kind != "" {
				waiting = " — waiting on " + kind
				if _, waitNote, _, _ := issueWait(issue.Metadata); waitNote != "" {
					waiting += ": " + waitNote
				}
			}
		}
		if note := approvalNote(issue.Metadata); note != "" {
			return fmt.Sprintf("\n%s %s (%s)%s\n", ui.RenderBold("APPROVAL:"), state, note, waiting)
		}
		return fmt.Sprintf("\n%s %s%s\n", ui.RenderBold("APPROVAL:"), state, waiting)
	}
	return ""
}

// primeIssueReader is the read role prime counts through. bd prime is in
// noDbCommands, so on a proxied-server workspace the root pre-run has opened no
// provider: like prime's memory read, it opens one scoped to this read, and
// release closes it. The direct route opens the store lazily.
func primeIssueReader(ctx context.Context) (issueops.Reader, func(), error) {
	noop := func() {}
	if !usesProxiedServer() {
		if store == nil {
			if err := ensureStoreActiveForPrime(ctx); err != nil || store == nil {
				return nil, noop, fmt.Errorf("no store for prime: %v", err)
			}
		}
		rd, err := openIssueReader()
		return rd, noop, err
	}
	if uowProvider != nil {
		rd, err := proxiedIssueReader()
		return rd, noop, err
	}
	beadsDir := beads.FindBeadsDir()
	if beadsDir == "" {
		return nil, noop, ErrNoBeadsDatabase
	}
	p, err := primeProxiedProviderOpen(ctx, beadsDir)
	if err != nil {
		return nil, noop, err
	}
	src, ok := p.(uow.IssueReaderSource)
	if !ok {
		_ = p.Close(ctx)
		return nil, noop, fmt.Errorf("proxied-server provider %T does not offer the issue-query surface", p)
	}
	rd, err := src.IssueReader()
	if err != nil {
		_ = p.Close(ctx)
		return nil, noop, err
	}
	return rd, func() { _ = p.Close(ctx) }, nil
}

// primePendingApprovalCount counts the open beads awaiting approval for bd prime.
func primePendingApprovalCount() int { return primeApprovalCount(approvalPending) }

// primeChangesRequestedCount counts the open beads the user sent back for
// changes, for bd prime.
func primeChangesRequestedCount() int { return primeApprovalCount(approvalChangesRequested) }

// primeApprovalCount counts the open beads in one approval state for bd prime,
// best effort: any failure to reach the store reads as zero, so prime never
// fails or stalls a session start over it.
func primeApprovalCount(state string) int {
	ctx := context.Background()
	if timeout := primeStoreTimeout(); timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	rd, release, err := primeIssueReader(ctx)
	if err != nil {
		return 0
	}
	defer release()
	limit := 0
	page, err := rd.List(ctx, issueops.ListRequest{
		Status:         strings.Join([]string{string(types.StatusOpen), string(types.StatusInProgress), string(types.StatusBlocked), string(types.StatusDeferred)}, ","),
		MetadataFields: map[string]string{metaApproval: state},
		Limit:          &limit,
		SkipCounts:     true,
	})
	if err != nil {
		return 0
	}
	return len(page.Items)
}

// ---------------------------------------------------------------------------
// State changes

func applyApprovalState(ctx context.Context, id, state, note string) error {
	return applyApprovalPatch(ctx, id, approvalPatch(state, note, time.Now()))
}

// applyApprovalPatch writes an approval patch (approvalPatch or approvalActPatch).
func applyApprovalPatch(ctx context.Context, id string, patch issueops.IssuePatch) error {
	lifecycle, err := openIssueLifecycle()
	if err != nil {
		return err
	}
	opsCtx, err := issueOpsContext(ctx)
	if err != nil {
		return err
	}
	_, err = lifecycle.Update(opsCtx, issueops.UpdateRequest{
		Actor:   currentActor(),
		IssueID: id,
		Patch:   patch,
	})
	if err != nil {
		return err
	}
	commandDidWrite.Store(true)
	return nil
}

// rejectionReason is the close reason a rejection records.
func rejectionReason(note string) string {
	if note == "" {
		return "Rejected by the user"
	}
	return "Rejected: " + note
}

// closeAsRejected closes the bead through the lifecycle role. It never goes
// through bd close, so a close that sign-off config would gate is not asked for
// a summary. A rejection is the user's own call, so it is forced past the
// close policy (open blockers, open children) and says so on stderr.
func closeAsRejected(ctx context.Context, id, note string) error {
	lifecycle, err := openIssueLifecycle()
	if err != nil {
		return err
	}
	opsCtx, err := issueOpsContext(ctx)
	if err != nil {
		return err
	}
	result, err := lifecycle.Close(opsCtx, issueops.CloseRequest{
		Actor:   currentActor(),
		IssueID: id,
		Reason:  rejectionReason(note),
		Force:   true,
	})
	if err != nil {
		return err
	}
	commandDidWrite.Store(true)
	if result.OpenChildren > 0 && !isQuiet() {
		fmt.Fprintf(os.Stderr, "%s %s closed with %d open child issue(s) still active\n", ui.RenderWarn("!"), id, result.OpenChildren)
	}
	return nil
}

// approvalResult is one id's outcome of an --approve, --reject, --revise or --request.
type approvalResult struct {
	IssueID  string `json:"issue_id"`
	Approval string `json:"approval,omitempty"`
	Note     string `json:"note,omitempty"`
	Wait     string `json:"wait,omitempty"`
	Error    string `json:"error,omitempty"`
}

// approvalAct applies one action to one id. wait is the link kind a --revise
// waits on (nil for none, and for every other action).
func approvalAct(ctx context.Context, raw, action, note string, wait *approvalWaitReq) approvalResult {
	res := approvalResult{IssueID: raw}
	fail := func(format string, a ...any) approvalResult {
		res.Error = fmt.Sprintf(format, a...)
		return res
	}
	id, err := resolveLabelTarget(ctx, raw)
	if err != nil {
		return fail("%v", err)
	}
	res.IssueID = id
	rd, err := openIssueReader()
	if err != nil {
		return fail("%v", err)
	}
	d, err := rd.Get(ctx, issueops.GetRequest{ID: id, BriefDeps: true})
	if err != nil {
		return fail("%v", err)
	}
	SetLastTouchedID(id)
	switch action {
	case "approve":
		if err := applyApprovalPatch(ctx, id, approvalActPatch(d.Metadata, approvalApproved, note, nil, time.Now())); err != nil {
			return fail("%v", err)
		}
		res.Approval, res.Note = approvalApproved, note
	case "reject":
		if d.Status == types.StatusClosed {
			return fail("%s is already closed; there is nothing to reject", id)
		}
		if err := closeAsRejected(ctx, id, note); err != nil {
			return fail("closing: %v", err)
		}
		if err := applyApprovalPatch(ctx, id, approvalActPatch(d.Metadata, approvalRejected, note, nil, time.Now())); err != nil {
			return fail("closed, but recording the rejection failed: %v", err)
		}
		res.Approval, res.Note = approvalRejected, note
	case "revise":
		if d.Status == types.StatusClosed {
			return fail("%s is closed; --revise applies to open beads", id)
		}
		// State first: the gate holds even if the comment fails, and
		// approval_note keeps the text.
		if err := applyApprovalPatch(ctx, id, approvalActPatch(d.Metadata, approvalChangesRequested, note, wait, time.Now())); err != nil {
			return fail("%v", err)
		}
		if err := addCommentAnyRoute(ctx, "approval", id, currentActor(), joinCommentKind(commentKindUser, note)); err != nil {
			return fail("marked changes_requested, but posting the note as a comment failed: %v (the note is in approval_note)", err)
		}
		res.Approval, res.Note = approvalChangesRequested, note
		if wait != nil {
			res.Wait = wait.Kind
		}
	case "request":
		if d.Status == types.StatusClosed {
			return fail("%s is closed; --request applies to open beads (reopen it first)", id)
		}
		if err := applyApprovalPatch(ctx, id, approvalActPatch(d.Metadata, approvalPending, "", nil, time.Now())); err != nil {
			return fail("%v", err)
		}
		res.Approval = approvalPending
	}
	return res
}

// reportApprovalResults prints one outcome per id: a JSON array under --json,
// else one line each (errors to stderr). It returns the exit error when any id
// failed.
func reportApprovalResults(results []approvalResult) error {
	failed := 0
	for _, r := range results {
		if r.Error != "" {
			failed++
		}
	}
	if jsonOutput {
		if err := outputJSON(results); err != nil {
			return err
		}
	} else {
		for _, r := range results {
			switch {
			case r.Error != "":
				fmt.Fprintf(os.Stderr, "Error: approval: %s: %s\n", r.IssueID, r.Error)
			case r.Approval == approvalApproved:
				fmt.Printf("%s Approved %s\n", ui.RenderPass("✓"), r.IssueID)
			case r.Approval == approvalRejected:
				fmt.Printf("%s Rejected %s\n", ui.RenderPass("✓"), r.IssueID)
			case r.Approval == approvalChangesRequested && r.Wait != "":
				fmt.Printf("%s Sent %s back for changes; it returns to the user's queue when a %s is linked\n", ui.RenderPass("✓"), r.IssueID, r.Wait)
			case r.Approval == approvalChangesRequested:
				fmt.Printf("%s Sent %s back for changes\n", ui.RenderPass("✓"), r.IssueID)
			default:
				fmt.Printf("%s %s awaits approval\n", ui.RenderPass("✓"), r.IssueID)
			}
		}
	}
	if failed > 0 {
		return &exitError{Code: 1}
	}
	return nil
}

// ---------------------------------------------------------------------------
// bd approval

type approvalView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Approval string `json:"approval,omitempty"`
	At       string `json:"approval_at,omitempty"`
	By       string `json:"approval_by,omitempty"`
	Note     string `json:"approval_note,omitempty"`
}

func showApproval(d *types.IssueDetails) error {
	m := metadataMap(d.Metadata)
	get := func(k string) string {
		if v, ok := m[k]; ok {
			return metadataString(v)
		}
		return ""
	}
	v := approvalView{
		ID: d.ID, Title: d.Title, Status: string(d.Status),
		Approval: get(metaApproval), At: get(metaApprovalAt), By: get(metaApprovalBy), Note: get(metaApprovalNote),
	}
	if jsonOutput {
		return outputJSON(v)
	}
	state := v.Approval
	if state == "" {
		state = "none"
	}
	fmt.Printf("%s %s [%s] approval: %s", d.ID, d.Title, d.Status, state)
	if v.At != "" {
		fmt.Printf(" (%s by %s)", v.At, v.By)
	}
	fmt.Println()
	if v.Note != "" {
		fmt.Printf("note: %s\n", v.Note)
	}
	return nil
}

var approvalCmd = &cobra.Command{
	Use:     "approval <id>... [--approve | --reject | --revise | --request]",
	GroupID: "issues",
	Short:   "Review, approve, reject or send back beads awaiting the user's approval",
	Long: `Review, approve, reject or send back beads awaiting the user's approval.

With config approval.required set (bd config set approval.required true), every
new bead starts pending approval: it carries the needs-approval label, and bd
ready and bd update --claim skip it until it is approved. Beads parked for a
human already (an awaiting_user.labels label), wisps and infrastructure types
are exempt. With no flag, approval prints one bead's state.

  --approve           approve it; --note "..." records why
  --reject            close it as rejected; --note "..." is the reason
  --revise            send it back to the agent; --note "what to change" is required
  --request           mark an open bead pending (one that predates the toggle, or
                      one the agent has revised after --revise)

--approve, --reject, --revise and --request take one or more ids and process them in
order; one failing id does not stop the rest, and the exit code is non-zero if
any failed. With --json they print one object per id. Reopening a rejected bead
is the undo; it keeps approval=rejected, so follow it with --approve (ready to
work) or --request (back to pending).

--revise is "not like this, change X and show me again". The bead stays open,
keeps the needs-approval label (approval=changes_requested) and is skipped by
bd ready and bd update --claim, like a pending one. The note is also posted as a
"bd-kind: user" comment. The agent reads it with bd comments <id> --kind user
--last, edits the bead, then runs bd approval <id> --request to put it back in
the user's queue. bd list --approval changes_requested lists what the agents
must rework.

--revise --wait-on <kind> (a link kind: mock, capture, build, ...) is for "I
need to see X before I can decide". It records the wait on the bead (as bd
update --wait-on does; --wait-note "..." adds a note) and remembers that the
user asked for it. When the agent then links that kind (bd link add <id> --kind
<kind> ..., or --file for a capture), the same write ends the wait and puts the
bead back to pending approval in the user's queue, as --request would. Link the
artifact last: the link is the hand-back. Only a wait named by --revise does
this; a wait the agent sets itself with bd update --wait-on, or a bare
--revise, still needs --request. Approving, rejecting, --request or another
--revise drops the wait the earlier --revise named.

State lives in metadata (approval, approval_at, approval_by, approval_note); the
needs-approval label marks the pending and changes-requested ones. The toggle only decides what new
beads start as: turning it off leaves the beads already pending pending.

bd create --approved (also on bd q, bd todo add and bd create-form) creates an
already-approved bead; on bd create --graph it covers every node of the plan.
Use it only when the user asked for that exact bead in their own words.

Examples:
  bd list --approval pending
  bd approval bd-123
  bd approval bd-123 bd-124 --approve
  bd approval bd-125 --reject --note "not now"
  bd approval bd-126 --revise --note "split the API part into its own bead"
  bd approval bd-127 --revise --note "need a capture to decide" --wait-on capture`,
	Args:          cobra.MinimumNArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		approve, _ := cmd.Flags().GetBool("approve")
		reject, _ := cmd.Flags().GetBool("reject")
		request, _ := cmd.Flags().GetBool("request")
		revise, _ := cmd.Flags().GetBool("revise")
		note, _ := cmd.Flags().GetString("note")
		note = strings.TrimSpace(note)
		actions := 0
		for _, b := range []bool{approve, reject, revise, request} {
			if b {
				actions++
			}
		}
		if actions > 1 {
			return HandleErrorRespectJSON("pass only one of --approve, --reject, --revise, --request")
		}
		if request && note != "" {
			return HandleErrorRespectJSON("--note applies to --approve, --reject and --revise")
		}
		if revise && note == "" {
			return HandleErrorRespectJSON("--revise needs --note \"what to change\"")
		}
		if actions == 0 && note != "" {
			return HandleErrorRespectJSON("--note needs --approve, --reject or --revise")
		}
		var wait *approvalWaitReq
		waitOn, _ := cmd.Flags().GetString("wait-on")
		waitOn = strings.TrimSpace(waitOn)
		waitNote, _ := cmd.Flags().GetString("wait-note")
		waitNote = strings.TrimSpace(waitNote)
		if cmd.Flags().Changed("wait-on") || cmd.Flags().Changed("wait-note") {
			switch {
			case !revise:
				return HandleErrorRespectJSON("--wait-on and --wait-note apply to --revise")
			case !cmd.Flags().Changed("wait-on"):
				return HandleErrorRespectJSON("--wait-note needs --wait-on")
			}
			if err := validateLinkKind(waitOn); err != nil {
				return HandleErrorRespectJSON("%v", err)
			}
			wait = &approvalWaitReq{Kind: waitOn, Note: waitNote}
		}
		ctx := rootCtx
		if actions == 0 {
			if len(args) != 1 {
				return HandleErrorRespectJSON("approval shows one bead at a time; pass --approve, --reject, --revise or --request to act on several")
			}
			id, err := resolveLabelTarget(ctx, args[0])
			if err != nil {
				return HandleErrorRespectJSON("%v", err)
			}
			rd, err := openIssueReader()
			if err != nil {
				return HandleErrorRespectJSON("%v", err)
			}
			d, err := rd.Get(ctx, issueops.GetRequest{ID: id, BriefDeps: true})
			if err != nil {
				return HandleErrorRespectJSON("%v", err)
			}
			SetLastTouchedID(id)
			return showApproval(d)
		}
		CheckReadonly("approval")
		action := "approve"
		switch {
		case reject:
			action = "reject"
		case revise:
			action = "revise"
		case request:
			action = "request"
		}
		results := make([]approvalResult, 0, len(args))
		for _, raw := range args {
			results = append(results, approvalAct(ctx, raw, action, note, wait))
		}
		return reportApprovalResults(results)
	},
}

func init() {
	approvalCmd.Flags().Bool("approve", false, "Approve the bead(s)")
	approvalCmd.Flags().Bool("reject", false, "Close the bead(s) as rejected (the reason is --note)")
	approvalCmd.Flags().Bool("revise", false, "Send bead(s) back to the agent with requested changes (needs --note; the note is also posted as a 'bd-kind: user' comment)")
	approvalCmd.Flags().Bool("request", false, "Mark open bead(s) as awaiting approval")
	approvalCmd.Flags().String("note", "", "With --approve: a note recorded as approval_note. With --reject: the reason. With --revise: what to change (required)")
	approvalCmd.Flags().String("wait-on", "", "With --revise: the link kind (config link.kinds) the user waits on; bd link add of that kind puts the bead back to pending")
	approvalCmd.Flags().String("wait-note", "", "With --revise --wait-on: a note recorded with the wait")
	approvalCmd.ValidArgsFunction = issueIDCompletion
	rootCmd.AddCommand(approvalCmd)
}

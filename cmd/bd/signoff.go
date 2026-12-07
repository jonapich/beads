package main

// signoff.go: post-close sign-off by the user.
//
// An agent that closes a bead may have made calls the user never took. The
// closing agent leaves a summary (a kinded comment, `bd-kind: signoff`) and
// marks the bead pending; the user reads it and approves or disputes it.
//
//	bd close <id> --signoff-file summary.json   add the summary, close, mark pending
//	bd close <id> --signoff-needed              close and mark pending (summary must exist)
//	bd close <id> --no-signoff "reason"         close a bead config says needs one, waived
//	bd signoff <id>                             show the state and the summary
//	bd signoff <id> --approve [--note "..."]
//	bd signoff <id> --dispute "text"            follow-up bead (discovered-from, under its nearest open ancestor), bead stays closed
//	bd signoff <id> --request                   mark an already-closed bead pending
//	bd signoff <id> --hand-off <resolver>       a disputed sign-off now rides on another bead
//	bd list --signoff pending
//
// State lives in metadata (signoff, signoff_at, signoff_by, signoff_note,
// signoff_followup, signoff_resolved_by), and the needs-signoff label tracks
// "pending" so label views see it too. Config signoff.types / signoff.labels
// name the beads whose close requires a summary.
//
// A dispute hands the sign-off off at once: the source becomes handed_off with
// signoff_resolved_by naming the bead that resolves it (the follow-up the
// dispute filed, or whatever --hand-off names later). Approving that bead
// approves the source too, along the chain of signoff_resolved_by.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/remedy"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/ui"
	"github.com/steveyegge/beads/issueops"
)

const (
	metaSignoff         = "signoff"
	metaSignoffAt       = "signoff_at"
	metaSignoffBy       = "signoff_by"
	metaSignoffNote     = "signoff_note"
	metaSignoffFollowup = "signoff_followup"
	// metaSignoffResolvedBy names the bead that carries a handed-off sign-off
	// now. It equals signoff_followup at dispute time and --hand-off re-points it.
	metaSignoffResolvedBy = "signoff_resolved_by"

	signoffPending   = "pending"
	signoffApproved  = "approved"
	signoffDisputed  = "disputed"
	signoffHandedOff = "handed_off"
	signoffWaived    = "waived"

	labelNeedsSignoff  = "needs-signoff"
	commentKindSignoff = "signoff"

	cfgSignoffTypes  = "signoff.types"
	cfgSignoffLabels = "signoff.labels"
)

var signoffStates = []string{signoffPending, signoffApproved, signoffDisputed, signoffHandedOff, signoffWaived}

// signoffSummaryKeys are the summary's JSON keys, in display order: the calls
// made on the user's behalf first, because they are what the user signs off.
var signoffSummaryKeys = []struct{ key, title string }{
	{"calls_made", "Calls made on your behalf"},
	{"what_changed", "What changed"},
	{"removed_or_renamed", "Removed or renamed"},
	{"where_to_see", "Where to see it"},
	{"commits", "Commits"},
	{"captures", "Captures"},
}

// signoffSummaryExample is quoted in refusals so an agent can fix its call.
const signoffSummaryExample = `{"what_changed":"...","calls_made":["..."],"removed_or_renamed":[],"where_to_see":"..."}`

// signoffState returns the bead's sign-off state ("" when none).
func signoffState(meta json.RawMessage) string {
	if v, ok := metadataMap(meta)[metaSignoff]; ok {
		return metadataString(v)
	}
	return ""
}

// latestSignoffSummary returns the body of the most recent signoff comment.
func latestSignoffSummary(comments []*types.Comment) (*types.Comment, string) {
	for i := len(comments) - 1; i >= 0; i-- {
		if kind, body := splitCommentKind(comments[i].Text); kind == commentKindSignoff {
			return comments[i], body
		}
	}
	return nil, ""
}

// renderSignoffSummary renders a summary body: the known JSON keys in order,
// lists as bullets, other keys after them, and a non-JSON body as is.
func renderSignoffSummary(body string) string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &obj); err != nil {
		return strings.TrimSpace(body)
	}
	var sb strings.Builder
	write := func(title string, raw json.RawMessage) {
		var list []string
		if err := json.Unmarshal(raw, &list); err == nil {
			if len(list) == 0 {
				fmt.Fprintf(&sb, "%s: (none)\n", title)
				return
			}
			fmt.Fprintf(&sb, "%s:\n", title)
			for _, item := range list {
				fmt.Fprintf(&sb, "  - %s\n", item)
			}
			return
		}
		fmt.Fprintf(&sb, "%s: %s\n", title, metadataString(raw))
	}
	seen := map[string]bool{}
	for _, k := range signoffSummaryKeys {
		if raw, ok := obj[k.key]; ok {
			write(k.title, raw)
			seen[k.key] = true
		}
	}
	for _, k := range sortedKeys(obj) {
		if !seen[k] {
			write(k, obj[k])
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// signoffPatch builds the metadata and label edit for a state change.
func signoffPatch(state, note, followup, resolvedBy string, now time.Time) issueops.IssuePatch {
	patch := issueops.IssuePatch{}
	patch.Metadata.Set = map[string]json.RawMessage{
		metaSignoff:   storageString(state),
		metaSignoffAt: storageString(now.UTC().Format(time.RFC3339)),
		metaSignoffBy: storageString(currentActor()),
	}
	setOrUnset := func(key, value string) {
		if value != "" {
			patch.Metadata.Set[key] = storageString(value)
		} else {
			patch.Metadata.Unset = append(patch.Metadata.Unset, key)
		}
	}
	setOrUnset(metaSignoffNote, note)
	setOrUnset(metaSignoffFollowup, followup)
	setOrUnset(metaSignoffResolvedBy, resolvedBy)
	if state == signoffPending {
		patch.Labels.Add = []string{labelNeedsSignoff}
	} else {
		patch.Labels.Remove = []string{labelNeedsSignoff}
	}
	return patch
}

// formatSignoffBlock renders the SIGN-OFF section bd show prints near the top
// of a closed issue: the state and the latest summary. Empty when there is
// neither.
func formatSignoffBlock(issue *types.Issue, comments []*types.Comment) string {
	state := signoffState(issue.Metadata)
	c, body := latestSignoffSummary(comments)
	if state == "" && c == nil {
		return ""
	}
	if state == "" {
		state = "no state"
	}
	var sb strings.Builder
	if by := metadataStringOf(issue.Metadata, metaSignoffResolvedBy); by != "" && state == signoffHandedOff {
		state += " -> " + by
	}
	fmt.Fprintf(&sb, "\n%s %s\n", ui.RenderBold("SIGN-OFF:"), state)
	if c != nil {
		for _, line := range strings.Split(renderSignoffSummary(body), "\n") {
			fmt.Fprintf(&sb, "  %s\n", line)
		}
	}
	return sb.String()
}

// metadataStringOf returns one metadata key as a plain string ("" when absent).
func metadataStringOf(meta json.RawMessage, key string) string {
	if v, ok := metadataMap(meta)[key]; ok {
		return metadataString(v)
	}
	return ""
}

// primePendingSignoffCount counts closed issues awaiting sign-off for bd
// prime, best effort: any failure to reach the store reads as zero, so prime
// never fails or stalls a session start over it.
func primePendingSignoffCount() int { return primeSignoffStateCount(signoffPending) }

// primeUntakenDisputeCount counts closed issues whose sign-off is disputed and
// that no other bead has taken over (bd signoff --hand-off). bd signoff
// --dispute hands off at once, so these come from older data or from a client
// that wrote the dispute by hand.
func primeUntakenDisputeCount() int { return primeSignoffStateCount(signoffDisputed) }

func primeSignoffStateCount(state string) int {
	ctx := context.Background()
	if timeout := primeStoreTimeout(); timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// primeIssueReader opens a provider scoped to this read on a proxied-server
	// workspace (bd prime opens none), so the count is not always zero there.
	rd, release, err := primeIssueReader(ctx)
	if err != nil {
		return 0
	}
	defer release()
	limit := 0
	page, err := rd.List(ctx, issueops.ListRequest{
		Status:         string(types.StatusClosed),
		MetadataFields: map[string]string{metaSignoff: state},
		Limit:          &limit,
		SkipCounts:     true,
	})
	if err != nil {
		return 0
	}
	return len(page.Items)
}

func storageString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

func applySignoffState(ctx context.Context, id, state, note, followup, resolvedBy string) error {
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
		Patch:   signoffPatch(state, note, followup, resolvedBy, time.Now()),
	})
	if err != nil {
		return err
	}
	commandDidWrite.Store(true)
	return nil
}

// addCommentAnyRoute appends one comment through the Commenter role on
// whichever route this invocation is on.
func addCommentAnyRoute(ctx context.Context, command, id, author, text string) error {
	if usesProxiedServer() {
		commenter, err := proxiedCommenter()
		if err != nil {
			return err
		}
		_, err = commenter.AddComment(ctx, issueops.AddCommentRequest{Author: author, IssueID: id, Text: text})
		return err
	}
	if _, err := addCommentDirect(ctx, store, id, author, text); err != nil {
		return err
	}
	commandDidWrite.Store(true)
	return commitPendingIfEmbedded(ctx, store, currentActor(), doltAutoCommitParams{
		Command:  command,
		IssueIDs: []string{id},
	})
}

// readSignoffSummaryFile reads and validates a summary (- for stdin).
func readSignoffSummaryFile(path string) (string, error) {
	raw, err := readBodyFile(path)
	if err != nil {
		return "", fmt.Errorf("reading --signoff-file: %w", err)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("--signoff-file %s is empty", path)
	}
	if strings.HasPrefix(raw, "{") && !json.Valid([]byte(raw)) {
		return "", fmt.Errorf("--signoff-file %s is not valid JSON", path)
	}
	return raw, nil
}

// signoffRequiredByConfig reports whether config signoff.types or
// signoff.labels name this bead.
func signoffRequiredByConfig(d *types.IssueDetails) bool {
	if containsString(configList(cfgSignoffTypes, nil), string(d.IssueType)) {
		return true
	}
	wanted := configList(cfgSignoffLabels, nil)
	for _, l := range d.Labels {
		if containsString(wanted, l) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// bd close integration

type closeSignoffItem struct {
	id     string
	state  string
	note   string
	parent string // the bead's parent id, "" for none: the sign-off gate reads it
}

type closeSignoffPlan struct {
	items   []closeSignoffItem
	summary string // --signoff-file body, added before the close
}

func registerCloseSignoffFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("signoff-needed", false, "Mark the closed issue as awaiting the user's sign-off (needs a 'bd-kind: signoff' summary comment, or --signoff-file)")
	cmd.Flags().String("signoff-file", "", "Add this sign-off summary (JSON with what_changed, calls_made, removed_or_renamed, where_to_see; - for stdin) and mark the issue awaiting sign-off")
	cmd.Flags().String("no-signoff", "", "Close without a sign-off where config signoff.types/signoff.labels require one; records this reason (state waived)")
}

// closeSignoffIDs mirrors resolveCloseReasons' one argument rewrite: `bd done
// <id> <message>` treats the last argument as the reason.
func closeSignoffIDs(cmd *cobra.Command, args []string) []string {
	if cmd.CalledAs() == "done" && len(args) >= 2 {
		reasonFlag := false
		for _, name := range []string{"reason", "resolution", "message", "comment", "reason-file"} {
			reasonFlag = reasonFlag || cmd.Flags().Changed(name)
		}
		if !reasonFlag {
			return args[:len(args)-1]
		}
	}
	return args
}

// planCloseSignoff decides, before anything is closed, which beads leave the
// close awaiting sign-off, and refuses a close that config or a flag says
// needs a summary when none exists. It returns nil when sign-off is not in play.
func planCloseSignoff(ctx context.Context, cmd *cobra.Command, args []string) (*closeSignoffPlan, error) {
	needed, _ := cmd.Flags().GetBool("signoff-needed")
	file, _ := cmd.Flags().GetString("signoff-file")
	waiveReason, _ := cmd.Flags().GetString("no-signoff")
	waived := cmd.Flags().Changed("no-signoff")
	configured := len(configList(cfgSignoffTypes, nil)) > 0 || len(configList(cfgSignoffLabels, nil)) > 0
	if waived && (needed || file != "") {
		return nil, fmt.Errorf("--no-signoff cannot be combined with --signoff-needed or --signoff-file")
	}
	if waived && strings.TrimSpace(waiveReason) == "" {
		return nil, fmt.Errorf("--no-signoff needs a reason")
	}
	ids := closeSignoffIDs(cmd, args)
	if len(ids) == 0 {
		return nil, nil
	}
	// Sign-off is also in play for a bead that carries a handed-off sign-off
	// (the follow-up of a dispute), whatever the flags and config say.
	if !needed && file == "" && !waived && !configured && !anyCarriesHandedOff(ctx, ids) {
		return nil, nil
	}
	plan := &closeSignoffPlan{}
	if file != "" {
		if len(ids) != 1 {
			return nil, fmt.Errorf("--signoff-file takes exactly one issue ID")
		}
		if reasonFile, _ := cmd.Flags().GetString("reason-file"); file == "-" && reasonFile == "-" {
			return nil, fmt.Errorf("--signoff-file and --reason-file cannot both read stdin")
		}
		summary, err := readSignoffSummaryFile(file)
		if err != nil {
			return nil, err
		}
		plan.summary = summary
	}
	rd, err := openIssueReader()
	if err != nil {
		return nil, err
	}
	for _, raw := range ids {
		id, err := resolveLabelTarget(ctx, raw)
		if err != nil {
			// The close reports unresolvable ids its own way.
			continue
		}
		d, err := rd.Get(ctx, issueops.GetRequest{ID: id, IncludeComments: true, BriefDeps: true})
		if err != nil {
			continue
		}
		// A bead that resolves a disputed sign-off must close with one of its own:
		// approving it is what settles the sources. Only the user settles their
		// own dispute, so --no-signoff is refused for it too.
		var carried string
		if sources, _ := handedOffTo(ctx, rd, id, 1); len(sources) > 0 {
			carried = sources[0]
		}
		required := needed || file != "" || signoffRequiredByConfig(d) || carried != ""
		switch {
		case waived && carried != "":
			return nil, fmt.Errorf("%s carries the disputed sign-off of %s; --no-signoff is refused because only the user settles their own dispute: close it with --signoff-file so the user can approve both", id, carried)
		case waived:
			plan.items = append(plan.items, closeSignoffItem{id: id, state: signoffWaived, note: strings.TrimSpace(waiveReason)})
		case required:
			if c, _ := latestSignoffSummary(d.Comments); c == nil && plan.summary == "" {
				// The ID is the store's (a resolved partial ID): one shell word in the
				// command, or a placeholder named escaped after the message.
				idArg, idNote := remedy.CommandArg(runtime.GOOS, id, "<issue-id>")
				if carried != "" {
					return nil, fmt.Errorf("%s carries the disputed sign-off of %s; close it with --signoff-file <file|-> with %s (or add one with 'bd comments add %s --kind signoff --json-file <file>') so the user can approve both%s",
						id, carried, signoffSummaryExample, idArg, idNote)
				}
				return nil, fmt.Errorf("%s needs a sign-off summary before it closes: pass --signoff-file <file|-> with %s, add one with 'bd comments add %s --kind signoff --json-file <file>', or pass --no-signoff \"<reason>\"%s",
					id, signoffSummaryExample, idArg, idNote)
			}
			plan.items = append(plan.items, closeSignoffItem{id: id, state: signoffPending, parent: signoffParentID(d.Parent)})
		}
	}
	return plan, nil
}

// commitCloseSignoffSummary adds the --signoff-file summary to the bead being
// closed. The close wrapper calls it after the sign-off gate has passed, so a
// refused close leaves no comment behind.
func commitCloseSignoffSummary(ctx context.Context, plan *closeSignoffPlan) error {
	if plan == nil || plan.summary == "" || len(plan.items) != 1 {
		return nil
	}
	if err := addCommentAnyRoute(ctx, "signoff", plan.items[0].id, currentActor(), joinCommentKind(commentKindSignoff, plan.summary)); err != nil {
		return fmt.Errorf("adding sign-off summary to %s: %w", plan.items[0].id, err)
	}
	return nil
}

// finishCloseSignoff records the planned state on each bead the close
// actually closed. Notices go to stderr so --json output stays one document.
func finishCloseSignoff(ctx context.Context, plan *closeSignoffPlan) error {
	if plan == nil || len(plan.items) == 0 {
		return nil
	}
	rd, err := openIssueReader()
	if err != nil {
		return err
	}
	for _, item := range plan.items {
		d, err := rd.Get(ctx, issueops.GetRequest{ID: item.id, BriefDeps: true})
		if err != nil || d.Status != types.StatusClosed {
			continue
		}
		if err := applySignoffState(ctx, item.id, item.state, item.note, "", ""); err != nil {
			return fmt.Errorf("recording sign-off on %s: %w", item.id, err)
		}
		if !isQuiet() {
			if item.state == signoffPending {
				fmt.Fprintf(os.Stderr, "%s %s awaits the user's sign-off (bd signoff %s)\n", ui.RenderAccent("•"), item.id, item.id)
			} else {
				fmt.Fprintf(os.Stderr, "%s %s sign-off waived: %s\n", ui.RenderAccent("•"), item.id, item.note)
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// bd signoff

var signoffCmd = &cobra.Command{
	Use:     "signoff <id> [--approve | --dispute <text> | --request | --hand-off <id>]",
	GroupID: "issues",
	Short:   "Review, approve or dispute a closed issue's sign-off summary",
	Long: `Review, approve or dispute a closed issue's sign-off summary.

An agent that closes an issue may have made calls on the user's behalf. It
leaves a summary (bd close --signoff-file, or a 'bd-kind: signoff' comment) and
the issue awaits the user's sign-off. With no flag, signoff prints the state
and the latest summary.

  --approve           sign it off; also signs off every issue handed off to
                      this one (and, in turn, to those)
  --dispute "text"    open a follow-up issue (discovered-from this one, same
                      priority, under its nearest open ancestor) carrying
                      the text; this issue stays closed and its sign-off is
                      handed off to the follow-up
  --request           mark an already-closed issue as awaiting sign-off
  --hand-off <id>     hand a disputed sign-off to the issue that resolves it
                      (state handed_off); adds a discovered-from link from
                      that issue when it has none

State lives in metadata (signoff, signoff_at, signoff_by, signoff_note,
signoff_followup, signoff_resolved_by); the needs-signoff label marks the
pending ones.

Examples:
  bd list --signoff pending
  bd signoff bd-123
  bd signoff bd-123 --approve
  bd signoff bd-123 --dispute "stun and stagger must share one formula"
  bd signoff bd-123 --hand-off bd-456`,
	Args:          cobra.ExactArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		approve, _ := cmd.Flags().GetBool("approve")
		request, _ := cmd.Flags().GetBool("request")
		dispute, _ := cmd.Flags().GetString("dispute")
		note, _ := cmd.Flags().GetString("note")
		disputing := cmd.Flags().Changed("dispute")
		handOffTo, _ := cmd.Flags().GetString("hand-off")
		handingOff := cmd.Flags().Changed("hand-off")
		actions := 0
		for _, b := range []bool{approve, request, disputing, handingOff} {
			if b {
				actions++
			}
		}
		if actions > 1 {
			return HandleErrorRespectJSON("pass only one of --approve, --dispute, --request, --hand-off")
		}
		if disputing && strings.TrimSpace(dispute) == "" {
			return HandleErrorRespectJSON("--dispute needs the text of the dispute")
		}
		if handingOff && strings.TrimSpace(handOffTo) == "" {
			return HandleErrorRespectJSON("--hand-off needs the ID of the issue that resolves the dispute")
		}
		if actions > 0 {
			CheckReadonly("signoff")
		}
		ctx := rootCtx
		id, err := resolveLabelTarget(ctx, args[0])
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		rd, err := openIssueReader()
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		d, err := rd.Get(ctx, issueops.GetRequest{ID: id, IncludeComments: true, BriefDeps: true})
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		SetLastTouchedID(id)
		switch {
		case approve:
			if err := applySignoffState(ctx, id, signoffApproved, strings.TrimSpace(note), "", ""); err != nil {
				return HandleErrorRespectJSON("signoff: %s: %v", id, err)
			}
			also, err := cascadeSignoffApproval(ctx, rd, id, map[string]bool{id: true})
			if err != nil {
				return HandleErrorRespectJSON("signoff: %s approved, but approving what was handed off to it failed: %v", id, err)
			}
			return reportSignoff(signoffReport{ID: id, State: signoffApproved, Note: strings.TrimSpace(note), AlsoApproved: also})
		case request:
			if d.Status != types.StatusClosed {
				return HandleErrorRespectJSON("%s is %s; sign-off applies to closed issues", id, d.Status)
			}
			if c, _ := latestSignoffSummary(d.Comments); c == nil {
				idArg, idNote := remedy.CommandArg(runtime.GOOS, id, "<issue-id>")
				fmt.Fprintf(os.Stderr, "%s %s has no sign-off summary yet; add one with 'bd comments add %s --kind signoff --json-file <file>'%s\n", ui.RenderWarn("!"), id, idArg, idNote)
			}
			if err := applySignoffState(ctx, id, signoffPending, "", "", ""); err != nil {
				return HandleErrorRespectJSON("signoff: %s: %v", id, err)
			}
			return reportSignoff(signoffReport{ID: id, State: signoffPending})
		case handingOff:
			return runSignoffHandOff(ctx, rd, d, strings.TrimSpace(handOffTo))
		case disputing:
			followup, err := createDisputeFollowup(ctx, rd, d, strings.TrimSpace(dispute))
			if err != nil {
				return HandleErrorRespectJSON("signoff: creating the follow-up for %s: %v", id, err)
			}
			text := fmt.Sprintf("Sign-off disputed: %s (follow-up %s)", strings.TrimSpace(dispute), followup)
			if err := addCommentAnyRoute(ctx, "signoff", id, currentActor(), text); err != nil {
				return HandleErrorRespectJSON("signoff: commenting on %s: %v", id, err)
			}
			// The follow-up carries the dispute from here on: hand the sign-off to it
			// at once so the source stops reading as a dispute nobody has taken.
			if err := applySignoffState(ctx, id, signoffHandedOff, strings.TrimSpace(dispute), followup, followup); err != nil {
				return HandleErrorRespectJSON("signoff: %s: %v", id, err)
			}
			return reportSignoff(signoffReport{ID: id, State: signoffHandedOff, Followup: followup, ResolvedBy: followup, Note: strings.TrimSpace(dispute), Disputed: true})
		}
		return showSignoff(d)
	},
}

// handedOffTo lists the closed issues whose sign-off is handed off to
// resolverID (state handed_off, signoff_resolved_by == resolverID). A limit of
// 0 lists them all.
func handedOffTo(ctx context.Context, rd issueops.Reader, resolverID string, limit int) ([]string, error) {
	page, err := rd.List(ctx, issueops.ListRequest{
		Status: string(types.StatusClosed),
		MetadataFields: map[string]string{
			metaSignoff:           signoffHandedOff,
			metaSignoffResolvedBy: resolverID,
		},
		Limit:      &limit,
		SkipCounts: true,
	})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, item := range page.Items {
		if item != nil && item.Issue != nil {
			ids = append(ids, item.ID)
		}
	}
	return ids, nil
}

// anyCarriesHandedOff reports whether any of the named issues carries a
// handed-off sign-off. Best effort: a failure to resolve or read reads as no,
// so bd close never fails over it.
func anyCarriesHandedOff(ctx context.Context, ids []string) bool {
	rd, err := openIssueReader()
	if err != nil {
		return false
	}
	for _, raw := range ids {
		id, err := resolveLabelTarget(ctx, raw)
		if err != nil {
			continue
		}
		if sources, err := handedOffTo(ctx, rd, id, 1); err == nil && len(sources) > 0 {
			return true
		}
	}
	return false
}

// cascadeSignoffApproval approves every closed issue whose sign-off was handed
// off to resolverID, and, through the same rule, every issue handed off to
// those: a chain of disputes settles when its last follow-up is approved. It
// returns the ids it approved, in the order it reached them. seen guards a
// cycle in signoff_resolved_by.
//
// The approved issue keeps its signoff_followup and signoff_resolved_by, so the
// record of which bead resolved it survives; the note names that bead.
func cascadeSignoffApproval(ctx context.Context, rd issueops.Reader, resolverID string, seen map[string]bool) ([]string, error) {
	sources, err := handedOffTo(ctx, rd, resolverID, 0)
	if err != nil {
		return nil, err
	}
	var approved []string
	for _, srcID := range sources {
		if seen[srcID] {
			continue
		}
		seen[srcID] = true
		src, err := rd.Get(ctx, issueops.GetRequest{ID: srcID})
		if err != nil {
			return approved, fmt.Errorf("reading %s: %w", srcID, err)
		}
		followup := metadataStringOf(src.Metadata, metaSignoffFollowup)
		if err := applySignoffState(ctx, srcID, signoffApproved, "resolved by "+resolverID, followup, resolverID); err != nil {
			return approved, fmt.Errorf("approving %s: %w", srcID, err)
		}
		approved = append(approved, srcID)
		more, err := cascadeSignoffApproval(ctx, rd, srcID, seen)
		approved = append(approved, more...)
		if err != nil {
			return approved, err
		}
	}
	return approved, nil
}

// runSignoffHandOff implements bd signoff <id> --hand-off <resolver>: the
// sign-off of a disputed (or already handed-off) closed issue now rides on the
// resolver bead. It refuses anything that is not a dispute, so an agent cannot
// settle a sign-off the user never reviewed.
func runSignoffHandOff(ctx context.Context, rd issueops.Reader, d *types.IssueDetails, resolverArg string) error {
	id := d.ID
	if d.Status != types.StatusClosed {
		return HandleErrorRespectJSON("%s is %s; sign-off applies to closed issues", id, d.Status)
	}
	cur := signoffState(d.Metadata)
	if cur != signoffDisputed && cur != signoffHandedOff {
		shown := cur
		if shown == "" {
			shown = "none"
		}
		return HandleErrorRespectJSON("%s sign-off is %s; only a disputed sign-off can be handed off", id, shown)
	}
	resolver, err := resolveLabelTarget(ctx, resolverArg)
	if err != nil {
		return HandleErrorRespectJSON("hand-off target: %v", err)
	}
	if resolver == id {
		return HandleErrorRespectJSON("%s cannot resolve its own dispute; name another issue", id)
	}
	rdet, err := rd.Get(ctx, issueops.GetRequest{ID: resolver, BriefDeps: true})
	if err != nil {
		return HandleErrorRespectJSON("hand-off target %s: %v", resolver, err)
	}
	// Naming the bead it already rides on changes nothing: report and stop, so
	// a second run posts no duplicate comment.
	if cur == signoffHandedOff && metadataStringOf(d.Metadata, metaSignoffResolvedBy) == resolver {
		return reportSignoff(signoffReport{ID: id, State: signoffHandedOff, Followup: metadataStringOf(d.Metadata, metaSignoffFollowup), ResolvedBy: resolver, Note: metadataStringOf(d.Metadata, metaSignoffNote)})
	}
	// A resolver still awaiting the user's approval can be rejected, which closes
	// it with no sign-off to carry; bd close would then refuse that close for the
	// source it carries. Name a bead the user already approved, or approve it first.
	if approvalHeld(approvalState(rdet.Metadata)) {
		idArg, idNote := remedy.CommandArg(runtime.GOOS, resolver, "<issue-id>")
		return HandleErrorRespectJSON("hand-off target %s is still awaiting your approval; rejecting it would leave %s's sign-off with nothing to close it: approve it first (bd approval %s --approve) or name another issue%s", resolver, id, idArg, idNote)
	}
	// A hand-off back along its own chain would never settle. Only a bead still
	// handed_off carries a pointer that matters: an approved one keeps its
	// signoff_resolved_by as a record, which must not read as a loop.
	next := ""
	if signoffState(rdet.Metadata) == signoffHandedOff {
		next = metadataStringOf(rdet.Metadata, metaSignoffResolvedBy)
	}
	for hops := 0; next != "" && hops < 64; hops++ {
		if next == id {
			return HandleErrorRespectJSON("%s is already handed off to %s; handing %s off to it would loop", resolver, id, id)
		}
		nd, err := rd.Get(ctx, issueops.GetRequest{ID: next})
		if err != nil || signoffState(nd.Metadata) != signoffHandedOff {
			break
		}
		next = metadataStringOf(nd.Metadata, metaSignoffResolvedBy)
	}
	linked := false
	for _, dep := range rdet.Dependencies {
		if dep != nil && dep.ID == id {
			linked = true
			break
		}
	}
	if !linked {
		if err := addDiscoveredFromEdge(ctx, resolver, id); err != nil {
			return HandleErrorRespectJSON("signoff: linking %s to %s: %v", resolver, id, err)
		}
	}
	if err := addCommentAnyRoute(ctx, "signoff", id, currentActor(), fmt.Sprintf("Sign-off handed off to %s", resolver)); err != nil {
		return HandleErrorRespectJSON("signoff: commenting on %s: %v", id, err)
	}
	note := metadataStringOf(d.Metadata, metaSignoffNote)
	followup := metadataStringOf(d.Metadata, metaSignoffFollowup)
	// A resolver the user already approved will never be approved again, so the
	// cascade would never reach this bead: settle it now, by the same rule.
	if rdet.Status == types.StatusClosed && signoffState(rdet.Metadata) == signoffApproved {
		if err := applySignoffState(ctx, id, signoffApproved, "resolved by "+resolver, followup, resolver); err != nil {
			return HandleErrorRespectJSON("signoff: %s: %v", id, err)
		}
		also, err := cascadeSignoffApproval(ctx, rd, id, map[string]bool{id: true})
		if err != nil {
			return HandleErrorRespectJSON("signoff: %s approved, but approving what was handed off to it failed: %v", id, err)
		}
		return reportSignoff(signoffReport{ID: id, State: signoffApproved, Followup: followup, ResolvedBy: resolver, AlsoApproved: also})
	}
	if err := applySignoffState(ctx, id, signoffHandedOff, note, followup, resolver); err != nil {
		return HandleErrorRespectJSON("signoff: %s: %v", id, err)
	}
	return reportSignoff(signoffReport{ID: id, State: signoffHandedOff, Followup: followup, ResolvedBy: resolver, Note: note})
}

// addDiscoveredFromEdge records that resolver was discovered from source (the
// resolver depends on the source), through the same role bd dep add uses.
func addDiscoveredFromEdge(ctx context.Context, resolver, source string) error {
	edges := []issueops.DependencyEdge{{IssueID: resolver, DependsOnID: source, Type: types.DepDiscoveredFrom}}
	if usesProxiedServer() {
		return addDependencyEdgesProxied(ctx, edges, false)
	}
	opsCtx, err := issueOpsContext(ctx)
	if err != nil {
		return err
	}
	if err := addDependencyEdgesDirect(opsCtx, store, edges, false); err != nil {
		return err
	}
	commandDidWrite.Store(true)
	return commitPendingIfEmbedded(ctx, store, currentActor(), doltAutoCommitParams{
		Command:  "signoff",
		IssueIDs: []string{resolver, source},
	})
}

// disputePlacement is where a dispute's follow-up lands: under the nearest
// ancestor of the disputed issue that is not closed. Nothing is reopened.
type disputePlacement struct {
	ParentID string   // "" when no ancestor is open: the follow-up has no parent
	Labels   []string // that ancestor's labels minus the ones that park an issue
}

// maxDisputeAncestorHops bounds the walk up the parent chain, as the hand-off
// loop check does, so a cycle in parent-child edges cannot spin.
const maxDisputeAncestorHops = 64

// dependenciesUnread reports a detail view whose edge list failed to load: it
// counted edges but returned none, and not because all of them are cross-repo.
// The detail build is best effort (workapi.BuildIssueDetails), so Parent == nil
// alone cannot tell "no parent" from "the dependency read failed". If the count
// read and the list read both fail, this still reads as "no parent".
func dependenciesUnread(d *types.IssueDetails) bool {
	if d.DependencyCount == nil || *d.DependencyCount == 0 || len(d.Dependencies) > 0 {
		return false
	}
	return d.UnresolvableDependencies == nil || *d.UnresolvableDependencies < *d.DependencyCount
}

// disputeInheritedLabels is the parent's labels minus the ones that keep an
// issue out of an agent's queue: config awaiting_user.labels, config
// ready.exclude_labels and needs-approval (a dispute is never approval-stamped,
// so it could never clear that gate). The create role's own inheritance cannot
// subtract, so the labels are passed explicitly.
func disputeInheritedLabels(labels []string) []string {
	var skip []string
	skip = append(skip, configList(cfgAwaitingUserLabels, defaultAwaitingUserLabels)...)
	skip = append(skip, configList(cfgReadyExcludeLabels, nil)...)
	skip = append(skip, labelNeedsApproval)
	var kept []string
	for _, l := range labels {
		if !containsString(skip, l) {
			kept = append(kept, l)
		}
	}
	return kept
}

// placeDispute finds the nearest not-closed ancestor of the disputed issue.
// It only reads, and any read error (or an unreadable edge list) refuses the
// dispute before anything is written, so a failed read never turns into a
// silent top-level follow-up. A disputed issue with no parent, or whose
// ancestors are all closed, gets the zero placement: no parent.
func placeDispute(ctx context.Context, rd issueops.Reader, d *types.IssueDetails) (disputePlacement, error) {
	cur := d
	for hops := 0; hops < maxDisputeAncestorHops; hops++ {
		if cur.Parent == nil {
			if dependenciesUnread(cur) {
				return disputePlacement{}, fmt.Errorf("could not read the dependencies of %s, so its parent is unknown", cur.ID)
			}
			return disputePlacement{}, nil
		}
		p, err := rd.Get(ctx, issueops.GetRequest{ID: *cur.Parent, BriefDeps: true})
		if err != nil {
			return disputePlacement{}, fmt.Errorf("reading its parent %s: %w", *cur.Parent, err)
		}
		if p.Status != types.StatusClosed {
			return disputePlacement{ParentID: p.ID, Labels: disputeInheritedLabels(p.Labels)}, nil
		}
		cur = p
	}
	return disputePlacement{}, fmt.Errorf("more than %d ancestors above %s; is there a parent cycle?", maxDisputeAncestorHops, d.ID)
}

func createDisputeFollowup(ctx context.Context, rd issueops.Reader, d *types.IssueDetails, text string) (string, error) {
	placement, err := placeDispute(ctx, rd, d)
	if err != nil {
		return "", err
	}
	lifecycle, err := openIssueLifecycle()
	if err != nil {
		return "", err
	}
	opsCtx, err := issueOpsContext(ctx)
	if err != nil {
		return "", err
	}
	issueType := types.TypeTask
	if d.IssueType == types.TypeBug {
		issueType = types.TypeBug
	}
	// Every agent that works the follow-up reads its description, so the rule
	// for a different resolver goes here. The source ID is the store's: one
	// shell word in the command, or a placeholder named escaped after it.
	srcArg, srcNote := remedy.CommandArg(runtime.GOOS, d.ID, "<source-id>")
	description := fmt.Sprintf("The user disputed the sign-off of %s (%s):\n\n%s\n\nThis issue now carries that sign-off: approving it approves %s. If another issue ends up resolving the dispute instead, run: bd signoff %s --hand-off <that-issue-id>%s",
		d.ID, d.Title, text, d.ID, srcArg, srcNote)
	result, err := lifecycle.Create(opsCtx, issueops.CreateRequest{
		Actor: currentActor(),
		Issue: &types.Issue{
			Title:       "Dispute: " + d.Title,
			Description: description,
			Status:      types.StatusOpen,
			Priority:    d.Priority,
			IssueType:   issueType,
			Labels:      placement.Labels,
		},
		ParentID:     placement.ParentID,
		Dependencies: []issueops.CreateDependency{{TargetID: d.ID, Type: types.DepDiscoveredFrom}},
		IDPrefix:     createIDPrefixOverride(),
	})
	if err != nil {
		return "", err
	}
	commandDidWrite.Store(true)
	if result.Issue == nil {
		return "", fmt.Errorf("the create reported no issue")
	}
	return result.Issue.ID, nil
}

// signoffReport is what one bd signoff action reports.
type signoffReport struct {
	ID         string
	State      string
	Followup   string
	ResolvedBy string
	Note       string
	// Disputed marks the report of --dispute itself, which words its line
	// differently from a later --hand-off.
	Disputed bool
	// AlsoApproved lists the issues an approval cascaded to.
	AlsoApproved []string
}

func reportSignoff(r signoffReport) error {
	if jsonOutput {
		out := map[string]interface{}{"issue_id": r.ID, "signoff": r.State}
		if r.Followup != "" {
			out["followup"] = r.Followup
		}
		if r.ResolvedBy != "" {
			out["resolved_by"] = r.ResolvedBy
		}
		if r.Note != "" {
			out["note"] = r.Note
		}
		if len(r.AlsoApproved) > 0 {
			out["also_approved"] = r.AlsoApproved
		}
		return outputJSON(out)
	}
	switch {
	case r.State == signoffApproved:
		fmt.Printf("%s Signed off %s\n", ui.RenderPass("✓"), r.ID)
		for _, id := range r.AlsoApproved {
			fmt.Printf("%s Signed off %s (handed off to a bead just approved)\n", ui.RenderPass("✓"), id)
		}
	case r.State == signoffHandedOff && r.Disputed:
		fmt.Printf("%s Disputed %s; handed off to follow-up %s\n", ui.RenderPass("✓"), r.ID, r.ResolvedBy)
	case r.State == signoffHandedOff:
		fmt.Printf("%s Sign-off of %s handed off to %s\n", ui.RenderPass("✓"), r.ID, r.ResolvedBy)
	default:
		fmt.Printf("%s %s awaits sign-off\n", ui.RenderPass("✓"), r.ID)
	}
	return nil
}

type signoffView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Signoff  string `json:"signoff,omitempty"`
	At       string `json:"signoff_at,omitempty"`
	By       string `json:"signoff_by,omitempty"`
	Note     string `json:"signoff_note,omitempty"`
	Followup string `json:"signoff_followup,omitempty"`
	// ResolvedBy is the bead that carries a handed-off sign-off now.
	ResolvedBy string          `json:"signoff_resolved_by,omitempty"`
	Author     string          `json:"summary_author,omitempty"`
	Summary    json.RawMessage `json:"summary,omitempty"`
}

func showSignoff(d *types.IssueDetails) error {
	m := metadataMap(d.Metadata)
	get := func(k string) string {
		if v, ok := m[k]; ok {
			return metadataString(v)
		}
		return ""
	}
	v := signoffView{
		ID: d.ID, Title: d.Title, Status: string(d.Status),
		Signoff: get(metaSignoff), At: get(metaSignoffAt), By: get(metaSignoffBy),
		Note: get(metaSignoffNote), Followup: get(metaSignoffFollowup),
		ResolvedBy: get(metaSignoffResolvedBy),
	}
	c, body := latestSignoffSummary(d.Comments)
	if c != nil {
		v.Author = c.Author
		v.Summary = commentData(body)
	}
	if jsonOutput {
		return outputJSON(v)
	}
	state := v.Signoff
	if state == "" {
		state = "none"
	}
	fmt.Printf("%s %s [%s] sign-off: %s", d.ID, d.Title, d.Status, state)
	if v.At != "" {
		fmt.Printf(" (%s by %s)", v.At, v.By)
	}
	fmt.Println()
	if v.Note != "" {
		fmt.Printf("note: %s\n", v.Note)
	}
	if v.Followup != "" {
		fmt.Printf("follow-up: %s\n", v.Followup)
	}
	if v.ResolvedBy != "" {
		fmt.Printf("resolved by: %s\n", v.ResolvedBy)
	}
	if c == nil {
		fmt.Println("No sign-off summary.")
		return nil
	}
	fmt.Printf("\nSummary by %s, %s:\n%s\n", c.Author, c.CreatedAt.UTC().Format("2006-01-02 15:04"), renderSignoffSummary(body))
	return nil
}

func init() {
	signoffCmd.Flags().Bool("approve", false, "Sign off the closed issue")
	signoffCmd.Flags().String("dispute", "", "Dispute the sign-off: opens a follow-up issue carrying this text")
	signoffCmd.Flags().Bool("request", false, "Mark a closed issue as awaiting sign-off")
	signoffCmd.Flags().String("hand-off", "", "Hand a disputed sign-off to the issue that resolves it (state handed_off, signoff_resolved_by)")
	signoffCmd.Flags().String("note", "", "With --approve: a note recorded as signoff_note")
	signoffCmd.ValidArgsFunction = issueIDCompletion
	rootCmd.AddCommand(signoffCmd)

	// bd close: plan the sign-off before the close (so a missing summary
	// refuses before anything closes) and record it after, on both routes.
	registerCloseSignoffFlags(closeCmd)
	closeRunE := closeCmd.RunE
	closeCmd.RunE = func(cmd *cobra.Command, args []string) error {
		CheckReadonly("close")
		// The interactive last-touched fallback: resolve it here so sign-off
		// planning and the gate see the bead the close will close. The proxied
		// route has no last-touched fallback to mirror.
		if len(args) == 0 && !usesProxiedServer() {
			if lastTouched := GetLastTouchedID(); lastTouched != "" {
				args = []string{lastTouched}
			}
		}
		plan, err := planCloseSignoff(rootCtx, cmd, args)
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		// A parent whose closed children still await sign-off stays open, so a
		// dispute of one of them has an open ancestor to land under (beads-9y5).
		holds, gateErr := planSignoffGate(rootCtx, cmd, args, plan)
		force, _ := cmd.Flags().GetBool("force")
		warn, refuse := decideSignoffGate(holds, gateErr, force)
		if refuse != nil {
			return HandleErrorRespectJSON("%v", refuse)
		}
		if warn != "" {
			fmt.Fprintln(os.Stderr, warn)
		}
		// Only now, with the gate passed, does the summary comment go on the bead.
		if err := commitCloseSignoffSummary(rootCtx, plan); err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		closeErr := closeRunE(cmd, args)
		if force {
			warnSignoffHolds(rootCtx, holds)
		}
		if err := finishCloseSignoff(rootCtx, plan); err != nil && closeErr == nil {
			return HandleErrorRespectJSON("%v", err)
		}
		return closeErr
	}
}

package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/steveyegge/beads/internal/metrics"
	"github.com/steveyegge/beads/internal/remedy"
	"github.com/steveyegge/beads/internal/ui"
	"github.com/steveyegge/beads/issueops"
)

// validateHeartbeatArgs is heartbeat's cobra Args validation. With
// $BEADS_FOCUS unset it is exactly cobra.ExactArgs(1), with the same message;
// with it set the id may be omitted (the focus is heartbeaten) or named.
// Running as Args validation, it also refuses a malformed $BEADS_FOCUS before
// any store is opened, on both routes.
func validateHeartbeatArgs(cmd *cobra.Command, args []string) error {
	focus, err := focusIDs()
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	if len(focus) == 0 {
		return cobra.ExactArgs(1)(cmd, args)
	}
	return cobra.MaximumNArgs(1)(cmd, args)
}

var heartbeatCmd = &cobra.Command{
	Use:     "heartbeat [id]",
	Aliases: []string{"hb"},
	GroupID: "issues",
	Short:   "Refresh the lease on an issue you hold in_progress",
	Long: `Refresh the lease on an issue you currently hold in_progress.

A claim carries a lease that expires after a TTL: 60 minutes by default, or the
workspace's lease.ttl setting (bd config set lease.ttl 2h; a Go duration
greater than zero). Claims and heartbeats both use it, so a heartbeat renews the
lease for the TTL configured when it runs. A worker keeps its claim alive
by heartbeating faster than the TTL; once it stops (because it died), the lease
goes stale and 'bd reclaim' reverts the issue to ready so another worker can pick
it up. Heartbeat pushes lease_expires_at forward and stamps heartbeat_at = now.

Only the current owner may heartbeat. If the lease has already been reclaimed or
the issue closed, heartbeat fails so the worker learns to stop.

Leases live in an ephemeral, node-local table: a heartbeat that refreshes your
lease writes no Dolt commit and no history, so any cadence comfortably below
the TTL is fine. Only a re-arm (the first heartbeat of a claim that has no
lease, such as one set by a plain update) is recorded as a change to the issue
and committed, once. Leases are only enforceable on the node that granted them;
cross-machine claim visibility rides the issue's status and assignee, which do
commit.

With no id, heartbeat refreshes every bead in BEADS_FOCUS (ids separated by
spaces or commas; full ids only). A bead with no live claim (open, closed,
released or reclaimed) is skipped, not counted as a failure, so a session can
name all its beads while holding only some; a bead someone else holds, or an
unknown id, is a failure. It exits non-zero when any id fails or when none was
refreshed. With
--json the no-id form always prints an array of {"id","status",...} entries
(status heartbeat, skipped or error). With BEADS_FOCUS unset an id is required.

Examples:
  bd heartbeat bd-123
  bd hb bd-123
  BEADS_FOCUS="bd-123 bd-456" bd heartbeat`,
	Args:          validateHeartbeatArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		CheckReadonly("heartbeat")

		evt := metrics.NewCommandEvent("heartbeat")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		ctx := rootCtx

		// No id: the validator only lets this through with $BEADS_FOCUS set.
		if len(args) == 0 {
			return runHeartbeatFocus(ctx)
		}
		id := args[0]

		// One role on every route: the store's own
		// Heartbeater accessor on the direct routes — dolt, embedded dolt and
		// a registered HTTP backend, where it dials issues.heartbeat and an
		// older server is refused before the dial naming the token — and the
		// proxied-server provider's on the proxied one. On every leg a refresh
		// writes ONLY the lease row (no revision remint, no history, no Dolt
		// commit); a re-arm is recorded as a mutation and committed once.
		if usesProxiedServer() {
			return runHeartbeatProxied(ctx, id)
		}

		resolvedID, title, err := heartbeatDirectOne(ctx, id, false)
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		return renderHeartbeatSuccess(resolvedID, title)
	},
}

// heartbeatDirectOne refreshes the lease on one issue through the direct
// routes and returns its canonical id and title. exact requires the id to name
// an issue exactly (no abbreviation), which is how a $BEADS_FOCUS id is
// resolved; a typed id keeps the fuzzy resolution it always had.
//
// The errors come back with the text the command has always printed, wrapping
// the cause, so the single-id front door only prints them and the focus loop can
// still classify them with errors.Is.
func heartbeatDirectOne(ctx context.Context, id string, exact bool) (resolvedID, title string, err error) {
	var result *RoutedResult
	if exact {
		result, err = resolveAndGetIssueForMutationExact(ctx, store, id)
	} else {
		result, err = resolveAndGetIssueForMutation(ctx, store, id)
	}
	if err != nil {
		if result != nil {
			result.Close()
		}
		return "", "", fmt.Errorf("resolving %s: %w", id, err)
	}
	if result == nil || result.Issue == nil {
		if result != nil {
			result.Close()
		}
		return "", "", fmt.Errorf("issue %s not found", id)
	}
	defer result.Close()

	issueStore := result.Store
	if result.Routed {
		// The lease is the length of the workspace that holds the issue.
		if ctx, err = leaseTTLContextForStore(ctx, issueStore); err != nil {
			return "", "", fmt.Errorf("heartbeat %s: %w", result.ResolvedID, err)
		}
	}
	heartbeater, err := issueStore.Heartbeater()
	if err != nil {
		return "", "", fmt.Errorf("heartbeat %s: %w", result.ResolvedID, err)
	}
	if _, err := heartbeater.Heartbeat(ctx, issueops.HeartbeatRequest{
		Actor:   currentActor(),
		IssueID: result.ResolvedID,
	}); err != nil {
		return "", "", fmt.Errorf("heartbeat %s: %w", result.ResolvedID, err)
	}

	if err := commitPendingIfEmbedded(ctx, issueStore, currentActor(), doltAutoCommitParams{
		Command:  "heartbeat",
		IssueIDs: []string{result.ResolvedID},
	}); err != nil {
		return "", "", fmt.Errorf("failed to commit: %w", err)
	}

	SetLastTouchedID(result.ResolvedID)

	return result.ResolvedID, result.Issue.Title, nil
}

// renderHeartbeatSuccess prints the success shape every storage route shares —
// the direct path and the proxied-server path (runHeartbeatProxied) call
// exactly this code, so the --json contract workers parse
// ({"id","status":"heartbeat","owner"}) cannot drift between modes.
func renderHeartbeatSuccess(id, title string) error {
	if jsonOutput {
		return outputJSON(map[string]string{
			"id":     id,
			"status": "heartbeat",
			"owner":  currentActor(),
		})
	}
	fmt.Printf("%s Heartbeat %s (lease refreshed)\n", ui.RenderPass("✓"), formatFeedbackID(id, title))
	return nil
}

// heartbeatFocusEntry is one element of the --json array the no-id form prints.
type heartbeatFocusEntry struct {
	ID     string `json:"id"`
	Status string `json:"status"` // "heartbeat", "skipped" or "error"
	Owner  string `json:"owner,omitempty"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

// runHeartbeatFocus is `bd heartbeat` with no id: it refreshes every bead in
// $BEADS_FOCUS, in order, each resolved exactly. A bead the caller does not hold
// (issueops.ErrLeaseNotHeld) is skipped, not a failure, which is what lets a
// bundle lead heartbeat its whole focus when it claimed only some of the ids.
// Anything else is a failure. The exit is non-zero when any id failed or when
// none was refreshed, so a worker whose claims were all reclaimed still learns
// to stop.
func runHeartbeatFocus(ctx context.Context) error {
	ids, err := focusIDs()
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	if len(ids) == 0 {
		// Unreachable behind validateHeartbeatArgs, which demands an id then.
		return HandleErrorRespectJSON("accepts 1 arg(s), received 0")
	}

	entries := make([]heartbeatFocusEntry, 0, len(ids))
	var refreshed, failed int
	for _, id := range ids {
		resolvedID, title, err := heartbeatFocusOne(ctx, id)
		switch {
		case err == nil:
			refreshed++
			entries = append(entries, heartbeatFocusEntry{ID: resolvedID, Status: "heartbeat", Owner: currentActor()})
			if !jsonOutput {
				fmt.Printf("%s Heartbeat %s (lease refreshed)\n", ui.RenderPass("✓"), formatFeedbackID(resolvedID, title))
			}
		case errors.Is(err, issueops.ErrLeaseNotHeld):
			entries = append(entries, heartbeatFocusEntry{ID: id, Status: "skipped", Reason: "not held"})
			if !jsonOutput {
				fmt.Printf("%s %s skipped (not held)\n", ui.RenderMuted("-"), id)
			}
		default:
			failed++
			entries = append(entries, heartbeatFocusEntry{ID: id, Status: "error", Error: err.Error()})
			if !jsonOutput {
				fmt.Fprintf(os.Stderr, "%s %s: %s\n", ui.RenderFail("✗"), id, remedy.PrintedMessage(err))
			}
		}
	}

	if jsonOutput {
		if err := outputJSON(entries); err != nil {
			return err
		}
	}
	switch {
	case failed > 0:
		if jsonOutput {
			return &exitError{Code: 1}
		}
		return HandleError("heartbeat: %d of %d ids in %s failed", failed, len(ids), focusEnv)
	case refreshed == 0:
		if jsonOutput {
			return &exitError{Code: 1}
		}
		return HandleError("heartbeat: no id in %s has a lease you hold", focusEnv)
	}
	return nil
}

// heartbeatFocusOne refreshes one focus id on whichever route the workspace
// uses, resolving it exactly.
func heartbeatFocusOne(ctx context.Context, id string) (resolvedID, title string, err error) {
	if usesProxiedServer() {
		issue, err := heartbeatProxiedOne(ctx, id)
		if err != nil {
			return "", "", err
		}
		return issue.ID, issue.Title, nil
	}
	return heartbeatDirectOne(ctx, id, true)
}

func init() {
	heartbeatCmd.ValidArgsFunction = issueIDCompletion
	rootCmd.AddCommand(heartbeatCmd)
}

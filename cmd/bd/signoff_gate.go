package main

// The sign-off close gate (beads-9y5): a parent does not close while one of its
// closed children still awaits the user's sign-off, so a dispute of that child
// (beads-lp0) always finds an open ancestor to land under.
//
// The gate reads only the stored sign-off state of the children (metadata
// signoff), never signoff.types / signoff.labels: config decides which beads get
// a state when they close, the gate reads the state. A child with no state, or
// with an approved, handed_off or waived one, never holds its parent. It lives
// in the CLI wrapper around bd close, not in the issueops engine, because
// sign-off is CLI metadata the engine and the HTTP API have no vocabulary for.
//
// Not gated, on purpose: the molecule-root auto-close (it runs inside the
// engine's batch transaction, and the step's pending state is written after
// it), bd approval --reject (the user's own call), bd update --status closed
// (it bypasses every other sign-off rule too) and the bd serve HTTP close.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/issueops"
)

// signoffHoldNamedMax is how many held children a refusal names before it
// says "and N more".
const signoffHoldNamedMax = 5

// signoffHeldChild is one child whose unsettled sign-off holds its parent open.
type signoffHeldChild struct{ ID, State string }

// signoffHold is one close target held open by such children.
type signoffHold struct {
	ParentID string
	Children []signoffHeldChild
}

// signoffUnsettled reports whether a sign-off state holds the parent open.
// disputed is unsettled: bd signoff --dispute hands the sign-off off at once,
// so a bead still in disputed comes from older or hand-written data that
// nobody has taken over.
func signoffUnsettled(state string) bool {
	return state == signoffPending || state == signoffDisputed
}

// signoffParentID reads a bead's computed parent ("" for none).
func signoffParentID(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// signoffHeldChildren lists parentID's closed children whose sign-off is
// unsettled, plus planned: the children this same command will leave pending
// once it has closed them (their state is written after the close, so a read
// alone would not see them). Open children are the engine's rule, not this one.
func signoffHeldChildren(ctx context.Context, rd issueops.Reader, parentID string, planned []string) ([]signoffHeldChild, error) {
	unlimited := 0
	page, err := rd.List(ctx, issueops.ListRequest{
		ParentID:       parentID,
		Status:         string(types.StatusClosed),
		HasMetadataKey: metaSignoff,
		Limit:          &unlimited,
		SkipCounts:     true,
	})
	if err != nil {
		return nil, err
	}
	var held []signoffHeldChild
	seen := map[string]bool{}
	for _, item := range page.Items {
		if item == nil || item.Issue == nil {
			continue
		}
		if state := signoffState(item.Metadata); signoffUnsettled(state) && !seen[item.ID] {
			seen[item.ID] = true
			held = append(held, signoffHeldChild{ID: item.ID, State: state})
		}
	}
	for _, id := range planned {
		if !seen[id] {
			seen[id] = true
			held = append(held, signoffHeldChild{ID: id, State: signoffPending})
		}
	}
	sort.Slice(held, func(i, j int) bool { return held[i].ID < held[j].ID })
	return held, nil
}

// planSignoffGate returns the holds on this command's close targets. It
// refuses nothing itself; the caller decides by --force. A read error fails
// closed: a silent pass is the hole the gate exists to close.
func planSignoffGate(ctx context.Context, cmd *cobra.Command, args []string, plan *closeSignoffPlan) ([]signoffHold, error) {
	ids := closeSignoffIDs(cmd, args)
	if len(ids) == 0 {
		return nil, nil
	}
	rd, err := openIssueReader()
	if err != nil {
		return nil, fmt.Errorf("cannot close %s: could not check the sign-off of their children: %w", strings.Join(ids, ", "), err)
	}
	var holds []signoffHold
	done := map[string]bool{}
	for _, raw := range ids {
		id, err := resolveLabelTarget(ctx, raw)
		if err != nil || done[id] {
			// The close reports unresolvable ids its own way.
			continue
		}
		done[id] = true
		d, err := rd.Get(ctx, issueops.GetRequest{ID: id, BriefDeps: true})
		if err != nil || d.Status == types.StatusClosed {
			// A re-close changes nothing, so refusing it keeps nothing open.
			continue
		}
		var planned []string
		if plan != nil {
			for _, item := range plan.items {
				if item.state == signoffPending && item.parent == id {
					planned = append(planned, item.id)
				}
			}
		}
		children, err := signoffHeldChildren(ctx, rd, id, planned)
		if err != nil {
			return nil, fmt.Errorf("cannot close %s: could not check the sign-off of its children: %v", printedIssueID(id), err)
		}
		if len(children) > 0 {
			holds = append(holds, signoffHold{ParentID: id, Children: children})
		}
	}
	return holds, nil
}

// decideSignoffGate turns the gate's result into what the close wrapper does.
// A hold, or a failed read of the children (the gate fails closed), refuses the
// close unless --force is set; --force closes anyway, and a failed read then
// leaves a warning for stderr (the holds themselves are warned about after the
// close, by warnSignoffHolds, for the targets that really closed).
func decideSignoffGate(holds []signoffHold, gateErr error, force bool) (warn string, refuse error) {
	switch {
	case gateErr != nil && !force:
		return "", fmt.Errorf("%v (use --force to override)", gateErr)
	case gateErr != nil:
		return fmt.Sprintf("warning: %v; closing anyway (--force)", gateErr), nil
	case len(holds) > 0 && !force:
		return "", errors.New(signoffHoldRefusal(holds))
	}
	return "", nil
}

// signoffHoldChildList names up to signoffHoldNamedMax held children with
// their state, then "and N more".
func signoffHoldChildList(children []signoffHeldChild, withState bool) string {
	var parts []string
	for i, c := range children {
		if i == signoffHoldNamedMax {
			parts = append(parts, fmt.Sprintf("and %d more", len(children)-signoffHoldNamedMax))
			break
		}
		if withState {
			parts = append(parts, fmt.Sprintf("%s %s", printedIssueID(c.ID), c.State))
		} else {
			parts = append(parts, printedIssueID(c.ID))
		}
	}
	return strings.Join(parts, ", ")
}

// signoffHoldRefusal is the refusal text, one line per held close target.
func signoffHoldRefusal(holds []signoffHold) string {
	lines := make([]string, 0, len(holds))
	for _, h := range holds {
		lines = append(lines, fmt.Sprintf("cannot close %s: %d child issue(s) await the user's sign-off (%s); settle them with 'bd signoff <id> --approve' or '--dispute', or use --force to override",
			printedIssueID(h.ParentID), len(h.Children), signoffHoldChildList(h.Children, true)))
	}
	return strings.Join(lines, "\n")
}

// warnSignoffHolds prints the --force warning on stderr for each held target
// the close actually closed.
func warnSignoffHolds(ctx context.Context, holds []signoffHold) {
	if len(holds) == 0 {
		return
	}
	rd, err := openIssueReader()
	if err != nil {
		return
	}
	for _, h := range holds {
		d, err := rd.Get(ctx, issueops.GetRequest{ID: h.ParentID, BriefDeps: true})
		if err != nil || d.Status != types.StatusClosed {
			continue
		}
		fmt.Fprintf(os.Stderr, "warning: closing %s with %d child issue(s) still awaiting sign-off (%s)\n",
			printedIssueID(h.ParentID), len(h.Children), signoffHoldChildList(h.Children, false))
	}
}

// filterSignoffHeldEpics drops the epics that bd epic close-eligible must not
// close because a closed child still awaits sign-off (there is no override: a
// held epic is not eligible). Each dropped epic is named on stderr. An epic
// whose children cannot be read is dropped too, with a note, rather than
// failing the whole sweep. The stdout/JSON shape is unchanged: held epics are
// simply absent.
func filterSignoffHeldEpics(ctx context.Context, rd issueops.Reader, epics []*types.EpicStatus) (kept []*types.EpicStatus, held []signoffHold) {
	for _, e := range epics {
		if e == nil || e.Epic == nil {
			continue
		}
		children, err := signoffHeldChildren(ctx, rd, e.Epic.ID, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "note: %s stays open: could not check the sign-off of its children: %v\n", printedIssueID(e.Epic.ID), err)
			continue
		}
		if len(children) == 0 {
			kept = append(kept, e)
			continue
		}
		held = append(held, signoffHold{ParentID: e.Epic.ID, Children: children})
		fmt.Fprintf(os.Stderr, "note: %s stays open: %d child issue(s) await the user's sign-off\n", printedIssueID(e.Epic.ID), len(children))
	}
	return kept, held
}

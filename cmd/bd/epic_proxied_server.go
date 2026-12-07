package main

import (
	"context"
	"fmt"
	"os"

	"github.com/steveyegge/beads/internal/storage/domain"
	"github.com/steveyegge/beads/internal/storage/uow"
)

func runEpicStatusProxiedServer(ctx context.Context, eligibleOnly bool) error {
	uw, err := openProxiedListUOW(ctx)
	if err != nil {
		return HandleError("%v", err)
	}
	defer uw.Close(ctx)

	epics, err := uw.IssueUseCase().GetEpicsEligibleForClosure(ctx)
	if err != nil {
		return HandleErrorRespectJSON("getting epic status: %v", err)
	}
	return renderEpicStatus(epics, eligibleOnly)
}

func runCloseEligibleEpicsProxiedServer(ctx context.Context, dryRun bool, reason string) error {
	uw, err := openProxiedListUOW(ctx)
	if err != nil {
		return HandleError("%v", err)
	}
	epics, err := uw.IssueUseCase().GetEpicsEligibleForClosure(ctx)
	if err != nil {
		uw.Close(ctx)
		return HandleErrorRespectJSON("getting eligible epics: %v", err)
	}
	eligibleEpics := filterEligibleEpics(epics)
	uw.Close(ctx)

	// An epic with a closed child still awaiting sign-off is not eligible. The
	// real close below re-reads inside its transaction, so it skips these ids.
	if len(eligibleEpics) > 0 {
		rd, err := openIssueReader()
		if err != nil {
			return HandleErrorRespectJSON("checking the sign-off of epic children: %v", err)
		}
		eligibleEpics, _ = filterSignoffHeldEpics(ctx, rd, eligibleEpics)
	}
	// Only these cleared ids may close: the transaction re-reads eligibility, and
	// an epic the gate held, could not read, or never saw must stay open.
	keep := make(map[string]bool, len(eligibleEpics))
	for _, e := range eligibleEpics {
		keep[e.Epic.ID] = true
	}

	if len(eligibleEpics) == 0 {
		return outputNoEligibleEpics(reason)
	}
	if dryRun {
		return outputCloseEligibleDryRun(eligibleEpics, reason)
	}

	if uowProvider == nil {
		return HandleError("proxied-server UOW provider not initialized")
	}

	closedIDs, err := uow.RunTxResult(ctx, uowProvider, func(ctx context.Context, uw uow.UnitOfWork) ([]string, string, error) {
		epics, err := uw.IssueUseCase().GetEpicsEligibleForClosure(ctx)
		if err != nil {
			return nil, "", err
		}
		var closed []string
		for _, epicStatus := range filterEligibleEpics(epics) {
			if !keep[epicStatus.Epic.ID] {
				continue
			}
			if _, err := uw.IssueUseCase().CloseIssue(ctx, epicStatus.Epic.ID, domain.CloseIssueParams{Reason: reason}, "system"); err != nil {
				fmt.Fprintf(os.Stderr, "Error closing %s: %v\n", epicStatus.Epic.ID, err)
				continue
			}
			closed = append(closed, epicStatus.Epic.ID)
		}
		return closed, "epic: close eligible", nil
	})
	if err != nil {
		return HandleErrorRespectJSON("%v", err)
	}
	if len(closedIDs) > 0 {
		commandDidWrite.Store(true)
	}
	return outputCloseEligibleResult(closedIDs, reason)
}

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/steveyegge/beads/internal/storage"
	"github.com/steveyegge/beads/issueops"
)

// noCurrentIssueMessage is what --current says when nothing answers, on both
// routes.
const noCurrentIssueMessage = "no current issue found (no " + focusEnv + ", in-progress, hooked, or recently touched issues)"

// resolveCurrentIssueID determines the current active issue for the agent.
// Priority: $BEADS_FOCUS's primary > in-progress assigned to actor > hooked >
// last touched.
//
// A session that named its beads in BEADS_FOCUS has said what it works on, so
// that outranks every guess. The primary is checked exactly and must exist: an
// id that is gone is an error naming the variable, never a silent fall-through
// to some other issue. With BEADS_FOCUS unset the order is what it always was.
//
// The lookup is the library's (issueops.FindCurrentIssue, over the Querier
// role every backend serves: queryIssues on a remote one), and both routes ask
// it: the direct route with store.Querier(), the proxied route with the
// provider's. What stays here is CLI policy: who the actor is, and the
// last-touched fallback, which is a file in this workspace.
//
// A failed read is an error. The fallback answers "nothing is in progress",
// and only reads that answered may say so: taking the http backend's refusal
// for a miss is what printed the wrong issue with exit 0.
func resolveCurrentIssueID(ctx context.Context) (string, error) {
	focus, err := focusIDs()
	if err != nil {
		return "", err
	}
	if len(focus) > 0 {
		return resolveFocusPrimary(ctx, focus[0])
	}

	var querier issueops.Querier
	if usesProxiedServer() {
		q, err := proxiedQuerier()
		if err != nil {
			return "", fmt.Errorf("finding the current issue: %w", err)
		}
		querier = q
	} else if store != nil {
		q, err := store.Querier()
		if err != nil {
			return "", fmt.Errorf("finding the current issue: %w", err)
		}
		querier = q
	}
	return resolveCurrentIssueIDFrom(ctx, querier, getActorWithGit, GetLastTouchedID)
}

// resolveFocusPrimary checks that $BEADS_FOCUS's primary names an issue exactly
// and returns its canonical id. It reads only: a routed store is opened
// read-only, and nothing is touched.
func resolveFocusPrimary(ctx context.Context, id string) (string, error) {
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("%s names %s: %w", focusEnv, id, err)
	}
	if usesProxiedServer() {
		issue, err := proxiedHeartbeatTarget(ctx, id)
		if err != nil {
			var open *proxiedOpenError
			if errors.As(err, &open) {
				return "", fmt.Errorf("finding the current issue: %w", open.err)
			}
			return fail(err)
		}
		return issue.ID, nil
	}
	if store == nil {
		return "", fmt.Errorf("finding the current issue: no store is open")
	}
	result, err := resolveAndGetIssueExactReadOnly(ctx, store, id)
	if err != nil {
		if result != nil {
			result.Close()
		}
		return fail(err)
	}
	if result == nil || result.Issue == nil {
		if result != nil {
			result.Close()
		}
		return fail(fmt.Errorf("issue %s not found", id))
	}
	defer result.Close()
	return result.ResolvedID, nil
}

// resolveAndGetIssueExactReadOnly is resolveAndGetIssueForMutationExact's
// read-intent twin: the same exact match per store and the same routed
// fallbacks, with routed stores opened read-only, so a display command cannot
// open a foreign store for writing.
func resolveAndGetIssueExactReadOnly(ctx context.Context, localStore storage.DoltStorage, id string) (*RoutedResult, error) {
	result, err := resolveAndGetFromStoreExact(ctx, localStore, id, false)
	if err == nil {
		return result, nil
	}
	if !isNotFoundErr(err) {
		return nil, err
	}
	var refusal error
	prefixResult, prefixErr := resolveViaPrefixRoutingWithAccess(ctx, id, false, true)
	switch {
	case prefixErr == nil:
		return prefixResult, nil
	case isRoutedResolutionRefusal(prefixErr):
		refusal = prefixErr
	case isRoutingFailure(prefixErr):
		return nil, prefixErr
	}
	autoResult, autoErr := resolveViaAutoRoutingWithAccess(ctx, localStore, id, false, true)
	switch {
	case autoErr == nil:
		return autoResult, nil
	case refusal != nil:
		return nil, refusal
	case isRoutingFailure(autoErr):
		return nil, autoErr
	}
	return nil, err
}

func resolveCurrentIssueIDFrom(ctx context.Context, querier issueops.Querier, currentActor func() string, fallback func() string) (string, error) {
	if querier == nil {
		return fallback(), nil
	}
	id, err := issueops.FindCurrentIssue(ctx, querier, currentActor())
	if err != nil {
		return "", err
	}
	if id == "" {
		return fallback(), nil
	}
	return id, nil
}

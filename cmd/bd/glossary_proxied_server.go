package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/steveyegge/beads/internal/storage/uow"
)

// Proxied-server handlers for `bd glossary`. The glossary is a prefix layer
// (kv.glossary.*) over the config table, so these mirror kv_proxied_server.go:
// one RunTx per write invocation, holding the read, the rename-delete and the
// set, with a real commit message; RunTxRead for reads. Term and definition
// validation happen in the RunE before dispatch, and presentation goes through
// the shared printGlossary* helpers so output cannot drift from the direct path.
//
// The underlying storage error is passed through %v unmodified, as for kv:
// callers retry on the 'Merge conflict detected' substrings.

// readGlossaryConfigProxied reads the glossary rows inside a unit of work,
// through the prefix fast path when the role offers it.
func readGlossaryConfigProxied(ctx context.Context, uw uow.UnitOfWork) (map[string]string, error) {
	cfg := uw.ConfigUseCase()
	if pr, ok := cfg.(configPrefixReader); ok {
		return pr.GetConfigByPrefix(ctx, glossaryConfigPrefix)
	}
	return cfg.GetAllConfig(ctx)
}

func runGlossarySetProxiedServer(ctx context.Context, term, definition string) error {
	if uowProvider == nil {
		return HandleErrorRespectJSON("proxied-server UOW provider not initialized")
	}

	err := uow.RunTx(ctx, uowProvider, func(ctx context.Context, uw uow.UnitOfWork) (string, error) {
		all, err := readGlossaryConfigProxied(ctx, uw)
		if err != nil {
			return "", err
		}
		cfg := uw.ConfigUseCase()
		for _, key := range glossaryStaleKeys(glossaryEntriesFromConfig(all), term) {
			if err := cfg.DeleteConfig(ctx, key); err != nil {
				return "", err
			}
		}
		if err := cfg.SetConfig(ctx, glossaryConfigPrefix+term, definition); err != nil {
			return "", err
		}
		return fmt.Sprintf("bd: glossary set %s", term), nil
	})
	if err != nil {
		return HandleErrorRespectJSON("setting glossary term: %v", err)
	}
	commandDidWrite.Store(true)

	return printGlossarySetResult(term, definition)
}

func runGlossaryGetProxiedServer(ctx context.Context, term string) error {
	if uowProvider == nil {
		return HandleErrorRespectJSON("proxied-server UOW provider not initialized")
	}

	all, err := uow.RunTxRead(ctx, uowProvider, readGlossaryConfigProxied)
	if err != nil {
		return HandleErrorRespectJSON("reading glossary: %v", err)
	}
	matches := glossaryMatches(glossaryEntriesFromConfig(all), term)
	if len(matches) == 0 {
		return printGlossaryGetResult(term, false, glossaryEntry{})
	}
	return printGlossaryGetResult(term, true, matches[0])
}

func runGlossaryListProxiedServer(ctx context.Context) error {
	if uowProvider == nil {
		return HandleErrorRespectJSON("proxied-server UOW provider not initialized")
	}

	all, err := uow.RunTxRead(ctx, uowProvider, readGlossaryConfigProxied)
	if err != nil {
		return HandleErrorRespectJSON("listing glossary: %v", err)
	}
	return printGlossaryListResult(glossaryEntriesFromConfig(all))
}

func runGlossaryRemoveProxiedServer(ctx context.Context, term string) error {
	if uowProvider == nil {
		return HandleErrorRespectJSON("proxied-server UOW provider not initialized")
	}

	var removed string
	err := uow.RunTx(ctx, uowProvider, func(ctx context.Context, uw uow.UnitOfWork) (string, error) {
		all, err := readGlossaryConfigProxied(ctx, uw)
		if err != nil {
			return "", err
		}
		matches := glossaryMatches(glossaryEntriesFromConfig(all), term)
		if len(matches) == 0 {
			return "", errGlossaryTermMissing
		}
		for _, m := range matches {
			if err := uw.ConfigUseCase().DeleteConfig(ctx, glossaryConfigPrefix+m.Term); err != nil {
				return "", err
			}
		}
		removed = matches[0].Term
		return fmt.Sprintf("bd: glossary remove %s", removed), nil
	})
	if err != nil {
		if errors.Is(err, errGlossaryTermMissing) {
			return HandleErrorRespectJSON("no glossary term %q", term)
		}
		return HandleErrorRespectJSON("removing glossary term: %v", err)
	}
	commandDidWrite.Store(true)

	return printGlossaryRemoveResult(removed)
}

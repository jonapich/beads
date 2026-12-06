package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/types"
)

func TestApprovalHeld(t *testing.T) {
	for state, want := range map[string]bool{
		approvalPending:          true,
		approvalChangesRequested: true,
		approvalApproved:         false,
		approvalRejected:         false,
		"":                       false,
	} {
		if got := approvalHeld(state); got != want {
			t.Errorf("approvalHeld(%q) = %t, want %t", state, got, want)
		}
	}
}

func TestApprovalPatchChangesRequestedKeepsLabel(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := approvalPatch(approvalChangesRequested, "split the API part", now)
	if string(p.Metadata.Set[metaApproval]) != `"changes_requested"` || string(p.Metadata.Set[metaApprovalNote]) != `"split the API part"` {
		t.Errorf("set = %v", p.Metadata.Set)
	}
	if len(p.Labels.Add) != 1 || p.Labels.Add[0] != labelNeedsApproval || len(p.Labels.Remove) != 0 {
		t.Errorf("labels = %+v, want needs-approval kept", p.Labels)
	}
}

func TestApprovalClaimRefusalFor(t *testing.T) {
	sent := json.RawMessage(`{"approval":"changes_requested"}`)
	err := approvalClaimRefusalFor("bd-1", []string{"a", labelNeedsApproval}, sent)
	if err == nil {
		t.Fatal("changes_requested bead was not refused")
	}
	want := "bd-1 has changes requested by the user (bd comments bd-1 --kind user --last): revise it, then bd approval bd-1 --request; it can't be claimed yet"
	if err.Error() != want {
		t.Errorf("refusal = %q, want %q", err.Error(), want)
	}

	// Pending, and a changes_requested state without the label, fall back to the
	// original wording or to no refusal.
	pending := json.RawMessage(`{"approval":"pending"}`)
	got := approvalClaimRefusalFor("bd-1", []string{labelNeedsApproval}, pending)
	old := approvalClaimRefusal("bd-1", []string{labelNeedsApproval})
	if got == nil || old == nil || got.Error() != old.Error() {
		t.Errorf("pending refusal = %v, want %v", got, old)
	}
	if err := approvalClaimRefusalFor("bd-1", []string{"a"}, sent); err != nil {
		t.Errorf("unlabelled bead refused: %v", err)
	}
}

func TestFormatApprovalBlockChangesRequested(t *testing.T) {
	sent := &types.Issue{Metadata: json.RawMessage(`{"approval":"changes_requested","approval_note":"split it"}`)}
	if got := formatApprovalBlock(sent); !strings.Contains(got, "APPROVAL:") || !strings.Contains(got, "changes_requested (split it)") {
		t.Errorf("changes_requested block = %q", got)
	}
}

// bd list --approval validates against approvalStates.
func TestApprovalStatesAcceptChangesRequested(t *testing.T) {
	if !containsString(approvalStates, approvalChangesRequested) {
		t.Errorf("approvalStates = %v lacks %s", approvalStates, approvalChangesRequested)
	}
}

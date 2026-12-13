package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/types"
)

func TestApprovalActPatchReviseWithWait(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := approvalActPatch(nil, approvalChangesRequested, "need a capture", &approvalWaitReq{Kind: "capture", Note: "lane 4"}, now)
	for key, want := range map[string]string{
		metaApproval:     `"changes_requested"`,
		metaApprovalNote: `"need a capture"`,
		metaApprovalWait: `"capture"`,
		metaWait:         `"capture"`,
		metaWaitNote:     `"lane 4"`,
		metaWaitAt:       `"2026-01-02T03:04:05Z"`,
	} {
		if got := string(p.Metadata.Set[key]); got != want {
			t.Errorf("set[%s] = %s, want %s", key, got, want)
		}
	}
	if _, ok := p.Metadata.Set[metaWaitBy]; !ok {
		t.Errorf("wait_by not set: %v", p.Metadata.Set)
	}
	if len(p.Labels.Add) != 1 || p.Labels.Add[0] != labelNeedsApproval {
		t.Errorf("labels = %+v, want needs-approval kept", p.Labels)
	}
	assertNoSetUnsetOverlap(t, p.Metadata.Set, p.Metadata.Unset)

	// Without a wait note, a note left by an earlier wait is dropped.
	p = approvalActPatch(nil, approvalChangesRequested, "x", &approvalWaitReq{Kind: "mock"}, now)
	if !slices.Contains(p.Metadata.Unset, metaWaitNote) {
		t.Errorf("unset = %v, want wait_note", p.Metadata.Unset)
	}
	assertNoSetUnsetOverlap(t, p.Metadata.Set, p.Metadata.Unset)
}

func TestApprovalActPatchBareReviseTouchesNoWait(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// A wait the agent set itself carries no approval_wait marker: never touched.
	meta := json.RawMessage(`{"wait":"build","wait_at":"x","wait_by":"agent"}`)
	for _, state := range []string{approvalChangesRequested, approvalPending, approvalApproved, approvalRejected} {
		p := approvalActPatch(meta, state, "", nil, now)
		for _, k := range append([]string{metaApprovalWait}, waitMetadataKeys...) {
			if slices.Contains(p.Metadata.Unset, k) {
				t.Errorf("%s: unset %v touches %s", state, p.Metadata.Unset, k)
			}
			if _, ok := p.Metadata.Set[k]; ok {
				t.Errorf("%s: set touches %s", state, k)
			}
		}
	}
}

func TestApprovalActPatchClearsTheRevisesWait(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	meta := json.RawMessage(`{"approval":"changes_requested","approval_wait":"capture","wait":"capture","wait_note":"n","wait_at":"x","wait_by":"u"}`)
	for _, state := range []string{approvalPending, approvalApproved, approvalRejected, approvalChangesRequested} {
		p := approvalActPatch(meta, state, "", nil, now)
		want := append([]string{metaApprovalWait}, waitMetadataKeys...)
		for _, k := range want {
			if !slices.Contains(p.Metadata.Unset, k) {
				t.Errorf("%s: unset = %v, want %s", state, p.Metadata.Unset, k)
			}
		}
		assertNoSetUnsetOverlap(t, p.Metadata.Set, p.Metadata.Unset)
	}

	// The marker is dropped, but a wait that moved on to another kind stays.
	moved := json.RawMessage(`{"approval_wait":"capture","wait":"build"}`)
	p := approvalActPatch(moved, approvalPending, "", nil, now)
	if !slices.Contains(p.Metadata.Unset, metaApprovalWait) || slices.Contains(p.Metadata.Unset, metaWait) {
		t.Errorf("unset = %v, want the marker only", p.Metadata.Unset)
	}
	// A stale marker with no wait left only drops the marker.
	stale := json.RawMessage(`{"approval_wait":"capture"}`)
	p = approvalActPatch(stale, approvalPending, "", nil, now)
	if !slices.Contains(p.Metadata.Unset, metaApprovalWait) || slices.Contains(p.Metadata.Unset, metaWait) {
		t.Errorf("unset = %v, want the marker only", p.Metadata.Unset)
	}
}

func TestApprovalWaitDisplay(t *testing.T) {
	meta := json.RawMessage(`{"approval":"changes_requested","approval_note":"need a shot","approval_wait":"capture","wait":"capture","wait_note":"lane 4"}`)
	got := formatApprovalBlock(&types.Issue{Metadata: meta})
	if !strings.Contains(got, "changes_requested (need a shot) — waiting on capture: lane 4") {
		t.Errorf("block = %q", got)
	}
	bare := formatApprovalBlock(&types.Issue{Metadata: json.RawMessage(`{"approval":"changes_requested","approval_note":"x"}`)})
	if strings.Contains(bare, "waiting on") {
		t.Errorf("bare block = %q", bare)
	}

	err := approvalClaimRefusalFor("bd-1", []string{labelNeedsApproval}, meta)
	if err == nil || !strings.Contains(err.Error(), "waits on a capture") || !strings.Contains(err.Error(), "bd link add bd-1 --kind capture") {
		t.Errorf("refusal = %v", err)
	}
}

func TestLinkExtraPatch(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sentBack := `{"approval":"changes_requested","approval_wait":"capture","wait":"capture","wait_at":"x","wait_by":"u"}`
	cases := []struct {
		name       string
		meta       string
		status     types.Status
		kind       string
		wantEnded  bool
		wantBack   bool
		wantUnsets []string
	}{
		{"revise wait met", sentBack, types.StatusOpen, "capture", true, true,
			[]string{metaWait, metaWaitNote, metaWaitAt, metaWaitBy, metaApprovalWait, metaApprovalNote}},
		{"other kind", sentBack, types.StatusOpen, "mock", false, false, nil},
		{"closed", sentBack, types.StatusClosed, "capture", true, false, []string{metaWait}},
		{"bare revise, no wait", `{"approval":"changes_requested"}`, types.StatusOpen, "capture", false, false, nil},
		{"agent's own wait", `{"approval":"changes_requested","wait":"capture"}`, types.StatusOpen, "capture", true, false, []string{metaWait}},
		{"wait cleared since", `{"approval":"changes_requested","approval_wait":"capture"}`, types.StatusOpen, "capture", false, false, nil},
		{"wait moved on", `{"approval":"changes_requested","approval_wait":"capture","wait":"build"}`, types.StatusOpen, "capture", false, false, nil},
		{"not changes_requested", `{"approval":"pending","approval_wait":"capture","wait":"capture"}`, types.StatusOpen, "capture", true, false, []string{metaWait}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			patch, ended, back := linkExtraPatch(metadataMap(json.RawMessage(c.meta)), c.status, c.kind, now)
			if ended != c.wantEnded || back != c.wantBack {
				t.Fatalf("ended=%t back=%t, want ended=%t back=%t", ended, back, c.wantEnded, c.wantBack)
			}
			for _, k := range c.wantUnsets {
				if !slices.Contains(patch.Metadata.Unset, k) {
					t.Errorf("unset = %v, want %s", patch.Metadata.Unset, k)
				}
			}
			if c.wantBack {
				if string(patch.Metadata.Set[metaApproval]) != `"pending"` {
					t.Errorf("set = %v, want approval=pending", patch.Metadata.Set)
				}
				if len(patch.Labels.Add) != 1 || patch.Labels.Add[0] != labelNeedsApproval {
					t.Errorf("labels = %+v, want needs-approval kept", patch.Labels)
				}
			} else if len(patch.Metadata.Set) != 0 || len(patch.Labels.Add) != 0 || len(patch.Labels.Remove) != 0 {
				t.Errorf("a non-return changed approval: %+v", patch)
			}
			assertNoSetUnsetOverlap(t, patch.Metadata.Set, patch.Metadata.Unset)
		})
	}
}

func assertNoSetUnsetOverlap(t *testing.T, set map[string]json.RawMessage, unset []string) {
	t.Helper()
	for _, k := range unset {
		if _, ok := set[k]; ok {
			t.Errorf("key %s is in both Set and Unset", k)
		}
	}
}

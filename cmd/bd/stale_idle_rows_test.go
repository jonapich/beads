package main

import (
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/types"
)

// TestBuildStaleIdleRows pins how --idle derives last activity: the newest of
// updated_at, the lease heartbeat and a comment, with stage and claiming
// session read from metadata.
func TestBuildStaleIdleRows(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	hb := now.Add(-3 * time.Hour)
	updated := now.Add(-5 * time.Hour)

	issues := []*types.Issue{
		{ID: "x-quiet", UpdatedAt: updated, Metadata: []byte(`{"stage":"code","claim.session":"sess-1"}`)},
		{ID: "x-heartbeat", UpdatedAt: updated, HeartbeatAt: &hb},
		{ID: "x-comment", UpdatedAt: updated, HeartbeatAt: &hb},
		{ID: "x-future", UpdatedAt: now.Add(time.Hour)},
	}
	comments := map[string][]*types.Comment{
		"x-comment": {
			{CreatedAt: now.Add(-4 * time.Hour)},
			{CreatedAt: now.Add(-90 * time.Minute)},
		},
	}

	rows := buildStaleIdleRows(issues, comments, now)
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want 4", len(rows))
	}
	want := []struct {
		idle    string
		seconds int64
	}{
		{"5h", 5 * 3600},
		{"3h", 3 * 3600},
		{"1h30m", 90 * 60},
		{"0m", 0}, // updated in the future (clock skew): clamped, never negative
	}
	for i, w := range want {
		if rows[i].Idle != w.idle || rows[i].IdleSeconds != w.seconds {
			t.Errorf("%s: idle %q (%ds), want %q (%ds)", rows[i].ID, rows[i].Idle, rows[i].IdleSeconds, w.idle, w.seconds)
		}
	}
	if rows[0].Stage != "code" || rows[0].ClaimSession != "sess-1" {
		t.Errorf("x-quiet stage/session = %q/%q, want code/sess-1", rows[0].Stage, rows[0].ClaimSession)
	}
	if !rows[2].LastActivity.Equal(now.Add(-90 * time.Minute)) {
		t.Errorf("x-comment last_activity = %v, want the newest comment", rows[2].LastActivity)
	}
	if rows[1].Stage != "" || rows[1].ClaimSession != "" {
		t.Errorf("x-heartbeat has no metadata, got stage/session %q/%q", rows[1].Stage, rows[1].ClaimSession)
	}
}

//go:build cgo

package main

import (
	"os"
	"strings"
	"testing"
)

// TestEmbeddedShowBundle drives bd show's BUNDLE block on the direct route: a
// bundle is nothing but metadata bundle=<primary id> on each member.
func TestEmbeddedShowBundle(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "bu")

	a := bdCreate(t, bd, dir, "Bundle primary", "--type", "task")
	b := bdCreate(t, bd, dir, "Bundle second", "--type", "task")
	c := bdCreate(t, bd, dir, "Bundle third", "--type", "task")
	d := bdCreate(t, bd, dir, "Not bundled", "--type", "task")
	solo := bdCreate(t, bd, dir, "Bundle of one", "--type", "task")

	bdUpdate(t, bd, dir, a.ID, b.ID, c.ID, "--set-metadata", "bundle="+a.ID)
	bdUpdate(t, bd, dir, b.ID, "--stage", "code")
	bdUpdate(t, bd, dir, solo.ID, "--set-metadata", "bundle="+solo.ID)

	t.Run("a member lists the bundle and points at the primary", func(t *testing.T) {
		out := bdShowRaw(t, bd, dir, b.ID)
		for _, want := range []string{
			"BUNDLE",
			"primary " + a.ID,
			"3 beads",
			a.ID + ": Bundle primary",
			c.ID + ": Bundle third",
			"· code",
			"Shared hand-offs are on the primary: bd comments " + a.ID,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("show %s lacks %q:\n%s", b.ID, want, out)
			}
		}
		// The block sits before DESCRIPTION.
		if strings.Index(out, "BUNDLE") > strings.Index(out, "DESCRIPTION") {
			t.Errorf("BUNDLE should come before DESCRIPTION:\n%s", out)
		}
	})

	t.Run("the primary has no pointer line", func(t *testing.T) {
		out := bdShowRaw(t, bd, dir, a.ID)
		if !strings.Contains(out, "BUNDLE") || !strings.Contains(out, b.ID+": Bundle second") {
			t.Errorf("show %s lacks the bundle:\n%s", a.ID, out)
		}
		if strings.Contains(out, "Shared hand-offs") {
			t.Errorf("the primary must not point at itself:\n%s", out)
		}
	})

	t.Run("an unbundled bead shows no block", func(t *testing.T) {
		if out := bdShowRaw(t, bd, dir, d.ID); strings.Contains(out, "BUNDLE") {
			t.Errorf("show %s should have no BUNDLE:\n%s", d.ID, out)
		}
	})

	t.Run("a bundle of one shows nothing", func(t *testing.T) {
		if out := bdShowRaw(t, bd, dir, solo.ID); strings.Contains(out, "BUNDLE") {
			t.Errorf("show %s should have no BUNDLE:\n%s", solo.ID, out)
		}
	})

	t.Run("json carries metadata.bundle and no top-level bundle", func(t *testing.T) {
		m := bdShowDetails(t, bd, dir, b.ID)
		meta, _ := m["metadata"].(map[string]interface{})
		if meta["bundle"] != a.ID {
			t.Errorf("metadata.bundle = %v, want %s", meta["bundle"], a.ID)
		}
		if _, ok := m["bundle"]; ok {
			t.Errorf("show --json must not add a top-level bundle key: %v", m["bundle"])
		}
	})

	t.Run("a closed member is still listed", func(t *testing.T) {
		bdClose(t, bd, dir, c.ID)
		out := bdShowRaw(t, bd, dir, b.ID)
		if !strings.Contains(out, c.ID+": Bundle third") {
			t.Errorf("closed member %s missing from the bundle:\n%s", c.ID, out)
		}
	})

	t.Run("leaving the bundle drops the block", func(t *testing.T) {
		bdUpdate(t, bd, dir, b.ID, "--unset-metadata", "bundle")
		if out := bdShowRaw(t, bd, dir, b.ID); strings.Contains(out, "BUNDLE") {
			t.Errorf("show %s should have left the bundle:\n%s", b.ID, out)
		}
	})
}

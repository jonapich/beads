package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/steveyegge/beads/internal/config"
)

func primeCLIOutput(t *testing.T) string {
	t.Helper()
	defer stubPrimeStoreUnavailable()()
	defer stubIsEphemeralBranch(false)()
	defer stubPrimeHasGitRemote(true)()
	defer stubPrimeAgentProfile(config.ProfileConservative)()
	var buf bytes.Buffer
	if err := outputPrimeContext(&buf, false, false); err != nil {
		t.Fatalf("outputPrimeContext failed: %v", err)
	}
	return buf.String()
}

// TestPrimeTeachesQuestionConventions pins that bd prime tells agents which
// awaiting label to use and how to record what a question waits on, with the
// default labels and link kinds.
func TestPrimeTeachesQuestionConventions(t *testing.T) {
	initConfigForTest(t)
	out := primeCLIOutput(t)
	for _, want := range []string{
		"## Questions for the user",
		"`needs-decision` - the user can answer from the bead's text alone",
		"`needs-spec` - the feature itself must be defined first",
		"`needs-design` - the user must look at something first",
		"`needs-playtest` - the user must play a build",
		"bd update <id> --wait-on mock|artifact|capture|build|commit|doc [--wait-note \"what exactly\"]",
		"bd link add <id> --kind <same kind>",
		"ends the wait",
		"bd update <id> --clear-wait",
		"A question with no wait is ready to answer",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prime output lacks %q", want)
		}
	}
}

// TestPrimeTeachesChoiceFlags pins that bd prime teaches --choice and
// --free-text instead of an options-in-prose format.
func TestPrimeTeachesChoiceFlags(t *testing.T) {
	initConfigForTest(t)
	out := primeCLIOutput(t)
	for _, want := range []string{
		"Give a question its answers as flags, not prose",
		"--choice \"Keep the mask\" --choice \"Drop it\" --recommended a",
		"A question answered in prose takes `--free-text`",
		"`bd update <id> --choice ...` replaces the choices; `--clear-choices` drops them",
		"choices.on-missing: error",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prime output lacks %q", want)
		}
	}
}

// TestPrimeChoiceExampleLabel pins that the example names a real label (the
// first choices.labels entry that is awaiting-user) and falls back to the
// placeholder when none is.
func TestPrimeChoiceExampleLabel(t *testing.T) {
	initConfigForTest(t)
	if out := primeCLIOutput(t); !strings.Contains(out, "bd create ... --label needs-decision --choice") {
		t.Errorf("default prime example should use needs-decision")
	}

	initConfigForTest(t)
	config.Set(cfgAwaitingUserLabels, []string{"needs-design", "parked"})
	config.Set(cfgChoicesLabels, []string{"other", "parked", "needs-design"})
	if out := primeCLIOutput(t); !strings.Contains(out, "bd create ... --label parked --choice") {
		t.Errorf("example should use the first choices label that is awaiting-user")
	}

	initConfigForTest(t)
	config.Set(cfgAwaitingUserLabels, []string{"needs-design", "parked"})
	if out := primeCLIOutput(t); !strings.Contains(out, "bd create ... --label <label> --choice") {
		t.Errorf("example should fall back to <label>")
	}
}

// TestPrimeQuestionConventionsFollowConfig pins that the labels and link kinds
// come from config, not from the defaults.
func TestPrimeQuestionConventionsFollowConfig(t *testing.T) {
	initConfigForTest(t)
	config.Set(cfgAwaitingUserLabels, []string{"needs-design", "parked"})
	config.Set(cfgLinkKinds, []string{"mock", "screenshot"})
	out := primeCLIOutput(t)
	for _, want := range []string{
		"`needs-design` - the user must look at something first",
		"`parked` - a question for the user",
		"--wait-on mock|screenshot ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prime output lacks %q", want)
		}
	}
	for _, rejected := range []string{"needs-playtest", "needs-spec", "needs-decision", "capture|build"} {
		if strings.Contains(out, rejected) {
			t.Errorf("prime output still names %q after config overrode the defaults", rejected)
		}
	}
}

package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// subagentStopEntries returns the hook command objects under the SubagentStop
// event of the settings file at path, nil when there are none.
func subagentStopEntries(t *testing.T, path string) []map[string]interface{} {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read %s: %v", path, err)
	}
	var settings struct {
		Hooks map[string][]struct {
			Hooks []map[string]interface{} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var out []map[string]interface{}
	for _, entry := range settings.Hooks["SubagentStop"] {
		out = append(out, entry.Hooks...)
	}
	return out
}

// requireAsyncSubagentStop fails unless the settings file at path has exactly
// one SubagentStop hook, the token hook, with "async": true.
func requireAsyncSubagentStop(t *testing.T, path string) {
	t.Helper()
	entries := subagentStopEntries(t, path)
	if len(entries) != 1 {
		t.Fatalf("%s: want one SubagentStop hook, got %d: %v", path, len(entries), entries)
	}
	if entries[0]["command"] != "bd claude-hook SubagentStop" || entries[0]["type"] != "command" || entries[0]["async"] != true {
		t.Errorf("%s: SubagentStop hook = %v, want an async bd claude-hook SubagentStop command", path, entries[0])
	}
}

func TestAddHookEntryAsync(t *testing.T) {
	hooks := map[string]interface{}{}
	if !addHookEntry(hooks, "SubagentStop", "bd claude-hook SubagentStop", true) {
		t.Fatal("first add should register the hook")
	}
	if addHookEntry(hooks, "SubagentStop", "bd claude-hook SubagentStop", true) {
		t.Error("second add should find the hook already registered")
	}
	data, err := json.Marshal(hooks)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"SubagentStop":[{"hooks":[{"async":true,"command":"bd claude-hook SubagentStop","type":"command"}],"matcher":""}]}`
	if string(data) != want {
		t.Errorf("hooks = %s\nwant    %s", data, want)
	}
}

// TestAddHookCommandWritesNoAsync pins that addHookCommand, still used for
// the bd prime hooks and by bd setup gemini, writes no "async" key.
func TestAddHookCommandWritesNoAsync(t *testing.T) {
	hooks := map[string]interface{}{}
	addHookCommand(hooks, "SessionStart", "bd prime --hook-json")
	data, err := json.Marshal(hooks)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(data), "async") {
		t.Errorf("addHookCommand wrote an async key: %s", data)
	}
}

func TestInstallClaudeRegistersSubagentStop(t *testing.T) {
	for _, tt := range []struct {
		name    string
		global  bool
		stealth bool
	}{
		{name: "project"},
		{name: "project stealth", stealth: true},
		{name: "global", global: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stubDetectRenderOpts(t)
			env, stdout, _ := newClaudeTestEnv(t)
			path := projectSettingsPath(env.projectDir)
			if tt.global {
				path = globalSettingsPath(env.homeDir)
			}

			if err := installClaude(env, tt.global, tt.stealth); err != nil {
				t.Fatalf("installClaude: %v", err)
			}
			requireAsyncSubagentStop(t, path)
			if !hasBeadsHooks(path) {
				t.Errorf("the bd prime hook is gone from %s", path)
			}
			if !strings.Contains(stdout.String(), "✓ Registered SubagentStop token hook") {
				t.Errorf("install did not report the SubagentStop hook:\n%s", stdout.String())
			}

			// A second install adds nothing.
			if err := installClaude(env, tt.global, tt.stealth); err != nil {
				t.Fatalf("second installClaude: %v", err)
			}
			requireAsyncSubagentStop(t, path)
		})
	}
}

func TestCheckClaudeReportsSubagentStop(t *testing.T) {
	stubDetectRenderOpts(t)
	env, stdout, _ := newClaudeTestEnv(t)
	path := projectSettingsPath(env.projectDir)

	if err := installClaude(env, false, false); err != nil {
		t.Fatalf("installClaude: %v", err)
	}
	stdout.Reset()
	if err := checkClaude(env); err != nil {
		t.Fatalf("checkClaude: %v\n%s", err, stdout.String())
	}
	if want := "✓ SubagentStop token hook installed: " + path + "\n"; !strings.Contains(stdout.String(), want) {
		t.Errorf("--check did not report the SubagentStop hook, want %q in:\n%s", want, stdout.String())
	}

	// A settings file from before the hook existed has the bd prime hook only.
	hooks := map[string]interface{}{}
	addHookCommand(hooks, "SessionStart", "bd prime --hook-json")
	writeSettings(t, path, map[string]interface{}{"hooks": hooks})
	stdout.Reset()
	if err := checkClaude(env); err != nil {
		t.Fatalf("checkClaude: %v\n%s", err, stdout.String())
	}
	if strings.Contains(stdout.String(), "token hook") {
		t.Errorf("--check named a SubagentStop hook the settings do not have:\n%s", stdout.String())
	}
}

func TestRemoveClaudeSweepsSubagentStop(t *testing.T) {
	t.Run("only bd's hook goes", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, stdout, _ := newClaudeTestEnv(t)
		path := projectSettingsPath(env.projectDir)

		// The project has its own SubagentStop hook beside bd's.
		hooks := map[string]interface{}{}
		addHookCommand(hooks, "SubagentStop", "notify-send agent-done")
		writeSettings(t, path, map[string]interface{}{"hooks": hooks})
		if err := installClaude(env, false, false); err != nil {
			t.Fatalf("installClaude: %v", err)
		}
		if got := subagentStopEntries(t, path); len(got) != 2 {
			t.Fatalf("want the project's hook and bd's, got %v", got)
		}

		stdout.Reset()
		if err := removeClaude(env, false); err != nil {
			t.Fatalf("removeClaude: %v", err)
		}
		if !strings.Contains(stdout.String(), "✓ Removed SubagentStop hook") {
			t.Errorf("--remove did not report the SubagentStop hook:\n%s", stdout.String())
		}
		got := subagentStopEntries(t, path)
		if len(got) != 1 || got[0]["command"] != "notify-send agent-done" {
			t.Errorf("--remove should leave only the project's own hook, got %v", got)
		}
		if hasBeadsHooks(path) {
			t.Error("--remove left the bd prime hook")
		}
	})

	t.Run("a settings file with only the token hook", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, _, _ := newClaudeTestEnv(t)
		path := projectSettingsPath(env.projectDir)
		hooks := map[string]interface{}{}
		addHookEntry(hooks, "SubagentStop", "bd claude-hook SubagentStop", true)
		writeSettings(t, path, map[string]interface{}{"hooks": hooks})

		if err := removeClaude(env, false); err != nil {
			t.Fatalf("removeClaude: %v", err)
		}
		if got := subagentStopEntries(t, path); len(got) != 0 {
			t.Errorf("--remove left the SubagentStop hook: %v", got)
		}
	})

	t.Run("global", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, _, _ := newClaudeTestEnv(t)
		path := globalSettingsPath(env.homeDir)
		if err := installClaude(env, true, false); err != nil {
			t.Fatalf("installClaude: %v", err)
		}
		if err := removeClaude(env, true); err != nil {
			t.Fatalf("removeClaude: %v", err)
		}
		if got := subagentStopEntries(t, path); len(got) != 0 {
			t.Errorf("--remove --global left the SubagentStop hook: %v", got)
		}
	})

	t.Run("legacy local settings", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, _, _ := newClaudeTestEnv(t)
		local := legacyProjectSettingsPath(env.projectDir)
		hooks := map[string]interface{}{}
		addHookCommand(hooks, "SessionStart", "bd prime")
		addHookEntry(hooks, "SubagentStop", "bd claude-hook SubagentStop", true)
		writeSettings(t, local, map[string]interface{}{"hooks": hooks})

		if err := removeClaude(env, false); err != nil {
			t.Fatalf("removeClaude: %v", err)
		}
		if got := subagentStopEntries(t, local); len(got) != 0 {
			t.Errorf("--remove left the SubagentStop hook in %s: %v", local, got)
		}
	})
}

// TestInstallClaudeSkipsSubagentStopWhereThePluginProvidesIt pins that the
// install registers the token hook in exactly the branches that register the
// SessionStart hook: where the plugin provides the hooks, it adds neither, so
// the plugin's SubagentStop hook is never joined by a second one.
func TestInstallClaudeSkipsSubagentStopWhereThePluginProvidesIt(t *testing.T) {
	t.Run("plugin enabled in the project", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, stdout, _ := newClaudeTestEnv(t)
		project := projectSettingsPath(env.projectDir)
		writeSettings(t, project, settingsWithPlugin())

		if err := installClaude(env, false, false); err != nil {
			t.Fatalf("installClaude: %v", err)
		}
		for _, path := range []string{project, globalSettingsPath(env.homeDir), legacyProjectSettingsPath(env.projectDir)} {
			if got := subagentStopEntries(t, path); len(got) != 0 {
				t.Errorf("install wrote a SubagentStop hook to %s beside the plugin: %v", path, got)
			}
			if hasBeadsHooks(path) {
				t.Errorf("install wrote a bd prime hook to %s beside the plugin", path)
			}
		}
		if strings.Contains(stdout.String(), "token hook") {
			t.Errorf("install named a SubagentStop hook though the plugin provides it:\n%s", stdout.String())
		}
	})

	t.Run("plugin enabled in the user settings, project install", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, _, _ := newClaudeTestEnv(t)
		writeSettings(t, globalSettingsPath(env.homeDir), settingsWithPlugin())

		if err := installClaude(env, false, false); err != nil {
			t.Fatalf("installClaude: %v", err)
		}
		if got := subagentStopEntries(t, projectSettingsPath(env.projectDir)); len(got) != 0 {
			t.Errorf("install wrote a SubagentStop hook beside the plugin: %v", got)
		}
	})

	t.Run("global install with the plugin in the user settings", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, _, _ := newClaudeTestEnv(t)
		global := globalSettingsPath(env.homeDir)
		writeSettings(t, global, settingsWithPlugin())

		if err := installClaude(env, true, false); err != nil {
			t.Fatalf("installClaude: %v", err)
		}
		if got := subagentStopEntries(t, global); len(got) != 0 {
			t.Errorf("global install wrote a SubagentStop hook beside the plugin: %v", got)
		}
	})

	t.Run("plugin off for you, on for everyone in the shared settings", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, _, _ := newClaudeTestEnv(t)
		shared := projectSettingsPath(env.projectDir)
		writeSettings(t, shared, settingsWithPlugin())
		writeSettings(t, legacyProjectSettingsPath(env.projectDir), settingsWithPluginSetTo(false))

		if err := installClaude(env, false, false); err != nil {
			t.Fatalf("installClaude: %v", err)
		}
		if got := subagentStopEntries(t, shared); len(got) != 0 {
			t.Errorf("install wrote a SubagentStop hook to the shared settings, where teammates with the plugin would post twice: %v", got)
		}
	})

	t.Run("root local settings already run bd prime", func(t *testing.T) {
		stubDetectRenderOpts(t)
		env, _, _ := newClaudeTestEnv(t)
		env.localSettingsRoot = filepath.Dir(env.projectDir)
		rootLocal := legacyProjectSettingsPath(env.localSettingsRoot)
		hooks := map[string]interface{}{}
		addHookCommand(hooks, "SessionStart", "bd prime")
		writeSettings(t, rootLocal, map[string]interface{}{"hooks": hooks})

		if err := installClaude(env, false, false); err != nil {
			t.Fatalf("installClaude: %v", err)
		}
		if got := subagentStopEntries(t, projectSettingsPath(env.projectDir)); len(got) != 0 {
			t.Errorf("install added a SubagentStop hook where it added no SessionStart hook: %v", got)
		}
	})
}

// TestInstallClaudeRegistersSubagentStopBesideAnOlderHook pins the branch
// that replaces an older bare bd prime hook the plugin, enabled for this user
// alone, does not cover for everyone: it registers the SessionStart hook, so
// it registers the token hook too.
func TestInstallClaudeRegistersSubagentStopBesideAnOlderHook(t *testing.T) {
	stubDetectRenderOpts(t)
	env, stdout, _ := newClaudeTestEnv(t)
	env.projectDir = env.homeDir
	global := globalSettingsPath(env.homeDir)
	hooks := map[string]interface{}{}
	addHookCommand(hooks, "SessionStart", "bd prime")
	writeSettings(t, global, map[string]interface{}{"hooks": hooks})
	writeSettings(t, legacyProjectSettingsPath(env.homeDir), settingsWithPlugin())

	if err := installClaude(env, false, false); err != nil {
		t.Fatalf("installClaude: %v", err)
	}
	if !strings.Contains(stdout.String(), "✓ Registered SessionStart hook in place of the old one") {
		t.Fatalf("install did not take the older-hook branch:\n%s", stdout.String())
	}
	requireAsyncSubagentStop(t, global)
}

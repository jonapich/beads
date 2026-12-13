---
title: Claude Code
description: Wire beads into Claude Code with a SessionStart hook that primes context, using the CLI instead of MCP
---

How to use beads with Claude Code.

## Setup

### Quick Setup

```bash
bd setup claude
```

This installs:
- **SessionStart hook** - Runs `bd prime --hook-json` when a session starts. SessionStart also fires after context compaction, so the same hook refreshes context automatically.
- **CLAUDE.md pointer** - A minimal beads section in your project's `CLAUDE.md`, or with `--global` in your user-level `~/.claude/CLAUDE.md`, where it applies only in repositories that use beads (skipped if that file is a symlink).

By default the hook is written to the project's `.claude/settings.json`. Variants:

```bash
bd setup claude --global   # Install to ~/.claude/settings.json and ~/.claude/CLAUDE.md instead
bd setup claude --stealth  # Stealth mode: flush only, no git operations
bd setup claude --remove   # Remove the hook and the CLAUDE.md section
```

If the [beads plugin](/integrations/claude-code-plugin) is enabled, `bd setup claude` skips writing hooks - the plugin provides its own, and duplicates would run `bd prime` twice per session. Like Claude Code, it takes the plugin's setting from the first settings file that names it: managed settings, `.claude/settings.local.json`, the project's `.claude/settings.json`, then `~/.claude/settings.json`, so `bd setup claude` run in a project that turns the plugin off writes the hook there, and a `--global` install run there warns that the project needs it. When only your own settings enable the plugin and the project's shared `.claude/settings.json` holds an older bare `bd prime` hook, the install replaces it with the current hook, which teammates without the plugin need, and warns that `bd prime` runs twice per session for you. When the project's shared `.claude/settings.json` enables the plugin and only your `.claude/settings.local.json` turns it off, no hook is written to the shared file, where teammates with the plugin would run `bd prime` twice; the install names the hook that already runs `bd prime` for you (a hook in `.claude/settings.local.json` is kept), and otherwise it and `--check` say how to run it for yourself. `--global` skips them only when managed settings or your user settings (`~/.claude/settings.json`) enable the plugin: a plugin enabled in a project's `.claude/settings.json` or `.claude/settings.local.json` runs in that project only. In such a project the global hook and the plugin's both run `bd prime`, and the install and `bd setup claude --check` warn that it runs twice per session there. To run it once, turn the plugin off for yourself in that project's `.claude/settings.local.json`, or enable it in `~/.claude/settings.json` and replace the global install: `bd setup claude --remove --global`, then `bd setup claude --global`.

Claude Code loads the `.claude/settings.local.json` at the repository root, or the main checkout's root in a linked worktree, in every session started in the repository. When that file already has a `bd prime` hook, such as the one an older `bd setup claude` wrote there, and the project's `.claude/settings.json` has none, `bd setup claude` run in a subdirectory or linked worktree adds no second hook and names the one that runs, and it leaves a hook in the current directory's own `.claude/settings.local.json` in place; `bd setup claude --remove` removes the hook from the root's file too. Claude Code runs an identical hook from several settings files once, but each different one, so the install and `--check` warn when two of the project's settings files run different `bd prime` commands, and name the hook to remove.

bd reads managed settings from the files in Claude Code's system directory (`managed-settings.json` and `managed-settings.d/` under `/etc/claude-code`, `/Library/Application Support/ClaudeCode` on macOS, or `C:\Program Files\ClaudeCode` on Windows) and assumes they are in force. It cannot see server-managed settings or an MDM profile. When one of those delivers a policy, Claude Code by default ignores the files, so a plugin they enable may not run, yet `bd setup claude` still leaves the hooks to it and drops an older bare `bd prime` hook from the shared `.claude/settings.json`.

### Manual Setup

Add to `.claude/settings.json` (project) or `~/.claude/settings.json` (global):

```json
{
  "hooks": {
    "SessionStart": [
      {
        "matcher": "",
        "hooks": [
          { "type": "command", "command": "bd prime --hook-json" }
        ]
      }
    ]
  }
}
```

The `--hook-json` flag wraps the output in the hook JSON envelope Claude Code expects. No `PreCompact` hook is needed - SessionStart fires again after compaction.

### Verify Setup

```bash
bd setup claude --check
```

## Subagent token cost

bd can record what each Claude Code subagent cost, on the bead the agent worked on, and add it up per bead, per epic and per role (agent type). A hook runs when a subagent stops, reads the subagent's transcript, and stores its figures as a [kinded comment](/multi-agent/agent-memory) of kind `tokens`. Prices are out of scope: bd records tokens, and the usage fields a pricing script would need.

### Wire the hook

The [beads plugin](/integrations/claude-code-plugin) wires this hook by default, so a project that uses the plugin needs nothing more. Where the plugin is not enabled, `bd setup claude` installs the same entry next to the `bd prime` hook, `bd setup claude --check` reports it, and `bd setup claude --remove` takes it back. Like the `bd prime` hook, the install skips it where the plugin already provides the hooks, so it never posts twice. For any other setup, add it by hand to `.claude/settings.json` (project) or `~/.claude/settings.json` (global):

```json
{
  "hooks": {
    "SubagentStop": [
      {
        "matcher": "",
        "hooks": [
          { "type": "command", "command": "bd claude-hook SubagentStop", "async": true }
        ]
      }
    ]
  }
}
```

`"async": true` makes Claude Code run the hook in the background and never wait for it, so recording the cost can never hold up an agent. `bd claude-hook` also prints nothing and always exits 0, so a failure cannot block a subagent either; failures go to a log file instead (see below). `bd` must be on `PATH` for Claude Code.

A project that already has its own `SubagentStop` token hook, such as one that posts the same comments from a script, should drop it once the plugin or `bd setup claude` provides this one: Claude Code runs every `SubagentStop` hook it finds, so both would record each subagent, and the comments would double. The totals still count each agent once (see the rule below), but the thread would carry two records per stop. The same goes for a hand-written entry beside the plugin: keep one of them.

The hook does nothing unless the session names the beads it works on in [`BEADS_FOCUS`](/reference/configuration#session-focus): the hook inherits it from the Claude Code process, and a session without it records nothing: the hook then reads no transcript and writes no log line. Set it in the environment Claude Code starts with, for example `BEADS_FOCUS="bd-12 bd-14" claude`, or in the dispatcher that launches the session. Exporting it from inside an agent's shell tool does not reach hooks.

When `BEADS_FOCUS` holds several ids, the figures go to the first id, in `BEADS_FOCUS` order, that the subagent's prompt (the first user message of its transcript) names as a whole id; `bd-1` is never found in `bd-12` or `bd-1.2`, and a full stop after the id (`close bd-1.`) still matches. When the prompt names none of them, they go to the first id. An id the prompt names that `BEADS_FOCUS` does not hold never counts.

### What is recorded

Every stop of a subagent adds one comment of kind `tokens`, signed `hook · bd claude-hook`, whose body is this JSON object:

```json
{"agent_type":"coder","agent_id":"a1b2","tokens":123456,"tool_uses":42,"minutes":12.5,
 "model":"claude-sonnet-5-5",
 "usage":{"input_tokens":7,"cache_creation_input_tokens":1500,"cache_read_input_tokens":30000,"output_tokens":900}}
```

| Field | Meaning |
|---|---|
| `agent_type`, `agent_id` | From the hook payload; `agent_type` falls back to the `agentType` of the transcript's `.meta.json` file |
| `tokens` | `input_tokens + cache_creation_input_tokens + cache_read_input_tokens + output_tokens` of the last model turn in the transcript, which is the figure Claude Code reports as the subagent's tokens. A resumed agent writes a new running total, not a delta. A whole number, or `null` when it could not be read |
| `tool_uses` | The number of distinct tool calls in the transcript, or `null` |
| `minutes` | From the first to the last timestamp in the transcript, rounded to 0.1, or `null` |
| `model`, `usage` | The model and the four usage counts of that last turn. Left out when unknown |
| `error` | Left out unless the figures could not be read, for example `no assistant usage in the transcript`. The figures are then `null` and the record is still posted, so a change in Claude Code's transcript format shows on the bead instead of vanishing |

An agent that stops many times leaves many comments: bd has no comment edit or delete, so storage keeps every record as history, and the totals below count only the newest record of each agent. Records written by other tools count too, as long as they are kind `tokens` comments with the fields above; extra fields are ignored.

### Read the totals

```bash
bd comments bd-12 --tokens          # text
bd comments bd-12 --tokens --json   # the same, as JSON
```

The totals cover the bead and all its persistent descendants (children, grandchildren and so on, closed ones included). Wisps (ephemeral issues) are not walked, so records on a wisp never roll up.

```text
bd-12  1,234,567 tokens · 6 agents · 87 agent-min
  coder      800,000  2 agents
  advisor    434,567  3 agents
  none             0  1 agent
  (2 agents without figures)
incl. 4 descendants: 1,100,000 tokens · 4 agents
```

`--json` returns three blocks, each with the same members. `self` is the agents whose newest record sits on the bead itself, `descendants` those whose newest record sits on a descendant (with the number of descendants read in `issues`), and `total` both. The same data as above:

```json
{"issue_id":"bd-12",
 "self":{"tokens":134567,"agents":2,"unknown_agents":1,"tool_uses":20,"minutes":10,
  "by_role":{"advisor":{"tokens":134567,"agents":2,"unknown_agents":1,"tool_uses":20,"minutes":10}}},
 "descendants":{"issues":4,"tokens":1100000,"agents":4,"unknown_agents":1,"tool_uses":240,"minutes":77,
  "by_role":{"coder":{"tokens":800000,"agents":2,"unknown_agents":0,"tool_uses":150,"minutes":50},
             "advisor":{"tokens":300000,"agents":1,"unknown_agents":0,"tool_uses":60,"minutes":17},
             "none":{"tokens":0,"agents":1,"unknown_agents":1,"tool_uses":30,"minutes":10}}},
 "total":{"tokens":1234567,"agents":6,"unknown_agents":2,"tool_uses":260,"minutes":87,
  "by_role":{"coder":{"tokens":800000,"agents":2,"unknown_agents":0,"tool_uses":150,"minutes":50},
             "advisor":{"tokens":434567,"agents":3,"unknown_agents":1,"tool_uses":80,"minutes":27},
             "none":{"tokens":0,"agents":1,"unknown_agents":1,"tool_uses":30,"minutes":10}}}}
```

`agents` counts every agent, those without a usable token figure included, and `unknown_agents` is the part of `agents` without one. `by_role` maps each `agent_type` to `{tokens, agents, unknown_agents, tool_uses, minutes}`; a record without an `agent_type` goes under `none`. bd does no role mapping: `coder-senior` and `coder` are two roles, and grouping them is up to the reader.

`--tokens` cannot be combined with `--kind` or `--last`.

### Bundle roll-up

The hook posts each record on the bead its prompt names, so the cost of a [bundle](/multi-agent/agent-memory#bundles) (beads worked as one unit, each carrying metadata `bundle=<primary id>`) is spread over its members. When the bead you ask about carries that key, and the bundle has at least two beads in this tracker, `--tokens` adds a bundle roll-up. It works from any member, not only the primary, and `self`, `descendants` and `total` stay the bead's own.

In text, one more line closes the report:

```text
bundle bd-a1b2 (3 beads): 1,500,000 tokens · 9 agents
```

In `--json`, a `bundle` key joins the three blocks. It is absent for a bead with no key and for a bundle of one, so the output of those is unchanged:

```json
"bundle":{"primary":"bd-a1b2","members":["bd-a1b2","bd-c3d4","bd-e5f6"],
 "tokens":1500000,"agents":9,"unknown_agents":1,"tool_uses":310,"minutes":96.5,
 "by_role":{"coder":{"tokens":1100000,"agents":5,"unknown_agents":0,"tool_uses":200,"minutes":60},
            "advisor":{"tokens":400000,"agents":4,"unknown_agents":1,"tool_uses":110,"minutes":36.5}}}
```

`members` lists the bundle's beads that exist in this tracker, the primary first and then the rest by id, closed ones included; the other fields are those of `total`. It pools every member and every persistent descendant of a member under the rules below (rule 6), and it is never added to `descendants`, which keeps meaning the descendants of the one bead you asked about.

### How the totals are deduplicated

1. Only comments of kind `tokens` whose body is a JSON object count.
2. Records are grouped by `agent_id` (a non-empty string after trimming). A record without one is an agent of its own and is never deduplicated.
3. The newest record of a group counts: the highest `created_at`, and on a tie the later one in the bead's comment order; across beads, the root counts as earliest, then its descendants in breadth-first order (level by level).
4. An agent's tokens count when its newest record has a whole number >= 0 in `tokens`. Otherwise the agent is counted in `unknown_agents` and adds 0. `tool_uses` and `minutes` are summed when they are numbers.
5. Roll-up: the records of the root and of every descendant are pooled, and step 2 runs over the whole pool (the same `agent_id` on two beads counts once, newest wins). Each agent is then attributed to the bead that holds its newest record.
6. Bundle roll-up: the same, over the pool of every member of the bundle and each member's descendants (the same `agent_id` on two members counts once, newest wins). The read order that settles a tie is the primary, then the other members by id, each followed by its descendants in breadth-first order. A bead reached twice, such as a member that is also another member's child, is read once.

Comments written before bd shipped the hook, by a script that posts `{agent_type, agent_id, tokens, tool_uses, minutes}` as a kind `tokens` comment, follow the same rules and need no migration.

### Log

The hook appends one UTC-stamped line per recorded stop, and one per failure, to `subagent-stop.log` in the `beads/claude-hooks` folder of your user cache directory (`~/.cache` on Linux, `~/Library/Caches` on macOS, `%LocalAppData%` on Windows). A failed post logs the bead, the error, and the record it could not store, so nothing is lost. If the hook seems to do nothing, check that `BEADS_FOCUS` is set in the session and read this file.

## How It Works

1. **Session starts** → `bd prime` injects ~1-2k tokens of context
2. **You work** → Use `bd` CLI commands directly
3. **Session compacts** → SessionStart fires again and `bd prime` refreshes workflow context
4. **Session ends** → `bd dolt push` syncs changes

### Why CLI + hooks instead of MCP?

Context efficiency. MCP tool schemas can add 10-50k tokens to every request; `bd prime` adds ~1-2k tokens of workflow context - 10-50x less overhead, which means lower cost, lower latency, and better model attention. Prefer CLI + hooks in any environment with shell access; use the [MCP server](/integrations/mcp-server) only where the CLI is unavailable, such as Claude Desktop.

### Why not Claude Skills?

Beads doesn't ship or require Claude Skills (`.claude/skills/`). `bd prime` already delivers the workflow context, and the workflow fits a simple command set (ready → create → update → close → sync). Skills are also Claude-specific, which would break beads' editor-agnostic approach - the same CLI works in Cursor, Windsurf, and every other shell-capable editor. You can create your own Skills on top of beads, but none are needed.

## Essential Commands for Agents

### Creating Issues

```bash
# Always include description for context
bd create "Fix authentication bug" \
  --description="Login fails with special characters in password" \
  -t bug -p 1 --json

# Link discovered issues
bd create "Found SQL injection" \
  --description="User input not sanitized in query builder" \
  --deps discovered-from:bd-42 --json
```

### Working on Issues

```bash
# Find ready work
bd ready --json

# Start work
bd update bd-42 --claim --json

# Complete work
bd close bd-42 --reason "Fixed in commit abc123" --json
```

### Querying

```bash
# List open issues
bd list --status open --json

# Show issue details
bd show bd-42 --json

# Check blocked issues
bd blocked --json
```

### Syncing

```bash
# ALWAYS run at session end
bd dolt push
```

## Best Practices

### Always Use `--json`

```bash
bd list --json          # Parse programmatically
bd create "Task" --json # Get issue ID from output
bd show bd-42 --json    # Structured data
```

### Always Include Descriptions

```bash
# Good
bd create "Fix auth bug" \
  --description="Login fails when password contains quotes" \
  -t bug -p 1 --json

# Bad - no context for future work
bd create "Fix auth bug" -t bug -p 1 --json
```

### Link Related Work

```bash
# When you discover issues during work
bd create "Found related bug" \
  --deps discovered-from:bd-current --json
```

### Push Before Session End

```bash
# ALWAYS run before ending
bd dolt push
```

## Plugin (Optional)

For slash commands and enhanced UX, install the [beads plugin](/integrations/claude-code-plugin):

```bash
# In Claude Code
/plugin marketplace add jonapich/beads
/plugin install beads
# Restart Claude Code
```

Adds slash commands:
- `/beads:ready` - Show ready work
- `/beads:create` - Create issue
- `/beads:show` - Show issue
- `/beads:update` - Update issue
- `/beads:close` - Close issue

## Troubleshooting

### Context not injected

```bash
# Check hook setup
bd setup claude --check

# Manually prime
bd prime
```

### Changes not syncing

```bash
# Force push
bd dolt push

# Check system health
bd doctor
```

### Database not found

```bash
# Initialize beads
bd init --quiet
```

## See Also

- [Beads Claude Code Plugin](/integrations/claude-code-plugin) - Packaged plugin with slash commands
- [MCP Server](/integrations/mcp-server) - For MCP-only environments
- [IDE Setup](/getting-started/ide-setup) - Other editors

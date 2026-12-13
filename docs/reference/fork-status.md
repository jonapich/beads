---
title: Fork Status
description: What this custom build's default branch adds over the last upstream beads release, and how the docs track it.
---

This site documents a custom build of beads: the default branch of
[jonapich/beads](https://github.com/jonapich/beads), a fork kept separate to
protect against supply chain attacks. The docs and the
[CLI Reference](/cli-reference/index) describe that branch as it stands, not
an upstream release. `bd version` names the commit you run.

## Base

The fork tracks upstream beads through reviewed merges. The default branch
contains upstream's main as of 2026-11-08, after the v1.3.4 release, plus the
changes below.

## Added in this fork

| Change | Where it is documented |
|---|---|
| Builds and tests run through `docker buildx bake`; nothing reaches upstream infrastructure | [Installation](/getting-started/installation) |
| Embedded Dolt collects garbage automatically, and `bd dolt push` skips a push with nothing to send | [Configuration](/reference/configuration#automatic-garbage-collection) |
| `bd prime`'s default briefing stays under the hook output limit | [IDE setup](/getting-started/ide-setup) |
| `bd show --field` / `--section` / `--context`, stages, typed links, kinded comments, the awaiting-user inbox (`needs-decision`, `needs-spec`, `needs-design`, `needs-playtest`, with `bd update --wait-on` for questions whose artifact does not exist yet), and stale-claim listing | [Agent Working Memory](/multi-agent/agent-memory) |
| Structured answers for question beads: `bd create` / `bd update` `--choice`, `--recommended`, `--free-text`, `--clear-choices`, the `choices.labels` and `choices.on-missing` config keys, and a `bd lint` check | [Agent Working Memory](/multi-agent/agent-memory#answers-choices-or-free-text) |
| Post-close sign-off: `bd close --signoff-file`, `bd signoff`, `bd list --signoff` | [Sign-off](/workflows/signoff) |
| A parent does not close while a closed child's sign-off is pending or disputed (`bd close --force` overrides; `bd epic close-eligible` skips it) | [Sign-off](/workflows/signoff#closing-a-parent) |
| Approval gate on new beads: `approval.required`, `bd approval` (approve, reject, revise, request), `bd create --approved`, `bd list --approval` | [Approval](/workflows/approval) |
| Project glossary: `bd glossary set` / `get` / `list` / `remove`, terms stored as `kv.glossary.*` config rows that sync with Dolt; `bd kv set glossary.*` is refused | [Glossary](/workflows/glossary) |
| `bd list --no-children` leaves out every issue that is the parent of another issue, whatever the child's status; with `--no-parent` it lists standalone issues. It works against a local or proxied-server store and is refused over `bd serve` http | [bd list](/cli-reference/list) |
| Claim leases last 60 minutes by default, configurable with `bd config set lease.ttl 2h`, for claims, `bd heartbeat` and the default `bd reclaim` grace window, including the claims and heartbeats a `bd serve` process executes | [Configuration](/reference/configuration#claim-lease-length) |
| `bd prime` tells agents to sign their comments with `--author`, and `BEADS_COMMENT_AUTHOR` sets that author once per agent, for `bd comments add` and the `bd comment` shorthand (which also takes `--kind`) | [Configuration](/reference/configuration#comment-author) |
| `BEADS_FOCUS` names the beads a session works on (ids separated by spaces or commas, the first is the primary); `bd comments add`, `bd comment`, `bd heartbeat` (every id, skipping beads with no live claim) and `bd show --current` default to it when no id is typed, and a typed id always wins. Nothing is stored | [Configuration](/reference/configuration#session-focus) |
| Agent token cost: a Claude Code `SubagentStop` hook (the hidden `bd claude-hook SubagentStop`, active only when `BEADS_FOCUS` is set; the beads plugin wires it by default, and `bd setup claude` installs, checks and removes it, `"async": true`, where the plugin is not used) records each subagent's tokens, tool calls and minutes as a kind `tokens` comment, and `bd comments <id> --tokens [--json]` totals them per role for the bead and its descendants, counting the newest record of each `agent_id` | [Claude Code](/integrations/claude-code#subagent-token-cost) |
| Review register: kind `review`, `code-review` and `triage` comments whose body is a JSON record (findings with stable ids and severities, triage decisions) are validated when written, and `bd comments <id> --findings [--json]` folds them into what is open, fixed or dropped per round; a prose body, or an id that names no finding raised on the bead, is refused unless the `review.register-check` config key is `warn` or `none` | [Review register](/workflows/review-register) |
| Bundles: beads worked as one unit carry metadata `bundle=<primary id>` (set with `bd update a b c --set-metadata bundle=a`), and `bd show` on any member prints a BUNDLE block with every member's status, priority and stage and a pointer to the primary, which holds the shared comments. No new command, and `bd show --json` is unchanged; `bd list --metadata-field bundle=<id> --all --json` lists the members. `bd comments <id> --tokens` on a member adds a `bundle` roll-up of the token cost of every member and their descendants (an additive `bundle` block in `--json`, one extra text line) | [Bundles](/multi-agent/agent-memory#bundles), [Bundle roll-up](/integrations/claude-code#bundle-roll-up) |
| A negative `export.interval` (e.g. `-1`) auto-exports after every change, so viewers such as `bv` see edits at once | [Configuration](/reference/configuration#tool-level-settings-configyaml) |
| Fewer embedded Dolt engine opens per command: the reads behind `bd show --json` (ID lookup and detail), `bd list` (config, routing check and page) and auto-export each share one open, a second `bd` waiting on the lock retries after 50 ms instead of 500 ms, and auto-backup runs after write commands only, not after reads | [Configuration](/reference/configuration#auto-backup) |
| `bd link add --file <path> [--force]` copies a capture into `captures/<id>/` under the tracker's beads directory (the main checkout's, also from a linked git worktree) and adds the `capture` link in the same call, ending a `--wait-on capture` | [Agent Working Memory](/multi-agent/agent-memory#storing-a-capture-file) |
| `bd stale --idle <duration>` (e.g. `45m`, `3h`) lists in-progress issues with no activity for that long, counting the last update, the lease heartbeat and the last comment, stalest first; `--json` rows add `stage`, `claim_session`, `last_activity`, `idle` and `idle_seconds`. `bd stale --days` is unchanged | [Agent Working Memory](/multi-agent/agent-memory#spotting-an-abandoned-claim) |
| `bd close --commit <rev> [--branch <name>] [--commit-repo <dir>]` records the commit a bead landed in as a `commit` link carrying the full hash, branch and repo, and `bd orphans --unmerged [--merged-into <ref>]` lists closed beads whose commit is not yet reachable from the main branch (local refs only) | [Agent Working Memory](/multi-agent/agent-memory#recording-the-commit-a-bead-landed-in) |
| `bd export -o <path>` run from a linked git worktree warns on stderr when `<path>` is that worktree's own copy of the tracker's export file (for example `.beads/issues.jsonl`), because the tracker lives in the main checkout and the worktree's copy conflicts when the worktree merges. It still writes `<path>`; the warning names the tracker's export to use instead | [bd export](/cli-reference/export) |

## How these docs stay current

Every change to the default branch updates these pages in the same commit,
and regenerates the CLI Reference from the branch's own `bd`
(`docs/cli-docs.pin` is set to `HEAD`).

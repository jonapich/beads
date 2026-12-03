---
title: "bd update"
description: "Update one or more issues"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc update`.

Update one or more issues.

If no issue ID is provided, updates the last touched issue (from most recent
create, update, show, or close operation). This fallback only applies in
interactive sessions (stdin is a terminal); in scripts and agent sessions a
missing ID is an error, so a command built from an empty variable cannot
silently mutate an unrelated issue. Set BD_LAST_TOUCHED_FALLBACK=1 to allow
the fallback anywhere, or =0 to disable it entirely.

Updates are applied per issue ID, not atomically across IDs: when some IDs
fail, the remaining issues are still updated, every failed ID is reported on
stderr, and the command exits nonzero.

Exit codes: 1 for general failures; 13 when every failure is a stale
--if-assignee/--if-status guard (the precondition no longer held, nothing was
written — another actor won the race, so retrying the same guard is
pointless).

```
bd update [id...] [flags]
```

**Flags:**

```
      --acceptance string            Acceptance criteria
  -l, --add-label strings            Add labels (repeatable); -l matches bd create -l
      --allow-empty-description      Allow empty description replacement when reading from stdin or file
      --append-notes string          Append to existing notes (with newline separator)
  -a, --assignee string              Assignee
      --await-id string              Set gate await_id (e.g., GitHub run ID for gh:run gates)
      --body-file string             Read description from file (use - for stdin)
      --choice stringArray           Offer an answer to a question bead (repeatable, 2-8; stored as metadata choices; bv shows one button each)
      --claim                        Atomically claim the issue (sets assignee to you, status to in_progress; idempotent if already claimed by you; issues assigned to a pool alias listed in the claim.pools config are claimable too)
      --clear-choices                Remove the choices or the free-text mark (unsets metadata choices and free_text); cannot combine with --choice, --recommended or --free-text
      --clear-notes                  Clear the notes field (--notes "" is refused: an empty value is usually a dead command substitution)
      --clear-wait                   Remove the wait: unsets metadata wait, wait_note, wait_at and wait_by; cannot combine with --wait-on or --wait-note
      --defer string                 Defer until date (empty to clear). Issue hidden from bd ready until then, then auto-wakes to open
  -d, --description string           Issue description
      --design string                Design notes
      --design-file string           Read design from file (use - for stdin)
      --due string                   Due date/time (empty to clear). Formats: +6h, +1d, +2w, tomorrow, next monday, 2025-01-15
      --ephemeral                    Mark issue as ephemeral (wisp) - not exported to JSONL
  -e, --estimate int                 Time estimate in minutes (e.g., 60 for 1 hour)
      --external-ref string          External reference (e.g., 'gh-9', 'jira-ABC', Linear URL)
      --force                        Override refusals: let -a/--assignee overwrite another actor's live in_progress claim (use only for abandoned claims — crashed agent, expired lease; prefer bd reclaim), let -s/--status move the issue into closed (or a configured done status) despite open children or a live blocker (same as bd close --force), and let --notes overwrite existing non-empty notes (use --append-notes to preserve history instead)
      --free-text                    Say the question is answered in prose, not by picking a choice (stored as metadata free_text); cannot combine with --choice
      --history                      Clear no-history flag (re-enable Dolt commit history)
      --if-assignee string           Apply the update only if the current assignee equals this value (--if-assignee '' requires unassigned); a mismatch writes nothing and exits 13 (vs 1 for other failures). Requires a field update; cannot combine with --claim
      --if-revision bd show --json   Apply the write only if the issue's current revision equals this value (the decimal int64 from bd show --json's "revision" field). One id only: refused before any write when combined with more than one issue id. A mismatch writes nothing and exits 13 (vs 1 for other failures). Composes with --if-assignee/--if-status: all guards present must hold.
      --if-status string             Apply the update only if the current status equals this value; a mismatch writes nothing and exits 13 (vs 1 for other failures). Requires a field update; cannot combine with --claim
      --metadata string              Set custom metadata (JSON object, or @file.json to read from file)
      --no-history                   Mark issue as no-history (skip Dolt commits, not GC-eligible)
      --notes string                 Replace the notes field (requires --force over existing non-empty notes; --clear-notes clears; --append-notes appends instead)
      --parent string                New parent issue ID (reparents the issue, use empty string to remove parent)
      --persistent                   Mark issue as persistent (promote wisp to regular issue)
  -p, --priority string              Priority (0-4 or P0-P4, 0=highest)
      --recommended string           Mark one --choice as the recommended default: its letter (a-h, in --choice order) or 1-based number; needs --choice in the same command
      --remove-label strings         Remove labels (repeatable)
      --session string               Claude Code session ID for status=closed, and recorded as metadata claim.session/claim.at with --claim (or set CLAUDE_SESSION_ID env var)
      --set-labels strings           Set labels, replacing all existing (repeatable)
      --set-metadata stringArray     Set metadata key=value (repeatable, e.g., --set-metadata team=platform)
      --spec-id string               Link to specification document
      --stage string                 Set the workflow stage: metadata stage, stage_changed_at and stage_at.<stage> (allowed values: config stage.values, any [a-z][a-z0-9_]* when unset)
  -s, --status string                New status
      --stdin                        Read description from stdin (alias for --body-file -)
      --title string                 New title
  -t, --type string                  New type (bug|feature|task|epic|chore|decision|spike|story|milestone); custom types require types.custom config; aliases: enhancement/feat→feature, dec/adr→decision
      --unset-metadata stringArray   Remove metadata key (repeatable, e.g., --unset-metadata team)
      --wait-note string             Short text saying what exactly the bead waits on (metadata wait_note); needs --wait-on
      --wait-on string               Record what a question bead waits on before the user can answer: a link kind (config link.kinds, e.g. mock, capture, build). Sets metadata wait, wait_at and wait_by; bd link add of the same kind clears it
```

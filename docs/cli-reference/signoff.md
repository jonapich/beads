---
title: "bd signoff"
description: "Review, approve or dispute a closed issue's sign-off summary"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc signoff`.

Review, approve or dispute a closed issue's sign-off summary.

An agent that closes an issue may have made calls on the user's behalf. It
leaves a summary (bd close --signoff-file, or a 'bd-kind: signoff' comment) and
the issue awaits the user's sign-off. With no flag, signoff prints the state
and the latest summary.

  --approve           sign it off; also signs off every issue handed off to
                      this one (and, in turn, to those)
  --dispute "text"    open a follow-up issue (discovered-from this one, same
                      priority, under its nearest open ancestor) carrying
                      the text; this issue stays closed and its sign-off is
                      handed off to the follow-up
  --request           mark an already-closed issue as awaiting sign-off
  --hand-off &lt;id&gt;     hand a disputed sign-off to the issue that resolves it
                      (state handed_off); adds a discovered-from link from
                      that issue when it has none

State lives in metadata (signoff, signoff_at, signoff_by, signoff_note,
signoff_followup, signoff_resolved_by); the needs-signoff label marks the
pending ones.

Examples:
  bd list --signoff pending
  bd signoff bd-123
  bd signoff bd-123 --approve
  bd signoff bd-123 --dispute "stun and stagger must share one formula"
  bd signoff bd-123 --hand-off bd-456

```
bd signoff <id> [--approve | --dispute <text> | --request | --hand-off <id>] [flags]
```

**Flags:**

```
      --approve           Sign off the closed issue
      --dispute string    Dispute the sign-off: opens a follow-up issue carrying this text
      --hand-off string   Hand a disputed sign-off to the issue that resolves it (state handed_off, signoff_resolved_by)
      --note string       With --approve: a note recorded as signoff_note
      --request           Mark a closed issue as awaiting sign-off
```

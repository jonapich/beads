---
title: "bd approval"
description: "Review, approve or reject beads awaiting the user's approval"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc approval`.

Review, approve or reject beads awaiting the user's approval.

With config approval.required set (bd config set approval.required true), every
new bead starts pending approval: it carries the needs-approval label, and bd
ready and bd update --claim skip it until it is approved. Beads parked for a
human already (an awaiting_user.labels label), wisps and infrastructure types
are exempt. With no flag, approval prints one bead's state.

  --approve           approve it; --note "..." records why
  --reject            close it as rejected; --note "..." is the reason
  --request           mark an open bead pending (one that predates the toggle)

--approve, --reject and --request take one or more ids and process them in
order; one failing id does not stop the rest, and the exit code is non-zero if
any failed. With --json they print one object per id. Reopening a rejected bead
is the undo; it keeps approval=rejected, so follow it with --approve (ready to
work) or --request (back to pending).

State lives in metadata (approval, approval_at, approval_by, approval_note); the
needs-approval label marks the pending ones. The toggle only decides what new
beads start as: turning it off leaves the beads already pending pending.

bd create --approved (also on bd q, bd todo add and bd create-form) creates an
already-approved bead; on bd create --graph it covers every node of the plan.
Use it only when the user asked for that exact bead in their own words.

Examples:
  bd list --approval pending
  bd approval bd-123
  bd approval bd-123 bd-124 --approve
  bd approval bd-125 --reject --note "not now"

```
bd approval <id>... [--approve | --reject | --request] [flags]
```

**Flags:**

```
      --approve       Approve the bead(s)
      --note string   With --approve: a note recorded as approval_note. With --reject: the reason
      --reject        Close the bead(s) as rejected (the reason is --note)
      --request       Mark open bead(s) as awaiting approval
```

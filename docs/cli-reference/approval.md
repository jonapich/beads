---
title: "bd approval"
description: "Review, approve, reject or send back beads awaiting the user's approval"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc approval`.

Review, approve, reject or send back beads awaiting the user's approval.

With config approval.required set (bd config set approval.required true), every
new bead starts pending approval: it carries the needs-approval label, and bd
ready and bd update --claim skip it until it is approved. Beads parked for a
human already (an awaiting_user.labels label), wisps and infrastructure types
are exempt. With no flag, approval prints one bead's state.

  --approve           approve it; --note "..." records why
  --reject            close it as rejected; --note "..." is the reason
  --revise            send it back to the agent; --note "what to change" is required
  --request           mark an open bead pending (one that predates the toggle, or
                      one the agent has revised after --revise)

--approve, --reject, --revise and --request take one or more ids and process them in
order; one failing id does not stop the rest, and the exit code is non-zero if
any failed. With --json they print one object per id. Reopening a rejected bead
is the undo; it keeps approval=rejected, so follow it with --approve (ready to
work) or --request (back to pending).

--revise is "not like this, change X and show me again". The bead stays open,
keeps the needs-approval label (approval=changes_requested) and is skipped by
bd ready and bd update --claim, like a pending one. The note is also posted as a
"bd-kind: user" comment. The agent reads it with bd comments &lt;id&gt; --kind user
--last, edits the bead, then runs bd approval &lt;id&gt; --request to put it back in
the user's queue. bd list --approval changes_requested lists what the agents
must rework.

--revise --wait-on &lt;kind&gt; (a link kind: mock, capture, build, ...) is for "I
need to see X before I can decide". It records the wait on the bead (as bd
update --wait-on does; --wait-note "..." adds a note) and remembers that the
user asked for it. When the agent then links that kind (bd link add &lt;id&gt; --kind
&lt;kind&gt; ..., or --file for a capture), the same write ends the wait and puts the
bead back to pending approval in the user's queue, as --request would. Link the
artifact last: the link is the hand-back. Only a wait named by --revise does
this; a wait the agent sets itself with bd update --wait-on, or a bare
--revise, still needs --request. Approving, rejecting, --request or another
--revise drops the wait the earlier --revise named.

State lives in metadata (approval, approval_at, approval_by, approval_note); the
needs-approval label marks the pending and changes-requested ones. The toggle only decides what new
beads start as: turning it off leaves the beads already pending pending.

bd create --approved (also on bd q, bd todo add and bd create-form) creates an
already-approved bead; on bd create --graph it covers every node of the plan.
Use it only when the user asked for that exact bead in their own words.

Examples:
  bd list --approval pending
  bd approval bd-123
  bd approval bd-123 bd-124 --approve
  bd approval bd-125 --reject --note "not now"
  bd approval bd-126 --revise --note "split the API part into its own bead"
  bd approval bd-127 --revise --note "need a capture to decide" --wait-on capture

```
bd approval <id>... [--approve | --reject | --revise | --request] [flags]
```

**Flags:**

```
      --approve            Approve the bead(s)
      --note string        With --approve: a note recorded as approval_note. With --reject: the reason. With --revise: what to change (required)
      --reject             Close the bead(s) as rejected (the reason is --note)
      --request            Mark open bead(s) as awaiting approval
      --revise             Send bead(s) back to the agent with requested changes (needs --note; the note is also posted as a 'bd-kind: user' comment)
      --wait-note string   With --revise --wait-on: a note recorded with the wait
      --wait-on string     With --revise: the link kind (config link.kinds) the user waits on; bd link add of that kind puts the bead back to pending
```

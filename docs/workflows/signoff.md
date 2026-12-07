---
title: Sign-off
description: Have agents summarize the calls they made when closing a bead, and review, approve or dispute each one after the fact.
---

An agent closing a bead often takes small design calls on your behalf: how
two mechanics share a formula, what got renamed, what got dropped. You find
out later, if at all. **Sign-off** makes those calls reviewable: the closing
agent leaves a summary, the bead waits for your verdict, and a dispute turns
into new work without reopening anything.

<Note>
Sign-off is in this fork's default branch, not in an upstream release. See
[Fork Status](/reference/fork-status).
</Note>

## Close with a summary

```bash
cat > summary.json <<'EOF'
{
  "calls_made": ["stun reuses the stagger formula"],
  "what_changed": "added the stun mechanic",
  "removed_or_renamed": ["daze -> stun"],
  "where_to_see": "arena, any heavy attack"
}
EOF
bd close bd-a1b2 --signoff-file summary.json   # or --signoff-file - for stdin
```

That adds the summary as a `bd-kind: signoff` comment, closes the bead, and
marks it pending. Each key holds a string or a list of strings; `commits` and
`captures` are optional extras. If the summary is already a comment, close
with `--signoff-needed` instead.

To require summaries, name the issue types or labels whose close needs one.
`bd close` then refuses those beads before closing anything, unless the agent
passes a reason to waive it:

```bash
bd config set signoff.types "feature,task,bug"
bd close bd-e5f6 --no-signoff "typo fix"      # closes, records the waiver
```

## Review

```bash
bd list --signoff pending        # closed beads waiting for you
bd signoff bd-a1b2               # state plus the summary, calls first
bd signoff bd-a1b2 --approve
bd signoff bd-a1b2 --dispute "stun and stagger must stay separate"
```

A dispute opens a follow-up bead titled `Dispute: <title>` with the same
priority, linked `discovered-from` the closed one, and comments on the closed
bead. The follow-up lands under the closed bead's nearest open ancestor (its
parent, or the first one above it that is not closed, so it stays inside its
epic and `bd ready --parent <epic>` sees it); nothing is reopened, and with no
open ancestor it has no parent. It copies that ancestor's labels except the
ones that park a bead (`awaiting_user.labels`, `ready.exclude_labels`,
`needs-approval`). The closed bead stays closed, and its sign-off is handed off at once:
the state becomes `handed_off` and `signoff_resolved_by` names the follow-up,
so the bead stops showing up as a dispute nobody has taken. `--request` marks
an already-closed bead pending.

## Hand-off

An agent implements the follow-up like any bead. It must close with a
sign-off of its own, whatever `signoff.types` says: `bd close` refuses a bead
that carries a disputed sign-off unless it gets `--signoff-file` (or an
existing summary comment), and refuses `--no-signoff` for it, because only
you settle your own dispute. When you approve it, `bd signoff <follow-up> --approve`
approves everything handed off to it too, down a chain: dispute the follow-up
and the new follow-up carries both beads, and approving the last one settles
them all. The output lists the beads it approved along with it.

If a different bead ends up resolving the dispute, point the sign-off at it:

```bash
bd signoff bd-a1b2 --hand-off bd-c3d4
```

That works on a closed bead whose sign-off is `disputed` or already
`handed_off` (to re-point it), and refuses any other state, so an agent can't
settle a sign-off you never reviewed. It adds the `discovered-from` link from
`bd-c3d4` when there is none, comments on `bd-a1b2`, and is safe to run twice:
naming the bead it already rides on changes nothing and posts no second
comment. With `approval.required` on, it refuses a `bd-c3d4` that still awaits
your approval, because rejecting that bead would close it with no sign-off to
carry; approve it first (`bd approval bd-c3d4 --approve`) or name another bead.
If `bd-c3d4` is already approved, `bd-a1b2` is approved at once, since nothing
would approve `bd-c3d4` again. `bd prime` flags closed beads still `disputed`
(older data, or a client that wrote the dispute by hand) and tells the agent
to run it. List the untaken ones with `bd list --signoff disputed`, the
handed-off ones with `bd list --signoff handed_off`.

`bd show` prints the summary above the description of a closed bead,
`bd show --context` includes it, and `bd prime` tells the next session how
many beads wait for sign-off.

## Closing a parent

A parent does not close while one of its closed children still awaits your
sign-off, so a dispute of that child always has an open parent to land under.
`bd close <parent>` refuses when a direct child's sign-off is `pending` or
`disputed`, names up to five of them, and tells you how to settle them:

```text
cannot close bd-a1b2: 2 child issue(s) await the user's sign-off (bd-a1b2.1 pending, bd-a1b2.2 disputed); settle them with 'bd signoff <id> --approve' or '--dispute', or use --force to override
```

- A child whose sign-off is `approved`, `handed_off` or `waived`, or that has
  no sign-off state at all, holds nothing. The gate reads the stored state, not
  `signoff.types` or `signoff.labels`, so a project that does not use sign-off
  sees no change.
- It applies to any parent, not only epics, and checks direct children: a
  held task keeps the epic above it open too.
- Closing the child and its parent in one command counts: if the child will be
  left pending by that same `bd close`, the command is refused before anything
  closes.
- `bd close --force` closes the parent anyway and warns on stderr, naming the
  children.
- `bd epic close-eligible` leaves a held epic open (there is no override) and
  prints a `note:` line on stderr for each one.
- Not gated: the automatic close of a molecule root, `bd approval --reject`,
  `bd update --status closed` and a close sent through `bd serve`. A bead
  closed that way can still have pending children.

## Where the state lives

| Metadata key | Value |
|---|---|
| `signoff` | `pending`, `approved`, `disputed`, `handed_off` or `waived` |
| `signoff_at`, `signoff_by` | when and by whom the state was last set |
| `signoff_note` | the dispute text or the waiver reason; `resolved by <id>` on a bead approved through its resolver (a cascade, or a `--hand-off` to an approved bead) |
| `signoff_followup` | the dispute's follow-up bead |
| `signoff_resolved_by` | the bead that carries a `handed_off` sign-off now: the follow-up at dispute time, or what `--hand-off` named. A bead approved through its resolver keeps it as a record of what resolved it; a direct `--approve` clears it |

The `needs-signoff` label is added while a bead is pending and removed when
it is decided, so label-based views see the same set.

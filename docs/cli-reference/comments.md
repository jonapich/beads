---
title: "bd comments"
description: "View or manage comments on an issue"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc comments`.

View or manage comments on an issue.

Examples:
  # List all comments on an issue (issue id is required — there is no "comments list")
  bd comments bd-123

  # List comments in JSON format
  bd comments bd-123 --json

  # Add a comment
  bd comments add bd-123 "This is a comment"

  # Add a comment from a file
  bd comments add bd-123 -f notes.txt

  # Sum the agent token cost recorded on an issue and its descendants, by agent type
  bd comments bd-123 --tokens --json

  # Show the review register: findings and triage decisions, open / fixed / dropped by round
  bd comments bd-123 --findings --json

Records that cannot enter the register are refused when added (see bd comments
add --help).

```
bd comments [issue-id] [flags]
bd comments [command]
```

**Flags:**

```
      --findings      Show the review register of this issue: the findings of its kind review and code-review records and the kind triage decisions on them, open, fixed or dropped, by round
      --kind string   List only comments of this kind, as structured records
      --last          With --kind: return only the most recent one
      --local-time    Show timestamps in local time instead of UTC
      --tokens        Sum the kind tokens comments of this issue and its descendants (newest record per agent_id), by agent_type
```

## bd comments add

Add a comment to an issue.

The comment is written as the actor unless you name an author. An agent signs
its own comments with --author naming itself, for example
--author 'coder · &lt;model&gt; · &lt;effort&gt;'; comments that quote the user keep the
default author. A harness can set BEADS_COMMENT_AUTHOR once per agent instead
of passing --author each time; --author wins over the variable, and with
neither set the author is the actor, as before.

A session can name the beads it works on once in BEADS_FOCUS (ids separated by
spaces or commas, the first is the primary). With it set the issue id may be
omitted and the comment goes to the primary: the first argument is taken as the
id only when it is shaped like one, otherwise every argument is comment text.
An id you name always wins. Pass the text with -f (or --json-file with --kind)
to be sure it is never read as an id. With BEADS_FOCUS unset, an omitted id is
an error.

Kinds review, code-review and triage feed the review register (bd comments &lt;id&gt;
--findings). Their body must be one JSON register record; prose, other JSON, an
object without the record's arrays, and a confirmed / still_open / decision id
that names no finding raised on the bead are refused. Config
review.register-check: warn stores them with a warning, none stores them
silently.

Examples:
  # Add a comment
  bd comments add bd-123 "Working on this now"

  # Add a comment to the primary bead of $BEADS_FOCUS
  bd comments add "Working on this now"

  # Sign a comment as an agent
  bd comments add bd-123 "Tests are green" --author 'coder · Sonnet 5.5 · high'

  # Add a comment from a file
  bd comments add bd-123 -f notes.txt

```
bd comments add [issue-id] [text...] [flags]
```

**Flags:**

```
  -a, --author string      Author to record on the comment (default: $BEADS_COMMENT_AUTHOR, else the actor)
  -f, --file string        Read comment text from file
      --json-file string   Read a JSON comment body from a file (- for stdin); requires --kind
      --kind string        Store a kinded comment (e.g. handoff); read back with bd comments <id> --kind <kind>
```

## bd comments list

Invalid — use bd comments &lt;issue-id&gt; to list comments

```
bd comments list [flags]
```

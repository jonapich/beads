---
title: "bd close"
description: "Close one or more issues"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc close`.

Close one or more issues.

If no issue ID is provided, closes the last touched issue (from most recent
create, update, show, or close operation). This fallback only applies in
interactive sessions (stdin is a terminal); in scripts and agent sessions a
missing ID is an error, so a command built from an empty variable cannot
silently close an unrelated issue. Set BD_LAST_TOUCHED_FALLBACK=1 to allow
the fallback anywhere, or =0 to disable it entirely.

When closing multiple issues, provide one --reason for all IDs or repeat
--reason once per ID. Reasons map positionally: the first --reason applies
to the first ID, the second --reason to the second ID, regardless of where
the flags appear in the command line.

Closing a molecule's last open step also closes the molecule's root, with
the reason "all steps complete", when the root is a poured molecule, a wisp,
or an epic labeled "template"; any other epic stays open as close-eligible
work. A root that would refuse its own close (an open blocker, a pin, another
assignee) stays open with a warning, and the step's close stands. Under
--json, the step's entry names the closed root (auto_closed_molecule) or the
refusal (molecule_auto_close_refusal). --continue claims the next ready step
in the molecule for you; add --no-auto to only show it.

A parent whose closed children still await the user's sign-off (pending or
disputed) stays open until they are approved or handed off; --force closes it
anyway with a warning.

--commit &lt;rev&gt; records the commit the work landed in as a typed commit link on
every closed issue (see bd link add --kind commit), with the branch it was made
on and the git repo it lives in. The revision is resolved to its full hash and
checked before anything is closed, so a bad one closes nothing. Write the
revision out (--commit HEAD); the branch defaults to the current one when it
contains the commit (--branch overrides it). --commit-repo &lt;dir&gt; resolves the
revision in another git repo, for a tracker whose commits live in child repos.
Closing an already-closed issue with --commit adds a further commit link, so one
issue can name a commit per repo. bd orphans --unmerged lists closed issues
whose commit is not on the main branch yet.

Examples:
  bd close bd-12 --commit HEAD
  bd close bd-12 --commit HEAD --commit-repo ../app

```
bd close [id...] [flags]
```

**Aliases:** done

**Flags:**

```
      --branch string                Branch recorded with --commit (default: the current branch, when it contains the commit)
      --claim-next                   Automatically claim the next highest priority available issue
      --commit string                Record this commit as a typed commit link on each closed issue (resolved in --commit-repo; e.g. HEAD)
      --commit-repo string           Git repo --commit is resolved in (default: the current directory)
      --continue                     Auto-advance to next step in molecule
  -f, --force                        Force close pinned issues, unsatisfied gates, open children, or children awaiting sign-off
      --if-revision bd show --json   Apply the write only if the issue's current revision equals this value (the decimal int64 from bd show --json's "revision" field). One id only: refused before any write when combined with more than one issue id. A mismatch writes nothing and exits 13 (vs 1 for other failures).
      --no-auto                      With --continue, show next step but don't claim it
      --no-signoff string            Close without a sign-off where config signoff.types/signoff.labels require one; records this reason (state waived)
  -r, --reason string                Reason for closing
      --reason-file string           Read close reason from file (use - for stdin)
      --session string               Claude Code session ID (or set CLAUDE_SESSION_ID env var)
      --signoff-file string          Add this sign-off summary (JSON with what_changed, calls_made, removed_or_renamed, where_to_see; - for stdin) and mark the issue awaiting sign-off
      --signoff-needed               Mark the closed issue as awaiting the user's sign-off (needs a 'bd-kind: signoff' summary comment, or --signoff-file)
      --suggest-next                 Show newly unblocked issues after closing
```

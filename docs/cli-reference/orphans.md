---
title: "bd orphans"
description: "Identify orphaned issues (referenced in commits but still open)"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc orphans`.

Identify orphaned issues - issues that are referenced in commit messages but remain open or in_progress in the database.

This helps identify work that has been implemented but not formally closed.

--unmerged reports the reverse: closed issues whose recorded commit (bd close
--commit, or bd link add --kind commit) is not reachable from the main branch yet,
for example a lane that closed its bead before the merge. Each commit is checked
in the git repo it was recorded in, against git's default branch (a local main or
master wins over origin's, so a merge not pushed yet counts as landed; nothing is
fetched). --merged-into &lt;ref&gt; names another ref to check against. Commits whose
repo or hash cannot be found are not flagged; their count is printed on stderr.
A squash or rebase merge never makes the original hash reachable, so re-close the
issue with the landed commit (bd link rm, then bd close --commit).

Examples:
  bd orphans              # Show orphaned issues
  bd orphans --json       # Machine-readable output
  bd orphans --details    # Show full commit information
  bd orphans --fix        # Close orphaned issues with confirmation
  bd orphans --unmerged   # Closed issues whose commit is not on main yet
  bd orphans --unmerged --merged-into origin/main
  bd orphans --label theme:personal             # Only orphans with this label
  bd orphans --label-any theme:personal,theme:ventures  # Orphans with either label

```
bd orphans [flags]
```

**Flags:**

```
      --details              Show full commit information
  -f, --fix                  Close orphaned issues with confirmation
  -l, --label strings        Filter by labels (AND: must have ALL). Can combine with --label-any
      --label-any strings    Filter by labels (OR: must have AT LEAST ONE). Can combine with --label
      --merged-into string   With --unmerged: check against this ref instead of the repo's default branch
      --unmerged             List closed issues whose recorded commit (bd close --commit) is not on the main branch yet
```

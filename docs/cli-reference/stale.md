---
title: "bd stale"
description: "Show stale issues (not updated recently)"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc stale`.

Show issues that haven't been updated recently and may need attention.
This helps identify:
- In-progress issues with no recent activity (may be abandoned)
- Open issues that have been forgotten
- Issues that might be outdated or no longer relevant

--days counts whole days since the last update. --idle counts a shorter silence
(for example 45m or 3h) on in-progress issues, as the newest of the last update,
the lease heartbeat and the last comment, and adds stage, claim_session,
last_activity, idle and idle_seconds to --json rows. The two are alternatives.
Plain bd stale --days is unchanged. To find claims whose lease has run out, see
bd list --stale-claims.

```
bd stale [flags]
```

**Flags:**

```
  -d, --days int                Issues not updated in this many days (default 30)
      --exclude-label strings   Exclude issues that have ANY of these labels
      --idle string             In-progress issues with no activity (update, heartbeat or comment) for this long, e.g. 45m or 3h; alternative to --days
  -l, --label strings           Filter by labels (AND: must have ALL). Can combine with --label-any
      --label-any strings       Filter by labels (OR: must have AT LEAST ONE). Can combine with --label
  -n, --limit int               Maximum issues to show (default 50)
  -s, --status string           Filter by status (open|in_progress|blocked|deferred)
```

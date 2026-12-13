---
title: "bd heartbeat"
description: "Refresh the lease on an issue you hold in_progress"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc heartbeat`.

Refresh the lease on an issue you currently hold in_progress.

A claim carries a lease that expires after a TTL: 60 minutes by default, or the
workspace's lease.ttl setting (bd config set lease.ttl 2h; a Go duration
greater than zero). Claims and heartbeats both use it, so a heartbeat renews the
lease for the TTL configured when it runs. A worker keeps its claim alive
by heartbeating faster than the TTL; once it stops (because it died), the lease
goes stale and 'bd reclaim' reverts the issue to ready so another worker can pick
it up. Heartbeat pushes lease_expires_at forward and stamps heartbeat_at = now.

Only the current owner may heartbeat. If the lease has already been reclaimed or
the issue closed, heartbeat fails so the worker learns to stop.

Leases live in an ephemeral, node-local table: a heartbeat that refreshes your
lease writes no Dolt commit and no history, so any cadence comfortably below
the TTL is fine. Only a re-arm (the first heartbeat of a claim that has no
lease, such as one set by a plain update) is recorded as a change to the issue
and committed, once. Leases are only enforceable on the node that granted them;
cross-machine claim visibility rides the issue's status and assignee, which do
commit.

With no id, heartbeat refreshes every bead in BEADS_FOCUS (ids separated by
spaces or commas; full ids only). A bead with no live claim (open, closed,
released or reclaimed) is skipped, not counted as a failure, so a session can
name all its beads while holding only some; a bead someone else holds, or an
unknown id, is a failure. It exits non-zero when any id fails or when none was
refreshed. With
--json the no-id form always prints an array of &#123;"id","status",...&#125; entries
(status heartbeat, skipped or error). With BEADS_FOCUS unset an id is required.

Examples:
  bd heartbeat bd-123
  bd hb bd-123
  BEADS_FOCUS="bd-123 bd-456" bd heartbeat

```
bd heartbeat [id] [flags]
```

**Aliases:** hb

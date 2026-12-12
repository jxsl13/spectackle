---
schema: v1
prefix: LEASE
---

## LEASE-PERSIST-001 {applies: go:coord.DB.Deregister}
WHEN a server whose SPECTACKLE_AGENT is explicitly set closes, the coordination DB SHALL retain that agent's leases and registry row until lease TTL or agent_ttl expiry.

Rationale: Issue 287: headless call processes deregistered named agents on exit, so a successful claim vanished before the next call.

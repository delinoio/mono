---
"@servers/ownsand-api": patch
---

Keep shared control events, including revocations, moving when agent update evaluation stalls or fails. A dedicated pool of up to two PostgreSQL connections per instance keeps update queries from exhausting the request pool used by heartbeats and relay grants. A failed evaluation can retry on the same channel's next heartbeat.

---
"ownsand-agent": patch
---

A pause or resume that loses to the maximum TTL while its record is saved is no longer reported to the control plane. The state report on reconnect and the resend of unacknowledged updates keep the last published state and revision until the `DELETING` record of the `MAX_TTL_EXPIRED` end is committed, also when the first teardown write fails.

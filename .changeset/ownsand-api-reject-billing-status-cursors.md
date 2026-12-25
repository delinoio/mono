---
"@servers/ownsand-api": patch
---

Reject a billing status page whose `next_sequence` differs from its highest returned sequence (or from the request cursor on an empty page), so the status poll never skips statuses.

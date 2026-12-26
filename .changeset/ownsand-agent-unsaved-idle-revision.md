---
'ownsand-agent': patch
---

The agent no longer reports a sandbox revision whose record save failed when it reports a moved idle deadline. State reports and resends keep the previous record until a retry succeeds.

---
"ownsand-agent": patch
---

The process test runtime on Linux now reports an incomplete worker inventory when the only parent link between the helper and a readable worker is a process entry that the listing cannot read and that is in the helper session. Pause and Resume fail instead of reporting success with that worker omitted, and Delete and the supervisor cleanup signal the groups behind that entry and report the error. Only the process test runtime changes; unrelated unreadable entries still do not fail the discovery.

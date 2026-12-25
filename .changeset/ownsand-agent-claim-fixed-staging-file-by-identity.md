---
"ownsand-agent": patch
---

`ownsand-guest` now claims a fixed staging file by the identity of the open file before it truncates it, so two overlapping in-process writes that reach one staging file under different names, such as a hard link, can no longer both write it: the later claimant fails with a busy error and leaves the stage and its destination unchanged.

---
"ownsand-agent": patch
---

`ownsand-guest` now rejects a second in-process write to a fixed staging file that reaches the same file through another path, such as a symbolic link to the directory, before it opens the file, so overlapping writers can no longer share one staging file.

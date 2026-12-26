---
'ownsand-agent': patch
---

Fix a race in the process test runtime that could replace the guest helper's
launch error with "file already closed".

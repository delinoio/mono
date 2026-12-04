---
"sandrun-api": patch
---

Stop the inline sandbox deletions of a runner profile deletion when its request ends. The committed deletion stays and the reconciler finishes the `DELETING` runners.

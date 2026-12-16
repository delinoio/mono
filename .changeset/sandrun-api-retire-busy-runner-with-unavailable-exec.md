---
"sandrun-api": patch
---

Retire a busy GitHub runner and delete its sandbox when OwnSand confirms that the reserved exec of its program is unavailable and no exec ID was saved. The request of the started job keeps its state until GitHub completes it.

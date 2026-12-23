---
"sandrun-cli": patch
---

Finish a sync retry when a path that an earlier failed sync turned from a file into a directory was then removed locally. Sync no longer fails on every attempt with "Is a directory".

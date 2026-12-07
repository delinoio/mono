---
"sandrun-console": patch
---

Send the single-use GitHub callback code and state through a direct transport call so they never enter the shared mutation cache, and keep a late link response from changing the navigation of a later visit.

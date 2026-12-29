---
"byoa": patch
---

Apply the run directory policy before probing unpermitted Windows UNC and device volumes or accessing the filesystem with an empty policy. Return the same error for missing paths, files, and directories outside the policy.

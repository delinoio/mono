---
"byoa": patch
---

A run that asks for permission with OpenCode 1 now keeps the rules of your `OPENCODE_PERMISSION` value and adds the rules of `byoa`, which have priority. Before, `byoa` replaced your value. A value that is not a valid permission configuration now fails the run.

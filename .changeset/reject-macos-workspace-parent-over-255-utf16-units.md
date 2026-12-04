---
"sandrun-api": patch
---

Reject a macOS dev session workspace path with a parent component over 255 UTF-16 code units when a runner profile is created or updated. Preparing such a workspace failed with a file name error after dispatch. Linux and Windows paths and the final component limit do not change.

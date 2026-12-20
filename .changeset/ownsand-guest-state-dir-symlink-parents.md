---
"ownsand-agent": patch
---

Create missing state directory parents at the location that the operating system resolves when the state path contains `..` after a symlink, instead of a lexically cleaned sibling.

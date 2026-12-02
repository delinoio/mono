---
"ownsand-cli": patch
---

On Windows, `file read --to` now keeps the access control list of an existing destination when it replaces the file, including whether the list is protected from inheritance. If the CLI cannot read or apply the list, the command fails and leaves the original file unchanged.

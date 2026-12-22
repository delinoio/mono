---
"ownsand-cli": patch
---

On macOS, `ownsand file read --to` now keeps the extended access control list of the file that it replaces. The new file no longer gets the inherited entries of the directory when the replaced file had no access control list.

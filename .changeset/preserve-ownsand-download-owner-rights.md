---
"ownsand-cli": patch
---

Keep the effective access of a replaced file on Windows when its access control list has an Owner Rights entry. `file read --to` now gives the temporary file the owner of the replaced file before it writes any content, and fails without replacing the file when it cannot assign that owner.

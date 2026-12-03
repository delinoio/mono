---
"ownsand-cli": patch
---

Exit with an error when `billing status` writes the usage table and the output accepts fewer bytes than given without an error. The command no longer prints the notes after the table in that case.

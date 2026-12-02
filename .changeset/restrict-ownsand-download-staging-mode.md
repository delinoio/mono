---
"ownsand-cli": patch
---

Create the temporary file of `file read --to` with no permission bit that the replaced file lacks on Linux and macOS. The CLI still sets the exact permission bits of the replaced file before it renames the temporary file.

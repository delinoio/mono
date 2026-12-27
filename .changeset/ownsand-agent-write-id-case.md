---
"ownsand-agent": patch
---

A file write now treats two spellings of one `write_id` that differ only in hex case as the same write. A retry or a later chunk in the other case continues the write instead of failing with `not_found` or creating a second staging file.

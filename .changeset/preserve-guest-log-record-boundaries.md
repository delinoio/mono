---
"ownsand-agent": patch
---

The Windows guest helper keeps JSON log records on separate lines in `guest.log`. When an earlier run left an unfinished last record without a newline, the helper now ends it with one newline before it appends the first new record, including the failed-rotation warning. Old bytes stay unchanged, and an empty file or a file that ends with a newline gets no extra blank line.

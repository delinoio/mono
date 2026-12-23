---
"ownsand-agent": patch
---

Reject a macOS guest disk whose GPT header has a nonzero `Reserved` field. The agent accepted such a primary or backup header on a disk that already had the requested size, and a disk growth copied the value of the primary header into both headers. Both operations now return a `gpt:` error and leave the disk unchanged.

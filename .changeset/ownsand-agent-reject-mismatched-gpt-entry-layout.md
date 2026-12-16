---
"ownsand-agent": patch
---

Reject a primary or backup GPT header whose entry count or entry size differs from the partition table, even when the entry array has the same size in bytes, so the preflight check fails with a `gpt:` error that names the field.

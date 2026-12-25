---
"ownsand-agent": patch
---

Check the usable sector range of both GPT headers on a macOS disk that already has the requested size. A header whose first or last usable sector differs from the partition table, or whose range overlaps the backup entry array, now returns a `gpt:` error before the cold boot proceeds.

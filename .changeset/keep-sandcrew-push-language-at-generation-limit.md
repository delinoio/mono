---
"@apps/sandcrew": patch
---

Keep the Web Push language preference following explicit language selections when the stored selection generation is at `Number.MAX_SAFE_INTEGER`. The shared `delino-i18n` runtime now keeps generations at that limit instead of storing an unsafe value that it reads back as `0`, which made the push worker skip every later selection.

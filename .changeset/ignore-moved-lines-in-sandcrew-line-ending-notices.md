---
"@apps/sandcrew": patch
---

Stop showing "Line endings changed" on a large tool diff only because a line moved. A line that stays in place and switches between LF and CRLF still shows the notice.

---
"sandcrew-console": patch
---

Show the full unsigned exit code of an agent that ended on Windows, such as 3221225477 for `0xC0000005`, instead of the wrapped negative number. The chat view falls back to the previous exit code for events that the bridge wrote without the new field.

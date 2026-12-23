---
"sandrun-cli": patch
---

A positive `wait_session` of `sandrun mcp` now advertises its timeout to the server rounded up, so the server cannot end a lookup before the tool deadline. A server deadline error before that deadline, also in the last millisecond, now returns as an error instead of the last session state.

---
"ownsand-cli": patch
---

Escape control characters in the confirmation that `org delete`, `member remove`, `snapshot delete` and `template delete` print in text mode, so an ID with a line feed or escape sequence can no longer forge an extra line. The request still carries the exact ID.

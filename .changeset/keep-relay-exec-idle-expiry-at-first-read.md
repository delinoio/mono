---
"ownsand-sdk": patch
---

Keep a relay exec attempt expired when the first `wait()` or iterator read of an unread handle claims its buffered first event at or after the 90-second idle cutoff, before the SDK's idle timer callback has run. The attempt ends with the idle error and continues with `AttachExec` for the same exec ID from the delivered offsets, instead of getting another 90-second idle interval. A first read before the cutoff still pauses the idle clock.

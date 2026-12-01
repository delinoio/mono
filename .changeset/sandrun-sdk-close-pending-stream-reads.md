---
"sandrun-sdk": patch
---

Close exec streams and queue watches during a pending read. Discard later events and skip reconnecting when the consumer closes the iterator.

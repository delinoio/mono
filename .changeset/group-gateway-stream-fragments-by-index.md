---
"delino-gateway": patch
---

Guard policies now group streamed fragments by the numeric value of their index, so that `1` and `1.0` name the same tool call. A guarded stream with an invalid index fails.

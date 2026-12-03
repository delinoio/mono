---
"sandrun-api": patch
---

Keep the queue watch admission slot until the response, including its final status, has finished. A replacement watch is rejected with `resource_exhausted` while an earlier response is still ending, and is admitted afterwards.

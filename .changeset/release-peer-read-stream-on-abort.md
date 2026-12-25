---
"ownsand-sdk": patch
---

Release the stream entry and the buffered frames of a peer-to-peer `readFile` as soon as the caller aborts it after a chunk, even when the caller never resumes the iterator. A resumed iterator still rejects with the caller's abort reason and yields no queued data. Other reads on the same peer session are not affected.

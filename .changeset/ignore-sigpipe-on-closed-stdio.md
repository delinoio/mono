---
"sandcrew-bridge": patch
---

Keep the bridge running and keep writing `bridge.log` and `events.jsonl` after the reader of its stdout or stderr closes. The bridge ignores SIGPIPE on Unix and still exits on SIGTERM.

---
"sandrun-api": patch
---

Decode vendor event stream lines as WHATWG UTF-8, so event names, IDs and data are always valid UTF-8, and count the decoded bytes against the event payload limit.

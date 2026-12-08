---
"sandrun-cli": patch
---

End `sandrun mcp` and cancel its active transfers when standard input closes while a response write stays blocked on a standard output that the client keeps open without reading.

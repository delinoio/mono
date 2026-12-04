---
"sandrun-cli": patch
---

End `sandrun mcp` on the first interrupt when the client keeps standard output open but stops reading it. The blocked response write no longer prevents the exit.

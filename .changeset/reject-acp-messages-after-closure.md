---
"byoa": patch
"@servers/sandcrew-api": patch
---

Do not write an ACP request or notification that reaches the writer after the connection closed. The call now reports the closed connection.

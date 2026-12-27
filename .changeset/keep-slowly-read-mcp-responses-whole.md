---
"delino-cli": patch
---

Keep `delino sandrun mcp` responses whole when the client closes standard input and then reads standard output slowly. The server no longer cuts off a response that the client is still reading.

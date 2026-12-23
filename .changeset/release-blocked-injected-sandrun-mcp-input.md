---
---

Let an embedder of the sandrun CLI declare an injected MCP input closable, so that shutdown releases a blocked read. The released binary always reads `os.Stdin`, so nothing is released.

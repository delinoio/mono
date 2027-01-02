---
"@apps/console": patch
---

Clear cached SandFlow memory search results when a fresh history read confirms that another client deleted the memory, so repeating a search never shows a deleted revision while its read is pending or after that read fails.

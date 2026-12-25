---
"sandrun-cli": patch
---

Keep the resume offsets of JSON `session exec` and `session attach` correct after an interrupt. When the CLI had already written the replacement character for pending UTF-8 bytes and the interrupt abandoned the following truncation notice or data, the printed `sandrun session attach` command no longer rewinds over the bytes that the replacement record delivered.

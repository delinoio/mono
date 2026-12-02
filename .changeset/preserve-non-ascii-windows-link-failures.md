---
"sandrun-sdk": patch
---

Report a failed non-ASCII symbolic link on a Windows guest as UTF-8 bytes whatever code page the guest console uses, so sync excludes the link from its counts and manifest and retries it on the next sync.

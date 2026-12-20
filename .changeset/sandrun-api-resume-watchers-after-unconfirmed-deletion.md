---
"@servers/sandrun-api": patch
---

Resume the vendor watchers of an organization after an organization deletion attempt with an unconfirmed final outcome ends without a commit. The hold of that attempt is released once a fresh read shows the organization gone or its deletion intent cleared or taken by another attempt; a failed read or a newer attempt's hold keeps the watchers stopped.

---
"sandcrew-console": patch
---

Reject a Codex `auth.json` upload that starts with a UTF-8 byte order mark. The file is now decoded without dropping the mark, so the console shows its not-valid-JSON error for the file.

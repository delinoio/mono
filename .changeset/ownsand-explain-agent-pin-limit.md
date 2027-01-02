---
"@apps/console": patch
---

Validate the OwnSand pinned agent version before saving, with field errors for versions over 64 UTF-8 bytes and versions with spaces, tabs or line breaks, and keep the missing-version guidance for blank input.

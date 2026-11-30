---
"sandrun-cli": patch
---

Fix macOS workspace sync retries after a file becomes a directory with a canonically equivalent Unicode name. A retry restores synced files and preserves guest-created files when both spellings resolve to the same directory.

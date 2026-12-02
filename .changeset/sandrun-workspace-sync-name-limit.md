---
"sandrun-api": patch
"sandrun-console": patch
"sandrun-cli": patch
---

Limit the final component of a dev session workspace path to 191 UTF-8 bytes, so that the sync file names next to it fit the 255-byte file name limit of the guest. Sync and download of an older profile with a longer component now fail early with a clear error.

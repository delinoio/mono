---
"ownsand-agent": patch
---

The Windows service launcher now removes abandoned temporary files that an interrupted payload write left in its directory (`.payload-<digest>.exe.tmp-<n>`, `.run-<digest>.exe.tmp-<n>` and `.run-<digest>.exe.new.tmp-<n>`) when it starts. It keeps files changed within the last 10 minutes, the selected and previous executables, and unrelated files.

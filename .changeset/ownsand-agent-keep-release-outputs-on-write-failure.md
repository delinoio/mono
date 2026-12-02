---
"ownsand-agent": patch
---

The `release-manifest` tool now replaces its `add-release` manifest and `sign` signature output atomically. It writes a temporary file in the output directory, syncs it and renames it over the target, and removes the temporary file when a step fails. Before, a failed write (for example a full disk) could truncate an existing manifest or signature in place. A failed run now leaves the previous file with its old bytes; new files and replacements still work.

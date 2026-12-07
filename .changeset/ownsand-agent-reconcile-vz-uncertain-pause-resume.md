---
"ownsand-agent": patch
---

Stop trusting the cached paused flag of a macOS VM after a pause or resume that timed out. The next pause, resume or snapshot reads the native state first, so a snapshot no longer copies the disk of a source that the timed-out resume already moved back to running.

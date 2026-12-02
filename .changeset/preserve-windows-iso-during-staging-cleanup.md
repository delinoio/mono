---
"ownsand-agent": patch
---

Keep the Windows ISO when the image build clears staging: a `--iso` path that uses `images/windows.build`, even through a symbolic link, now stops the build before the cleanup. A directory passed as `--iso` now reports that the ISO must be a regular file instead of an unreadable-file error.

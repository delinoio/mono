---
"ownsand-agent": patch
---

Remove abandoned Linux and macOS update staging files (`<exe>.new` and its interrupted write fragments) beside the executable at every agent start, under a per-executable installation guard, so an interrupted update no longer leaves up to 512 MiB files on disk.

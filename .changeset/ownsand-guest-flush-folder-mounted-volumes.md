---
"ownsand-agent": patch
---

`ownsand-guest.exe flush-volumes` on Windows guests now enumerates volumes by GUID and flushes every mounted fixed volume once, including a fixed volume that is mounted only at an NTFS folder and has no drive letter, so a Hyper-V pause no longer leaves its writes in the guest cache. A volume with several mount paths is flushed once, and non-fixed volumes and volumes without a mount path are skipped. An error on one volume or in the enumeration is written to standard error, the other volumes are still attempted, and the command exits with code `1`.

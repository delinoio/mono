---
"ownsand-agent": patch
---

Skip the paused update for a snapshot source whose VM exited during a failed snapshot, so the exit keeps its idle-TTL or lost-on-device end reason. The Hyper-V runtime no longer reports `PAUSED` once the exit of the compute system is confirmed.

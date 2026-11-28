---
"sandrun-api": patch
"sandrun-console": patch
"sandrun-cli": patch
---

Reject Windows runner profiles while OwnSand lacks the outbound networking that SandRun needs. Keep existing profiles available for correction or deletion, and report an unsupported guest OS when legacy requests leave the queue.

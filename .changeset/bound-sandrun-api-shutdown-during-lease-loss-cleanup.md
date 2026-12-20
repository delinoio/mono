---
"@servers/sandrun-api": patch
---

Complete shutdown within the configured drain deadline when lease-loss cleanup is still running, and keep in-process lease reacquisition from overlapping unfinished cleanup.

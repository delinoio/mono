---
"sandrun-api": patch
---

Lock the sponsor request before the runner when SandRun records a definitive no-device result for an unbound sponsored runner. This removes the deadlock with the deactivation of a GitHub installation.

---
"sandrun-api": patch
---

Record request and runner transition telemetry once when a commit succeeds but its reply is lost. SandRun now reads the transaction status after an uncertain commit and drops the telemetry only when the transaction aborted or its status stays unknown.

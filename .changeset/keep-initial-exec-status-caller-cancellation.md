---
"sandrun-cli": patch
---

Return an exec stream error that wraps the caller cancellation when a final status of the initial exec request arrives after the caller context ended and before any event.

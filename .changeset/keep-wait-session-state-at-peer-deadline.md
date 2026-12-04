---
"sandrun-cli": patch
---

Return the last queued or starting state when a `wait_session` wait ends at its own deadline, including when the service reports `deadline_exceeded` up to one millisecond early or the deadline passes before the local timer runs. An earlier caller deadline or an unrelated service error still returns an error.

---
"@apps/delidev": patch
---

Keep the Tauri wrapper from skipping the SIGKILL escalation when the process table cannot be read, keep staging when the group stays unverified, and publish no Linux CLI when Cargo exits with status zero after cancellation.

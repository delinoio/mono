---
"@apps/console": patch
---

Keep Start session disabled while a restored SandCrew new-session form waits for a pending agent option read to confirm its selected mode and model, and fall back to the agent defaults when that read no longer advertises them.

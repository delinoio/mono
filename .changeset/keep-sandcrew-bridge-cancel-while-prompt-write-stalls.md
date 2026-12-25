---
"sandcrew-bridge": patch
---

Send an accepted `cancel_turn` to the agent after a slow `session/prompt` write finishes, instead of dropping it when the one-minute wait ends.

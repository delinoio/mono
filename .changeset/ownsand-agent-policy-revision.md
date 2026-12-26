---
"@delino/ownsand-protos": minor
"@servers/ownsand-api": minor
"@apps/ownsand": patch
---

Add `AgentVersionPolicy.revision`, an ordering token that the control plane increments when it changes the agent version policy, so the console keeps a newer policy with the same update time when a delayed save response arrives.

---
---

Add a test-only hook that observes and fails the `agent.json` write of the OwnSand agent store, and use it to test the manifest checkpoint and the running-version revocation as one write. The hook is not used by the agent and changes no shipped behavior.

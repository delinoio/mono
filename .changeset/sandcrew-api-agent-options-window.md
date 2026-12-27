---
"@servers/sandcrew-api": patch
---

Keep the agent mode and model choices of a vendor in the new-session form when at least 20 newer sessions of that vendor advertised none. `GetAgentOptions` returns the options of the newest session that advertised any, however old it is.

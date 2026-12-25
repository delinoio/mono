---
"@apps/delino-gateway": patch
"@delino/gateway-protos": minor
"@servers/gateway-api": minor
"delino-gateway": minor
---

Show the usage windows, renewal date, fee and list value of your own subscriptions with `account.usage`. The gateway reads the documented usage APIs of OpenCode Go and MiniMax M Plan and estimates other plans from the recorded use. The `reset_soonest` strategy uses the windows, and the alert kinds `pool`, `credential` and `renewal` watch accounts and pools.

---
"ownsand-agent": patch
---

Close pending outbound TCP sockets when an OwnSand sandbox stops on macOS or Windows, even if the guest handshake is still waiting.

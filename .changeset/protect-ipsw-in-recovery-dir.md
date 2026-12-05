---
"ownsand-agent": patch
---

Stop a macOS image build before it changes staging when `--ipsw` lies inside the `.invalid` recovery directory, which the install and recovery steps delete.

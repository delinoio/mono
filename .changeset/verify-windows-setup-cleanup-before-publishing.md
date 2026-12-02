---
"ownsand-agent": patch
---

Confirm that the Windows image build removed the setup script and the answer files before it shuts the guest down. The build now fails before it writes metadata or installs the image when cleanup cannot be confirmed.

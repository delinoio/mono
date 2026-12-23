---
"ownsand-agent": patch
---

Keep the files that the macOS image build installs on the guest inside the mounted Data volume. A symbolic link on the guest disk that leads outside the volume now fails the build instead of changing host files as root.

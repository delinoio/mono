---
"ownsand-agent": patch
---

A Windows image build that is canceled while it applies the image now returns after the ISO is released and before it creates the first-boot VM. Before, a canceled build still created the Hyper-V setup VM and tore it down again.

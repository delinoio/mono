---
"ownsand-agent": patch
---

Stop and reap the root file system formatter when the Linux image build receives HUP, INT or TERM after Bash started the formatter but before the script saved its PID. The build now removes its scratch tree and staged image only after the formatter has ended, and it exits with 129, 130 or 143 without touching an existing image.

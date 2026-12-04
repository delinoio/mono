---
"sandrun-api": patch
---

Store that a sandbox create may have an unknown result before the first replay after a billing rejection. A later billing rejection then looks up the committed sandbox by its create key instead of hiding it. A failed write sends no replay.

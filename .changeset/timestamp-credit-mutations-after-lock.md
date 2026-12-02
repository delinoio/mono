---
"accounts-api": patch
---

Stamp credit mutations (subscription changes and top-up and alert settings) with the time after the billing account lock is held. A mutation that waited behind an earlier one no longer records an earlier time than that change.

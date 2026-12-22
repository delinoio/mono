---
"@apps/delidev": patch
---

Send `SIGKILL` one second after packaging is canceled even when the `ps` process probe stalls. Each `ps` call now ends at the next escalation or verification deadline.

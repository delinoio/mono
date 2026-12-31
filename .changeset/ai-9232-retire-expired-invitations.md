---
"@apps/accounts": patch
---

Refresh the pending invitation list when an open invitation expires while Members stays open, with bounded recovery reads for an expired row that a reply still returns, so expired invitations leave the page without repeated requests.

---
"@servers/accounts-api": patch
---

Apply the pending refunds and chargebacks of a purchase in their arrival order when a fresh Paddle adjustment event finds a credit grant that an earlier release created, so the incoming adjustment no longer takes the credit ahead of older pending adjustments.

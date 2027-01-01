---
"@servers/accounts-api": patch
---

Log `product_access_denied` with the calling machine client ID and product when `ProductAccessService` denies a client or delegation, and log `product_activation_recorded` once when `RecordProductActivation` inserts a first activation.

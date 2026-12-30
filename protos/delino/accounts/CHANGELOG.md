# @delino/accounts-protos

## 0.1.1

### Patch Changes

- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.

## 0.1.0

### Minor Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

## 0.0.6

### Patch Changes

- 794579f: Use Paddle for subscriptions, credit purchases and invoices. Defer automatic top-ups when Paddle locks a subscription for renewal. Before deployment, follow the Paddle settings and cutover steps in the Accounts API contract. Deploy the Accounts web checkout with the server. Each billing account needs a new Paddle subscription.
- c51c685: Restore the links and revoke actions for pending Console invitations after a reload.

## 0.0.5

### Patch Changes

- 5524ccd: A top-up retry no longer starts a second charge when it reaches Accounts after the replay window. **Retry top-up** now only returns the outcome of the first request, and says so when there is nothing left to retry. Use **Make another top-up** to buy credits again.
- 4f1de35: Let organization owners connect a billing account for CI jobs, workflow steps, hosted inference and SandFlow run history storage. Show the quantities in usage and ledger entries.

## 0.0.4

### Patch Changes

- 624f3d9: Let product services list only the organizations that a user can access in that product. Check delegated execution separately from direct access.
- 471acbf: Distinguish revoked product access from a departed member or a deleted organization when products reconcile their data.
- f76691d: Add client bindings for personal and team organizations, product access and first use.

## 0.0.3

### Patch Changes

- 4295825: Document that the `REFUND` ledger entry kind also covers approved chargebacks, and that a chargeback reversal that restores credit is `CHARGEBACK_REVERSAL`.
- ff36b53: Document that `UsageSummaryRow.meter` is `METER_UNSPECIFIED` when the stored meter identifier of an older usage report is not a known meter, and that the row still carries the summed quantity and amount.

## 0.0.2

### Patch Changes

- 938b2d1: Document that usage is deducted below zero only down to the exact signed balance floor, where `ReportUsage` rejects a report atomically with `failed_precondition`, and that `CreateTopUp` needs an `ACTIVE` subscription only for a new charge, not for the replay of a recorded top-up.

## 0.0.1

### Patch Changes

- ec0f296: List billing accounts by stored creation time and use account ID to break ties. Existing ID-only page tokens continue in account ID order.
- 58a5ad8: Show the automatic top-up total as monthly cap usage in billing settings. Clarify in the UI and API documentation that automatic top-ups in progress count toward the monthly cap.
- 37f8eab: Restore the credit that a chargeback removed when Paddle decides the dispute for the seller. A `chargeback_reverse` adjustment writes a `CHARGEBACK_REVERSAL` ledger entry, which `LedgerEntryKind` exposes. A reversal event that an instance of the previous release receives during the rollout is recorded as ignored and Paddle does not redeliver it, so check the Paddle webhook log for reversal events in that window.

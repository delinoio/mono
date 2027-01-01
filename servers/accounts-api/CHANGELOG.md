# @servers/accounts-api

## 0.5.1

### Patch Changes

- c9fc1c7: Log `product_access_denied` with the calling machine client ID and product when `ProductAccessService` denies a client or delegation, and log `product_activation_recorded` once when `RecordProductActivation` inserts a first activation.
- cf14824: Run stale top-up timeouts after the other billing tasks so an account lock wait cannot delay grant expiry or organization suspension.
- 1a18fe4: Log the billing account, Paddle subscription, and checkout transaction IDs when an earlier subscription's cancellation is ignored while a newer checkout is pending.

## 0.5.0

### Minor Changes

- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.

### Patch Changes

- 1935225: Clear the recipient and payload of pending personal data exports after 25 hours when no delivery lease is active.

## 0.4.1

### Patch Changes

- 71c16a0: Use the recorded Paddle payment to detect subscription replays. Apply early cancellations when the subscription binds and remove the worker for checkouts written by previous releases.

## 0.4.0

### Minor Changes

- 9a83348: Billing account, manageable billing account, invitation and ledger lists now reject page tokens that contain only an ID. Restart these lists from the first page if a saved token lacks the creation time.
- f22328b: Usage summaries now require a recognized meter for the specified service. Restart pagination with an empty page token if a saved token contains an invalid meter. A page with a malformed stored key fails until the data is corrected. The usage table identifies each row by service, organization and meter.

### Patch Changes

- cdb7962: Log which billing tasks a worker pass deadline interrupts or skips, including notification delivery when the remaining time is too short. Log automatic top-up wake failures caused by deadlines.
- 16f7ae5: Require the recorded payment and block identifiers before sending billing notices. Save the current credit amount for each recipient before the first expiry email.
- ed4a5c0: Process Paddle reversals from their own queue. Restore credit only for recorded chargebacks on the same transaction and keep refunds separate.
- ed4a5c0: Use the recorded cap month for automatic top-ups. Allow disabling automatic top-ups when a reservation has no cap month while keeping charges blocked. Preserve Paddle acceptance on timeout without treating an update timestamp as payment evidence.
- ca17d71: Require Logto to confirm a user is missing before completing local account deletion after an HTTP 404 response.
- 4b16d5b: Send retried personal data exports to the current primary email. When the address changes, clear the previous recipient and payload, retain the previous request's rate limit slot, and create a replacement when the rate limit allows it.
- 0f82335: Validate Logto display names and avatars when initializing Delino profiles. Trim valid values and use an empty string for each invalid field.
- af02c59: Follow a Logto Management API redirect whose port is the configured one written with leading zeros. The same-origin redirect check is now shared with OwnSand, which does not change behavior.

## 0.3.6

### Patch Changes

- c99858f: Apply the capped part of a refund when a chargeback reversal frees credit from the same purchase.
- e0e4376: Log the committed due suspension summary from organization links.
- 794579f: Use Paddle for subscriptions, credit purchases and invoices. Defer automatic top-ups when Paddle locks a subscription for renewal. Before deployment, follow the Paddle settings and cutover steps in the Accounts API contract. Deploy the Accounts web checkout with the server. Each billing account needs a new Paddle subscription.
- c51c685: Restore the links and revoke actions for pending Console invitations after a reload.
- 9e85fb3: Update the Sentry SDK to v0.50.1, which fixes a shutdown that could wait until its deadline and report an error although the queued error reports were already sent.
- 55a0225: Let concurrent subscription starts wait for the Polar owner lock so they can share a replacement checkout after a billing account deletion rolls back.

## 0.3.5

### Patch Changes

- 3a35e0c: Queue the low-balance notice when a refund or chargeback of a metadata-only
  purchase removes no credit because the due credit expired first.
- 707b116: Reject Unicode white space and product names that are not the documented lowercase names (such as `ownſand` or `OWNSAND`) in `PRODUCT_ACCESS_CLIENTS`. The server now exits at startup for such a value instead of mapping the client.
- 1209bc3: Keep manual and automatic top-ups available during disputes of purchases linked only by metadata.
- 5524ccd: A top-up retry no longer starts a second charge when it reaches Accounts after the replay window. **Retry top-up** now only returns the outcome of the first request, and says so when there is nothing left to retry. Use **Make another top-up** to buy credits again.
- cf52b99: Revoke a billing account member's outstanding invitations when they lose member management through removal, leaving, demotion, or personal account deletion.
- 899ae58: Refuse an organization invitation to your own email address and explain that you are already a member.
- 4557307: Export one OpenTelemetry server span for each HTTP request over OTLP/HTTP when
  `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set.
- 4f1de35: Let organization owners connect a billing account for CI jobs, workflow steps, hosted inference and SandFlow run history storage. Show the quantities in usage and ledger entries.
- e5e47c0: Update the Polar customer owner after a billing ownership transfer or removal of the recorded or unknown Polar owner.

## 0.3.4

### Patch Changes

- d5e85d6: Allow the owner to delete a billing account that owes less than $0.01.
- 48282a5: Exit with status 0 when a signal cancels a startup migration statement that waits on a lock.
- bc5231d: Log an interrupted Resend 429 body read as a transport error.
- f9f8f85: Reject Unicode white space in `EMAIL_FROM` at startup.
- 61ceef5: Make a chargeback reversal consume only the exposure of its own chargeback.
- f987dc9: Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.

## 0.3.3

### Patch Changes

- 0214f01: Implement `AccountService` in `accounts-api` with shared account profiles, user preferences, emailed personal data exports, and ownership-guarded account deletion.
- 9ac8e19: Manage personal and team organizations, membership, product grants and first use in Accounts.
- e612821: Leave `user_id` empty in the `auth_rejected` log record when a valid machine-to-machine token is rejected, instead of writing the Logto application ID as a user ID.
- a996709: Add Delino Console for personal and team organizations. Let owners manage product access separately from organization roles. Allow the Console origin on the Accounts API.
- a53e54f: Reword the low balance and organization suspension lines of the billing emails.
- 21afe4c: Reword the top-up dispute, macOS guest limit and request requeue messages, and the guides that quote them.
- 1190eb1: Use Accounts permissions for OwnSand in shared mode. SandRun uses devices in the same organization without an API key. Direct OwnSand access excludes SandRun sandboxes.
- 11d600a: Reword the error that reports an unconfirmed invitation email.
- 624f3d9: Let product services list only the organizations that a user can access in that product. Check delegated execution separately from direct access.
- 471acbf: Distinguish revoked product access from a departed member or a deleted organization when products reconcile their data.
- bf17fac: The servers now share the log level name parser of the command-line programs.
  The accepted `LOG_LEVEL` values do not change.
- 68be05d: Show prepaid balances, usage and alerts in credits. One USD buys 1,000 credits before tax. Enter top-ups and thresholds in multiples of 10 credits. Payments and invoices stay in USD.
- 38f23db: Move the billing account closure to its own file. The behavior does not change.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.3.2

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).

## 0.3.1

### Patch Changes

- a6225e5: Deploy Accounts, Gateway Cloud, SandRun and SandCrew on Fly.io in Ashburn while keeping OwnSand and its relay on the existing server. Preserve existing public API domains.
- 1242be1: Read stable service identifiers with one shared lookup in the configuration and the billing code. No behavior changes.
- 8bc41a0: Move the billing code for refunds, disputes, and pending adjustments to its own file. The behavior does not change.

## 0.3.0

### Minor Changes

- 1c7f7f2: Replace Paddle with Polar as the payment provider. Before the deployment, configure the Polar organization as the server contract describes and set `POLAR_ENVIRONMENT`, `POLAR_ACCESS_TOKEN`, `POLAR_WEBHOOK_SECRET`, `POLAR_SUBSCRIPTION_PRODUCT_ID` and `POLAR_TOP_UP_PRODUCT_ID`. The server does not start without them and no longer reads the `PADDLE_*` settings. The migration ends all Paddle subscriptions and keeps the credit, so start a new subscription for each billing account. Top-ups can now ask the customer to authenticate the payment, and stop while a payment is disputed.

### Patch Changes

- 3527d19: Read the access check and the ledger page of `ListLedgerEntries` from one database snapshot. Before, a request that overlapped the deletion of a billing account could return the entries of the deletion with the access of the live account.
- 0cdc6b8: A refund or chargeback of a payment that matched a billing account only through checkout metadata now removes only the unused credit of that payment. It no longer takes other credit and no longer creates debt.
- 12d5c19: Improve the wording of billing account invitation and notification emails.
- b45e809: Read the answer to a top-up charge during the complete 20-second deadline. Before, the server stopped after 15 seconds and reported a slower charge as unconfirmed until the payment webhook arrived.
- 0ba8b19: Do not count a Resend response with invalid UTF-8 as acceptance of an email.
- f758b5c: Log the failures of a subscription cancellation reconciliation run when a server shutdown interrupts it. Before, the shutdown could hide a failure that had already occurred.
- b8bc29b: Return the new billing account when the server confirms that it was saved, even if the confirming database transaction then fails to close. Before, the request failed and a retry could create a second account with the same name.

## 0.2.5

### Patch Changes

- 831022b: Queue a separate blocked or suspended notice for each block period of an organization link, also when a genuine recovery is followed by a block with the same start time. The deduplication key of a block that follows a recovery now ends with the recovery sequence; the key of the first block period is unchanged, and a pending notice that an older version queued without the sequence for a later block is still delivered while its block is current. During a rolling deploy, an older replica abandons the notice of a second or later block period as an invalid key.

## 0.2.4

### Patch Changes

- 0b90f09: Keep the billing account and transaction IDs in the log record of a duplicate Paddle webhook delivery.
- 49332ed: Read the membership check and the page of `ListLinkedOrganizations` from one database snapshot.
- df413e2: Log the committed progress of a suspension sweep that fails after it recomputed at least one billing account.
- 6949c65: Stop the server at startup when `DATABASE_URL`, `LOGTO_M2M_CLIENT_SECRET`, `RESEND_API_KEY`, `PADDLE_API_KEY` or `PADDLE_WEBHOOK_SECRET` consists only of Unicode white space, such as U+00A0, with an error that names the setting and omits the value.
- fe1e78a: Deliver the credit expiry reminder of a grant when a chargeback reversal restores usable credit before the expiry after the worker abandoned the reminder for a spent grant, if no recipient got it.

## 0.2.3

### Patch Changes

- 1849ae0: Keep the deadline that a suspension sweep, a standing refresh or a page deadline check observed as due when the clock moves backward before the billing account recomputation, so a due suspension, cancellation or credit expiry is recorded once and not left to a later sweep.

## 0.2.2

### Patch Changes

- f8aa85e: Return the caller's own cancellation or deadline status when its context ends during a shared Logto signing-key lookup, even when the shared fetch has already failed, so the request no longer logs a false `auth_rejected` record.

## 0.2.1

### Patch Changes

- 4c3fb25: Add `Vary: Origin` to the server-wide `OPTIONS *` response.
- fb1857f: Isolate the Paddle test fake's stored transactions from the seed value and from returned snapshots, including items, payments, billing period and billed time.
- 6f69e5e: Skip the billing worker, metrics and the public server when a shutdown signal arrives between the last startup check and the start of the background tasks. The server now exits without a drain.
- f3e96ac: Count the lifetime of the Logto Management API token from the start of the token request, so a delayed token response cannot extend its reuse beyond the one-minute refresh margin.
- b6a7e87: Replace email-shaped text in billing account and organization link names with `[redacted-email]` in billing audit event details. The stored display names do not change.
- a941f53: Return the context error of a canceled directory lookup when the shared Logto token refresh fails at the same time.
- 7b16e4e: Refuse a redirect of the Logto Management token and profile requests to another scheme, host name or port than the configured endpoint, so the client secret and the access token never leave the configured origin. The refusal fails with the fixed status error and logs `logto_management_redirect_refused` without the redirect target.
- 596fda7: Log the actual Connect code of an early JSON error even when the bounded capture ends inside a later member.
- 9fbeb27: Keep the order of billing settings changes when the server clock moves backward. `UpdateAutoTopUpSettings` and `UpdateAlertSettings` no longer store a settings or audit time earlier than that of a previous settings change on the same billing account.
- e39fcb1: Use the clock sample that the handler takes after the billing account lock for the local writes of `StartSubscription`, `CancelSubscription` and `ResumeSubscription`, so the checkout, subscription rows and audit event of one mutation share one time. Provider timestamps and no-op paths are unchanged.
- be60f39: The billing worker now stops a slow list of saved subscription cancellations when the time budget of that task ends, so later billing tasks can start.
- 000aa68: Group HTTP server error reports from scoped IPv6 clients (for example `[fe80::1%eth0]:51234`) into one issue by replacing the address and port with `<addr>` in the grouping key.
- 52dcebe: Leave the `user_id` of the Accounts API `rpc` log record empty for a machine-to-machine caller, so an application ID is not logged as a user ID.
- 0106365: Keep every log attribute in error reports, with the value that the log shows. Attributes whose names contain a dot no longer overwrite grouped attributes (the report key now writes such a dot as `\.` and a backslash as `\\`), durations, times, lists and objects keep their JSON form, and a value such as NaN no longer removes all attributes from the report.
- f00c0d2: Give a new link to an unpaid billing account the full three-day grace period when the clock of the instance that creates it is behind the recorded billing decision. Before this change, the link could start suspended.
- 651d31c: Keep a chargeback reversal that the previous release stores while the upgrade moves pending reversals (migration 00018). Startup migrations now run at the Repeatable Read isolation level.
- e26b86f: Keep server telemetry shutdown bounded when standard output stops taking data. A failed shutdown now waits for its `telemetry_shutdown_failed` record only until the shutdown deadline, plus at most 100 milliseconds, instead of waiting for as long as the write is blocked.
- b8d7bc5: Write the `rpc` log record of an Accounts API call whose handler panics, with the code `internal`.
- 0671e6a: Log the `internal` code in the one `rpc` record of a unary call whose response connect-go fails to serialize, instead of `ok`.
- 931b077: Log the actual status code in the `rpc` record of a native gRPC request that connect-go rejects before the interceptors run, such as an oversized or undecodable message. The mount logger now reads the status from the trailer representation of the response, so the record no longer shows `unknown`. The response to the client is unchanged.
- 3960e20: Log `billing_paddle_cancel_unconfirmed` when Paddle answers an immediate subscription cancellation with a success status but no decodable subscription, instead of `billing_paddle_call_failed`.
- 390d7d3: Starting a new subscription checkout now immediately applies billing status changes that are due for the linked organizations, such as a suspension.
- 13f2071: Record an error report delivery that ends with any non-2xx response, and give a
  delivery that gets no response the `transport` error class.
- c3ca470: Stop at startup when `OTEL_RESOURCE_ATTRIBUTES` has an empty attribute key or a value that is not valid UTF-8 after percent decoding. Before, the server started and silently lost the entry or the resource metadata series.
- 05610d7: Reject a configured browser origin that has an IPv6 address without brackets (for example `https://2001:db8::1:8443`), even with `GODEBUG=urlstrictcolons=0`, instead of reading the last group as a port. Write the address in brackets.
- 52aadc0: Report the number of pending adjustments that a billing reconciliation actually cleared.
- e2f5f65: Return an empty usage summary for a UTC month that is later than the current month of the API clock. Before this change, the summary could show usage that was stored for that month, for example after a clock correction.
- 24a69db: Return no deadline error when server telemetry shuts down again after the error
  reports were sent. A repeated or overlapping shutdown with time left no longer
  writes a `telemetry_shutdown_failed` record with the `deadline_exceeded` class
  for them.
- 665942a: Stop error reports when server telemetry shuts down. A shutdown that reaches its deadline or is canceled now cancels the report request in flight and sends no other report, and loggers that the server created earlier no longer submit reports after the shutdown starts.
- 7be5e64: Stop continuous profiling once when server telemetry shuts down more than one time. A repeated shutdown no longer waits for its whole deadline on the stopped profiler or leaves a goroutine behind, and overlapping shutdown calls no longer crash the server.

## 0.2.0

### Minor Changes

- 3eb51c1: Push continuous CPU and heap profiles to Grafana Pyroscope when `PYROSCOPE_SERVER_ADDRESS` is set. An empty `PYROSCOPE_SERVER_ADDRESS` keeps profiling off. `PYROSCOPE_CF_ACCESS_CLIENT_ID` and `PYROSCOPE_CF_ACCESS_CLIENT_SECRET` set the optional Cloudflare Access service token that the uploads send, and `server_started` records `continuous_profiling`.

### Patch Changes

- d3c5138: Exit cleanly when a shutdown signal ends the startup migration lock wait that goose 3.30.2 reports together with its last lock error.
- 2527071: Give the billing worker's reconciliation of saved subscription cancellations a 20-second budget and a cursor that persists across passes, so candidates that are slow to lock no longer use the whole pass or block later candidates and tasks.
- e2d7237: Log a Resend error response whose body stalls or breaks mid-read as a network failure, or as canceled when the send context ended, instead of a provider failure.
- e370a9d: Describe the recorded balance drop in the low-balance email subject instead of claiming the balance is currently low.
- aa030b7: Discard the Paddle error type, code and request ID when a non-2xx reply is over the size cap or does not decode as JSON, so a truncated body never produces error metadata.
- dcc7471: Exit with status 0 when a shutdown signal cancels the startup migration connection while its TCP dial is in flight, instead of exiting with status 1 and the error "operation was canceled".
- 4960f78: Read the clock again after the Paddle cancellation when a billing account is deleted, so credit that becomes due while the cancellation is in flight expires with its own entry and log instead of counting as forfeited.
- 4960f78: Expire grants that the recorded billing decision already counts as due before a usage deduction consumes credit, so a slower clock sample no longer spends them and leaves only part of the expiry for the worker.
- 3afc1bf: Store pending chargeback reversals in their own table, so a rollback to the release before chargeback reversals cannot apply a pending reversal as a debit and delete it, and keep applying reversals that the previous release stored in the pending adjustment table exactly once.
- 72969a1: Keep the expired state and timestamps of expired invitations when a billing account is deleted; deletion revokes only invitations that are still pending.
- c5db130: Keep a PAST_DUE subscription PAST_DUE when a payment that an earlier release applied is delivered again.
- 26af65c: Leave a credit grant eligible for an expiry reminder when its credit is consumed before the reminder job locks it, so credit restored by a chargeback reversal still gets a reminder.
- f515cfd: Log the `delivery_failed` reason on the `invitation_revoked` audit event that compensates an undelivered invitation.
- 80646f0: Account chargebacks and their reversals the same way in every delivery order: a reversal restores only credit that chargebacks removed and waits for its chargeback instead of restoring an unrelated refund, and a later chargeback that the cap held back while an earlier one still held the credit is removed once the reversal frees it. The change adds nullable columns and indexes in migration 00019.
- 9b1627d: Return `canceled` or `deadline_exceeded`, and write no `auth_rejected` record, when a caller leaves while it waits for the Logto key set refresh, instead of `unauthenticated`.
- 63b8af9: Apply the pending refunds and chargebacks of a purchase in their arrival order when a fresh Paddle adjustment event finds a credit grant that an earlier release created, so the incoming adjustment no longer takes the credit ahead of older pending adjustments.
- fd593f0: Read the membership, the balance and the credit grants of `GetBalance` from one read-only snapshot, so a concurrent billing account deletion cannot return the access of the live account with the balance of the deleted one.
- 5ac60f6: Recheck a subscription payment-failure notice immediately before each send, so a payment or subscription replacement that commits during the recipient eligibility read suppresses the email.
- 823d6de: Return the original billing account when the commit reply of `CreateBillingAccount` is lost after PostgreSQL committed, so the owner membership and one audit event match the response and a retry cannot create a second account. A commit that rolled back still returns `internal` and leaves no account.
- 5b6fcbb: Reject a Logto issuer, management endpoint or management resource URL that contains literal Unicode whitespace in its path, and report the setting name without its value.
- 8c9f92c: Stop the server at startup when `USAGE_SERVICE_CLIENTS` holds only separators, such as `,` or `, ,`, instead of starting with no client allowed to call `UsageService`. An unset, empty or whitespace-only value still means no client.
- 23d64d4: Return unavailable instead of failed precondition when the payment provider times out (HTTP 408) while an invoice link is requested.
- 789e3af: Save the credit expiry amount only at a recipient's first eligible send, so a recipient skipped before any send gets the current remainder.
- b711a19: Compute one decision time for the organization billing read, floored at the recorded non-payment start and link status updates, and use it for the balance, standing, suspension and UTC month.
- ceda0c1: Reject an ownership transfer that names the caller with `invalid_argument` before the membership and role checks, so an admin or viewer who names themselves no longer gets `permission_denied`.
- 9b77dba: Cancel in-flight database dials when the pool closes. A positive `pool_min_conns` against an address that never answers the TCP handshake no longer holds shutdown until `connect_timeout`.
- e2526b2: Stop startup with exit status 0 when a shutdown signal arrives while the server resolves the `ADDR` or `METRICS_ADDR` host name, instead of waiting for the resolver.
- 1c7d102: Cancel pending database hostname lookups when the pool closes. A positive `pool_min_conns` with a hostname that never resolves no longer holds shutdown until `connect_timeout`, and the pool rejects new lookups and dials once it closes.
- c9954aa: Close the PostgreSQL session of the migration lock connection when the advisory unlock fails, so a pooled session never goes back to the pool while it holds the lock.
- 9bc0ffb: Write one `rpc` log record for a request that Connect rejects before the interceptors run, such as an undecodable message or a message over the request limit.
- 6b14d17: Write the `billing_subscription_status_changed`, `billing_subscription_checkout_created` and `billing_low_balance` records only after their transaction commits, so a rolled-back change no longer leaves a log for state that was never stored.
- 133dd66: Log the `billing_suspend_due` summary when a usage report records an overdue suspension.
- f834cfb: Log a classification and the HTTP status instead of the error text when a Logto JWKS fetch fails, so the record no longer contains the configured URL, its query values or the key set file path.
- 0905201: Reject an empty bracketed host such as `[]:80` in `ADDR`, `STUN_ADDR` and `METRICS_ADDR` at startup, because it silently bound all interfaces like `:80`.
- b892480: Reject an internationalized hostname in its Unicode spelling in browser origin settings at startup and ask for the Punycode spelling, because a browser sends the Punycode form in the `Origin` header and a Unicode origin never matched it.
- e8e5d26: Reject a scheduled Paddle cancellation when the effective date or the billing period end is missing or zero, so two zero dates no longer confirm it.
- 7eef6cb: Report an invalid `window_start` timestamp of a usage report as `window_start must be a valid timestamp`, apart from a missing one, and date the `organization_unlinked` audit event with the stored unlink time, which is never before the link time.
- 86bf10f: Read a billing status page again when a concurrent refresh changes one of its rows during the deadline check, so a read never returns the copy captured before a grant expiry or a confirmed cancellation.
- 1cf245f: Bound the exporter cleanup after a failed telemetry initialization to the shutdown timeout, so a metrics collector that does not answer no longer delays the startup error.
- 1cf245f: Let each concurrent telemetry shutdown call return at its own deadline instead of waiting for the export of another call.
- 1cf245f: Keep the global OpenTelemetry error handler as it was when telemetry initialization fails, so later SDK errors no longer go to the writer of the failed attempt.
- 63abaa7: Fall back to the generic OTLP endpoint when the logs endpoint override has an explicit port outside 1-65535.
- 1cf245f: Stop the error report client when its shutdown flush times out or is canceled, so the SDK releases its workers, and return when the shutdown deadline passes.
- a03c536: Confirm a Resend send only when the whole 2xx response body is one valid JSON object with a nonblank email ID that the sender read to a clean end within a 64 KiB bound. A truncated, padded, oversized or unreadable acknowledgement now leaves acceptance unconfirmed, so the existing same-key recovery applies.

## 0.1.0

### Minor Changes

- c6b0b4b: Add shared billing accounts with the `owner`, `admin` and `viewer` roles, email invitations through Resend and ownership transfer as the Connect service `BillingAccountService`. The server now stores its data in Postgres with embedded goose migrations, validates Logto access tokens with the scope `accounts:billing`, reads the primary email of an invited user through the Logto Management API and needs the new `DATABASE_URL`, `LOGTO_*`, `RESEND_API_KEY` and `EMAIL_FROM` configuration.
- b5de67b: Add the optional `DIRECT_DATABASE_URL` setting. When it is set, startup migrations connect to it, and `DATABASE_URL` can point to a transaction pooler such as PgBouncer. To use PlanetScale PgBouncer, set `DATABASE_URL` to the PgBouncer endpoint on port `6432` and `DIRECT_DATABASE_URL` to the direct primary endpoint on port `5432`. Without `DIRECT_DATABASE_URL`, the server uses `DATABASE_URL` for everything, as before.
- e146e34: `CreateInvitation` now limits invitation volume. One inviter can create at most 30 invitations, and one email address can receive at most 5, in any 24 hours. Both limits count across all billing accounts and every invitation state, so a revoke, a failed send or a new billing account does not reset them. The call that would exceed a limit fails with `resource_exhausted` and the message `too many invitations; try again later`, stores nothing and sends no email, and the server logs `invitation_rate_limited` with the billing account, the inviter and the limit kind but never the address. A pending duplicate still fails with `already_exists`. Migration `00009_invitation_rate_indexes.sql` adds the two supporting indexes; it only adds indexes and is compatible with the previous release.
- fb640d1: Record the metrics and logs with the OpenTelemetry SDK. `GET /metrics` on `METRICS_ADDR` keeps the same metric names and labels. The Go runtime metrics now use the OpenTelemetry names (for example `go_goroutine_count`), and the `process_*` metrics are removed. When `OTEL_EXPORTER_OTLP_ENDPOINT` is set, the server also exports the metrics and log records over OTLP/HTTP, for example to self-hosted Grafana, with the headers from `OTEL_EXPORTER_OTLP_HEADERS`.
- 388b281: Add prepaid credits with Paddle as the Connect service `CreditService`: the required $10/month subscription through the Paddle checkout, manual top-ups of $25 to $10,000, automatic top-ups with a monthly cap and a shutoff after 2 failures, a credit ledger in micro-USD whose grants expire after 12 months and are consumed first-expiring first, refunds, low-balance, payment-failure and expiry emails, and invoice links. Credit is added only by verified, deduplicated Paddle webhooks on `POST /webhooks/paddle`. Deleting a billing account now cancels its Paddle subscription. The server needs the new `PADDLE_ENVIRONMENT`, `PADDLE_API_KEY`, `PADDLE_WEBHOOK_SECRET`, `PADDLE_SUBSCRIPTION_PRICE_ID` and `PADDLE_TOP_UP_PRODUCT_ID` configuration and serves Prometheus metrics on the optional internal `METRICS_ADDR` listener.
- ba4d70a: Add the service API `UsageService` for Delino services that charge for usage: idempotent usage reports per organization, meter and 5-minute window that deduct the amount from the linked billing account (also below zero) or are kept as unattributed usage, organization links with the billing account role check of the user, the `ALLOWED`, `BLOCKED` and `SUSPENDED` billing status of each linked organization with a pollable change sequence, and the billing and current-month usage of one organization. Services authenticate with a Logto machine-to-machine access token with the scope `accounts:report-usage`, and the new optional `USAGE_SERVICE_CLIENTS` configuration maps each client to the services that it may use. Owners and admins get an email when a linked organization is blocked and when it is suspended 3 days later. Members can list the linked organizations and the monthly usage summary with the new `BillingUsageService`.
- 3f4a823: Send each log record at error level or above to GlitchTip as an error report when `SENTRY_DSN` is set. An empty `SENTRY_DSN` keeps error reports off. `SENTRY_ENVIRONMENT` and `SENTRY_RELEASE` name the environment and release of the reports, and `server_started` records `error_reports`.

### Patch Changes

- 4474708: Stop sending queued credit expiry notices when the grant reaches its expiry time. Keep the delivery records for recipients already processed.
- e2b8ac1: Apply credit expiry and confirmed cancellation deadlines that pass between the standing sweep and result selection when reading billing statuses.
- 235e29b: `accounts-api` now writes a `billing_audit_event` log record only after the transaction that inserted the audit row has committed. Before, a `CreateInvitation` call whose email could not be sent rolled back the invitation and its audit row but still logged an `invitation_created` record. Every other audited operation logs the same record, with the same fields, after its commit.
- 295e339: The billing worker checks its 30-second budget before each automatic top-up claim. A top-up that remains unclaimed stays pending for a later run. One committed charge can continue after the budget expires or the worker is canceled. The Paddle request has its own 20-second deadline, followed by a fresh 10-second deadline to attempt to record the outcome. If the write fails, the worker reports the error and the top-up can remain charging.
- e84a0f8: `UpdateAutoTopUpSettings` now returns the settings that the request saved. The response, including the month-to-date total, is read in the update transaction before it commits. A concurrent update can no longer replace the returned settings, and a read failure now rolls back the settings change and its audit event instead of reporting a saved change as failed.
- b7b61f2: Read the balance and the credit grants of `GetBalance` in one statement, so that a concurrent credit change cannot return the balance of one state with the grants of another.
- b1c0410: Bind the metrics listener before the billing worker starts. A `METRICS_ADDR` that cannot be bound now stops the server with an error before any billing work begins, instead of returning while the worker, and a Paddle call it may start, still runs.
- 765b5f3: Bind a Paddle subscription to a billing account only through a recorded checkout transaction or a recorded subscription. The `billing_account_id` custom data of a webhook, which any browser checkout can set, now only adds credit: it no longer records or activates a subscription, and a failed renewal that matches only through it sends no email.
- 51d5726: Apply the automatic top-up claim budget to database lock waits so a blocked claim leaves the top-up pending. Limit notification delivery in each periodic pass so the worker has time to refresh linked-organization metrics even when due notices remain.
- 6b33138: Exit cleanly when a shutdown signal cancels startup before serving. Release any bound sockets and skip the public server, billing worker, and metrics listener startup.
- c95468e: Close bound listeners and skip serving and billing work when a shutdown signal arrives during the Accounts API startup log.
- c6ab5bd: `accounts-api` now cuts the pool's pending connection attempts when it shuts down during startup. Before, a `SIGTERM` that arrived while a positive `pool_min_conns` preconnect waited for a stalled database made the process wait for the `connect_timeout` before it exited.
- 9016ba7: Exit cleanly when a shutdown signal cancels startup migrations. Keep reporting other migration failures as errors.
- ce92c05: Store each `CORS_ORIGINS` and `WEB_ORIGIN` entry in the form that a browser sends in the `Origin` header (lower-case host, no default port), so an entry such as `HTTPS://Accounts.Delino.IO:443` matches `https://accounts.delino.io`.
- a7c639e: Limit subscription credit to the tax-exclusive amount paid, up to $10 per payment. A checkout that matches a stored record can still activate when its payment adds zero credit.
- f6edbae: Canceling or resuming a subscription now checks whether linked organizations still have usable credit after Paddle confirms the change. If the last credit expires during the request, the change cannot restore billing access.
- 7f83d53: Apply the current UTC month’s automatic top-up cap after acquiring the claim locks, even when the worker waits across a month boundary.
- 608ce05: Close active public HTTP connections when the shutdown drain expires, before the server waits for background cleanup.
- 0e361a2: Close active metrics scrape connections when the five-second shutdown drain expires.
- 62ce766: Close active metrics scrape connections when the listener stops unexpectedly or fails to drain. Preserve the original error.
- 15107ab: The worker that claims a queued automatic top-up now checks the current auto top-up settings before it checks the subscription. A queued top-up that the settings no longer allow (automatic top-up is off, the amount is above the current amount, or the monthly cap has no room) closes as `settings_changed` even when the subscription is canceled. It no longer counts as a failed automatic top-up and no longer sends the payment failure email or turns automatic top-up off. A top-up that the settings still allow but that has no usable subscription still fails as `no_subscription` and counts as a failure.
- 28d203f: Close metrics connections that have not sent a request when shutdown starts, so an idle connection no longer holds the drain until its deadline and turns a normal stop into an error exit.
- 8ab7e00: Deleting a billing account now cancels the open first checkout transaction at Paddle, so a late payment cannot create a subscription for the deleted account. It also completes only when Paddle confirms the subscription cancellation: a 2xx answer without the canceled subscription fails the deletion with `unavailable` and changes nothing. After a rollback that follows a confirmed cancellation, the retry reads the canceled subscription at Paddle and completes the deletion with one forfeiture of the credit.
- e40f711: `accounts-api` now treats a `404` on the immediate Paddle subscription cancellation as confirmed only when it carries the Paddle error code `not_found`. Before, an empty, plain-text, unreadable or differently coded `404` let `DeleteBillingAccount` delete the billing account while the Paddle subscription could still be active. Such a `404` now fails the deletion with `unavailable` and changes nothing, so the owner can retry.
- 9fcd6a0: Require Paddle to confirm subscription cancellation and resumption before saving or auditing either change.
- 4938843: Read organization billing standing, balance, and monthly usage together so that concurrent reports cannot split the response across two billing states.
- 20e1a12: Use the subject "Your Delino credit expires soon" for credit expiry emails. Both email formats include the credit amount and the expiry date and time in UTC.
- 8a474b5: Preserve billing notification retries when the delivery pass ends while the worker records the final recipient. The worker keeps the recorded delivery and retries pending recipients after one minute.
- 4b9f555: Let a request that waits for a Logto Management API token refresh return when its context ends, instead of waiting for another request's refresh to finish, and keep the shared refresh running when the request that started it is canceled.
- ec5158f: `accounts-api` now waits for a committed manual top-up to finish its Paddle charge and record the outcome before it closes the database during shutdown. Before, a charge that was still with Paddle when the 10-second public drain ended could lose its response, and a repeated idempotency key stayed unavailable until a webhook resolved the top-up. A manual top-up that starts after the drain began now returns an unavailable error.
- 4cdea39: Keep delivering a billing notification to the remaining owners and admins after one recipient fails. Before, a recipient whose profile read or email send kept failing stopped the delivery at that recipient, so later recipients never received the email before the notification was abandoned. The `billing_notification_failed` record now also carries `failed_recipients`.
- 4cdea39: Log a billing email send that its context canceled or expired with `error_kind` `canceled` in `billing_email_failed`. Before, the log reported `network` for every canceled send, because the HTTP client wraps the context error in a network error. An HTTP client timeout with a live context still logs `network`.
- 85aaefd: Evict the cached Logto Management API token when a profile retry receives a 401, so the next lookup can use a fresh token.
- 2454b9b: Expire due credit before applying pending refunds and chargebacks in a payment webhook, including credit that expires while the webhook waits for its locks.
- a7c639e: Expire paid credit 12 UTC calendar months after an unambiguous Paddle payment capture. When a delayed webhook creates a grant whose expiry has passed, record the purchase and expire its unused credit in the same transaction.
- 1386cb0: Start the non-payment period of a first link at its recorded link time, so that the block start, the suspension time and the blocked email key match the link.
- 68c3287: Read the clock for the time of a new organization link after the link holds the billing account lock and the organization lock, so a first link starts after an unattributed usage report that committed while the link waited. The link can still start before the end of that report's window when the window ends after the server time; the stored unattributed result stands and a retry charges nothing to the link.
- 1ca84bd: Export the final server error before Accounts API shuts down telemetry.
- ffd8da0: Apply a credit grant at the smallest signed balance. The debt payoff no longer negates the balance, which overflowed at the minimum `int64` value, so the whole grant now pays off debt and stores no remaining credit.
- f64e7a7: Describe automatic top-up shutdowns as past events in billing emails. Ask recipients to enable automatic top-up only if it is still off.
- ce92c05: Reject a `LOGTO_ISSUER`, `LOGTO_MANAGEMENT_ENDPOINT`, `CORS_ORIGINS` or `WEB_ORIGIN` value that has a port but no host name, such as `https://:443`, at startup.
- bc94f5f: Ignore a Paddle subscription entity that is older than the stored one also when it belongs to a different subscription, so that a late event of an earlier subscription no longer replaces a canceled later subscription and makes `StartSubscription` fail with `already_exists`.
- b0130c3: Ignore a repeated completion of an applied subscription payment that arrives in a new webhook event, so it no longer recovers a `PAST_DUE` subscription or clears the nonpayment time. A payment of another transaction still recovers the subscription.
- 7139480: `CreateInvitation` now stores the `invitation_created` audit event in the same transaction as the invitation, before it sends the email. Before, the event was stored in a later transaction after the send, so a failing audit write after a recipient had already accepted the invitation returned `internal` for a committed membership and left no creation audit event. Now a failing audit write rolls back the invitation before any email is sent, and the server no longer revokes an invitation with `reason` `audit_failed`.

  If the email send fails, `CreateInvitation` returns `unavailable` and the `invitation_created` audit event remains. The server attempts to revoke the invitation in a separate transaction. If the revocation succeeds, the server records `invitation_revoked` with `reason` `delivery_failed` after `invitation_created`. If the revocation transaction fails, the invitation stays pending. The server logs `invitation_revoke_failed` and records no `invitation_revoked` audit event.

- ceb7f91: `CreateInvitation` now sends the invitation email after the invitation transaction has committed, not inside it. Before, a rolled-back transaction could already have sent an email for an invitation that did not exist. When the send fails, the RPC returns `unavailable` in every case, and the `invitation_created` audit event that was stored with the invitation stays in the audit history. The server then tries to revoke the undelivered invitation in a separate transaction:

  - If the revocation succeeds, the audit event `invitation_revoked` with `reason` `delivery_failed` follows `invitation_created`, and the caller can invite the address again.
  - If the revocation fails, the server logs `invitation_revoke_failed` and the invitation stays pending. Another `CreateInvitation` for the same address returns `already_exists` until the invitation expires, so an owner or admin must call `RevokeInvitation` for it before the caller invites the address again.

  The Resend idempotency key `invitation/<invitation_id>` still limits one invitation to one email.

- 8ddee8d: CreateInvitation now reads the clock after it holds the billing account lock, so an invitation for the same address that expired while the request waited for the lock no longer rejects the new invitation with already_exists. The new invitation's creation time, its expiry (the creation time plus the invitation lifetime), the audit event time, the response and the invitation email all use that post-lock time.
- 2774841: `AcceptInvitation` now reads the clock again inside the acceptance transaction, after the Logto profile lookup and the billing account lock wait, and checks the invitation state with that reading. Before, an invitation that expired while the request waited was still accepted, because the transaction reused the timestamp from before the lookup. The request now fails with `failed_precondition` and writes no membership, acceptance or audit row. The membership, acceptance and audit times use the acceptance reading.
- 78e0ff8: Accept bare IPv4 and IPv6 literals in bracketed billing invitation email domains across supported Go versions. Reject IPv6 prefixes and zone suffixes.
- 4b9f555: Let a request that waits for a Logto key set refresh return when its context ends, serve a cached signing key without waiting for another request's refresh, and keep the shared refresh running when the request that started it is canceled.
- 8284dad: Return a migration cleanup error during startup shutdown instead of exiting cleanly, and exit cleanly only when the shutdown cancellation is the sole migration error.
- 07ddd75: Keep the delivery progress of a billing notification when the billing worker run times out or stops. Before, the worker sent the emails of a notification in one transaction, so an expired run context rolled back the record of every recipient that had already received the email, and the same notification stayed first in the queue. Now the worker claims a notification with a 5 minute lease, records each recipient right after its send, and defers an interrupted notification by 1 minute without counting a failed attempt, so the next attempt sends only to the recipients that are not recorded and a newer notification can run first.
- b5f7a4f: Keep a newer `PAST_DUE` subscription status when the payment of an older billing period arrives late. The payment still adds its credit once. A payment of the stored period or a later one still makes the subscription `ACTIVE`.
- e3587fa: Keep a pending subscription checkout when a late subscription event of an earlier subscription arrives in any status, not only canceled.
- 82b0ecc: Keep a pending subscription checkout pending when the verified payment of a different, previously canceled subscription arrives late. Only the payment of the open checkout transaction activates the new subscription; the late payment still adds its credit grant once and is logged as `billing_subscription_payment_ignored`.
- 06d0808: Preserve Paddle's original acceptance time when a manual top-up recorded by the previous release times out during a rolling upgrade.
- 0ef0c3f: Record the organization link rename audit time after acquiring the billing account and link row locks so the audit history follows the order of the changes.
- c5f3696: Reject organization link rows with a NULL billing status or status reason next to a status sequence or timestamp, by making the `organization_links_status_complete` check state `IS NOT NULL` for both columns.
- ec0f296: List billing accounts by stored creation time and use account ID to break ties. Existing ID-only page tokens continue in account ID order.
- 336da74: Log subscription cancellation reconciliation after billing account deletion commits.
- fc7b6cc: Log credit expiry after the transaction commits. Each record includes the balance immediately after its grant expired.
- a77fd20: Log pending refunds and chargebacks after the Paddle webhook transaction commits. The log records whether the transaction inserted a new pending adjustment.
- bab743c: Record the HTTP status when the server sends a rejection after a header read timeout. Record status `0` when the connection closes silently.
- 8e3b410: `accounts-api` now logs an `http_request` record for an HTTP/1.0 request with an unsupported `Expect` header when keep-alives are disabled. In that case `net/http` answers `417` without a `Connection: close` header, and the observer missed the response. The HTTP/1.1 `417` still needs `Connection: close`.
- e36b2c5: Write billing organization link and unlink success logs only after the database transaction commits.
- 68499bf: Log each committed database migration if a later migration fails.
- 4b1fce5: Write the `billing_notification_failed` record after the worker settles a failed notice delivery, so the record never reports an abandonment that the database did not store.
- 6afcbac: Queue the low-balance email when a credit grant expires inside a zero-amount usage deduction or a credit grant and the balance falls below the alert threshold.
- ad9dbbf: Word the low-balance email as the recorded event, so a delayed email no longer states a stale current balance.
- 8e6071d: Fix billing account mutations that used the caller's role from before a concurrent membership change: a caller that waited for the billing account lock now gets `not_found` after removal and `permission_denied` after a demotion or an ownership transfer instead of the mutation succeeding.
- 8934371: Shut the server down when the metrics listener fails after it was bound. A terminal metrics listener error now logs `metrics_listener_failed`, drains the public server within the shutdown timeout, waits for the billing worker and exits non-zero with the original error, instead of serving on without metrics until a signal arrives.
- 79689ef: Write the `billing_notification_queued` log record after the notification commits. Each new notification ID produces one record. Rolled-back inserts and duplicate keys produce none.
- 06d0808: Record top-up results and automatic shutoffs in metrics and logs after the database commits. Keep Paddle charge attempts observable when their outcome cannot be saved.
- 7636c80: Keep observing a connection after a request whose parsed `Connection` close flag is set, because `net/http` can still reuse the connection (for example an HTTP/1.0 request with `Connection: keep-alive` followed by `Connection: close`). A later `417 Expectation Failed` on that connection now gets its `http_request` log record.
- afef636: Order ledger entries by creation time and then by descending ID in `ListLedgerEntries`, and add the matching index with migration `00008_ledger_entries_by_time.sql`. A page token that carries only an ID resumes the previous traversal order.
- 8adb23d: List pending invitations by stored creation time, newest first, with descending invitation ID as the tie-breaker. Existing page tokens continue in invitation ID order.
- 68e0974: Return a retryable `unavailable` error when Accounts API cannot check whether Paddle already canceled a subscription or checkout during billing account deletion. The billing account and its credit remain intact until deletion can complete.
- e7ab427: Keep the Paddle status code when the body of an error response cannot be read. An unreadable 429, 401 or 403 answer now counts as not applied, so a manual top-up returns `unavailable` and the same idempotency key can charge again; an unreadable 5xx answer stays unknown.
- 7f35e30: Reject a page token with a negative time or a NUL character in its position with `invalid_argument` in `ListMembers`, `ListInvoices`, `ListLinkedOrganizations` and `ListUsageSummary`. Before, a forged token with a NUL character failed with `internal` and an `rpc_internal_error` log record, and a negative time was accepted.
- ab1985d: Apply an approved Paddle refund or chargeback that arrives before the payment of its purchase: the adjustment is stored as pending, and the webhook that creates the credit grant applies it in the same transaction, so the final balance no longer depends on the delivery order. Adds the `pending_credit_adjustments` table (migration `00004`) and the `pending` webhook result label.
- ec924f4: Keep the canceled subscription in place when an earlier subscription's payment arrives late. The payment still adds credit once, and the billing account can start a new checkout.
- 5f7a002: Preserve billing suspension when a Paddle webhook waits for the account lock. A matched webhook now checks the suspension deadline after acquiring the lock, so it records any suspension that is due and preserves an existing suspension during continued nonpayment.
- 6a15fa0: Allow a Logto profile lookup to retry with a replacement token when Logto rejects a newly cached token.
- c1441b9: Read automatic top-up settings and monthly cap usage from the same database snapshot.
- 871b77b: Return the current UTC month's automatic top-up total when a settings update waits for the billing account lock across a month boundary.
- 253f0f5: Recheck account deletion and billing roles after looking up each notification recipient. Skip recipients who lost billing access and stop delivery for deleted accounts while keeping prior delivery records.
- f215c75: Persist due suspensions when a linked organization's deadline passes while the list request waits. Return the stored billing status and sequence in the same response.
- 9e22e57: Persist billing suspensions that become due while a status poll waits on a billing account. Return the stored suspension and its new sequence in sequence order across pages.
- 9606b5a: `ReportUsage` now rechecks suspension deadlines after waiting for billing account locks. If a linked organization reaches its deadline during the wait and the account remains unpaid, the response includes its persisted `SUSPENDED` status and updated sequence.
- 9d44ea5: Keep checkouts pending until Paddle confirms activation, payment, or a matching cancellation. Reconcile saved cancellations after a rollback and update billing standing when the cancellation takes precedence.
- 548387e: Apply the pending refunds and chargebacks of a purchase whose credit grant already exists. A grant that the previous release created does not drain `pending_credit_adjustments`, so those rows stayed unapplied. The new `reconcile_pending_adjustments` worker task, which also runs at startup, and a payment event for an existing grant now apply and delete them once through `credit_refunds`.
- 44fbcf1: A verified Paddle payment failure updates a timed-out manual top-up. Retrying with the same idempotency key within the replay window returns `failed_precondition` without another charge or failure notice.
- ff887c6: Accounts API logs the reduced subscription credit warning after the credit grant commits. A failed payment webhook that rolls back the grant emits no reduced-credit warning.
- 1379818: Read the remaining credit before sending a credit expiry notice. Stop sending the notice if the credit has been spent or has expired. Keep the amount already used when retrying a recipient's email.
- 759e4b6: Refresh billing statuses in status polls, usage report responses, and linked organization lists when expired credit exhausts the usable balance.
- 412efe4: A refund or chargeback webhook for a purchase now reads the clock again after it holds the purchase lock and the billing account lock. Before, it used the time from before the lock wait, so a credit grant that expired during the wait could still be consumed by the refund. Now the grant is expired first (an `EXPIRY` ledger entry before the `REFUND` entry), and the part of the refund that no usable grant covers becomes debt. The refund cap and the one-time application of each adjustment ID do not change.

  The `reconcile_pending_adjustments` worker task, which applies pending refunds of a purchase that already has a grant, reads the clock after it holds the same locks too.

- d3b3e5e: Reject a Paddle checkout transaction answer that has no transaction ID. Before, a success answer such as `{"data":{}}` stored an empty transaction ID as the open checkout of the subscription. The start call now fails with `unavailable` and keeps no checkout row, so the next call asks Paddle again.
- 2364b9d: Reject Logto URLs with Unicode whitespace in their decoded hostnames at startup.
- 2538d82: Accept only the exact canonical key of a meter when `ListUsageSummary` decodes a stored meter key. A stored key whose separator is in the wrong place, such as `ownsand_relay.egress`, no longer decodes as `METER_OWNSAND_RELAY_EGRESS`; its row now has `METER_UNSPECIFIED`, while the row of the canonical key `ownsand.relay_egress` keeps its meter. Row quantities, row amounts and the account total do not change.
- dbdbc46: Treat a null Logto user profile as a failed lookup. Billing notifications can retry delivery, and invitation recipients can retry acceptance with the same token.
- d3b3e5e: Reject a Paddle success answer whose `data` member is `null`. Before, the client decoded it into a zero entity and returned it as a success, so a one-time charge counted as applied. The call now fails with an unknown outcome: a top-up moves to unknown, a retry with the same key sends no second charge, and a webhook that finalized the top-up keeps its result.
- 6298017: Reject a `LOGTO_ISSUER` or `LOGTO_MANAGEMENT_ENDPOINT` URL with a port above 65535, including a port that has too many digits, when the server starts. The server now exits with an error that names the setting and does not contain the URL, instead of failing on the first request to Logto.
- fd220be: Reject a successful Paddle response whose body exceeds the 1 MiB cap with a fixed error, instead of decoding its truncated prefix. Error responses keep their status classification.
- 8af029d: Starting a subscription replaces a pending checkout that Paddle confirms is canceled or missing. This lets customers start a new checkout after a billing account deletion rolls back.
- a7c2a94: Report credit grants in logs and metrics only after the Paddle webhook transaction commits. A failed delivery no longer counts the rolled-back grant.
- 0bae1d5: Limit every Connect request message to 1 MiB after decompression. A larger request, also a compressed one that inflates over 1 MiB, now fails with `resource_exhausted` before authentication instead of being buffered without a limit.
- 06d0808: Keep timed-out automatic top-ups in their original UTC cap month until Paddle confirms payment failure. A late completion keeps the same cap usage and adds the credit once.
- 5428dfc: Preserve terminal public listener errors when Accounts API drains requests after a shutdown signal.
- b118234: Preserve the Accounts API drain when the first termination signal arrives after a metrics listener failure. Finish in-flight work and report the original metrics error at exit.
- f886abd: Revalidate the automatic top-up settings and the monthly cap when the worker claims a queued automatic top-up, and close a top-up that the current settings no longer allow without calling Paddle.
- cbc86a9: RevokeInvitation now reads the clock after it holds the billing account and invitation locks. An invitation that expires while the revocation waits for a lock is rejected with `failed_precondition`, keeps a NULL `revoke_time` and writes no `invitation_revoked` audit event. A successful revocation uses that one time for the stored `revoke_time`, the audit event and the response.
- bd03c15: Return a representable result when a monthly usage sum exceeds the `int64` range: `GetOrganizationBilling` and `ListUsageSummary` now saturate the quantity and amount sums, and the summary total, at 9223372036854775807 instead of failing with an internal error. Stored usage reports and `ReportUsage` are unchanged.
- 1214ab5: Add the optional `LOGTO_MANAGEMENT_RESOURCE` setting for the API resource indicator of the Logto Management API. It defaults to `<LOGTO_MANAGEMENT_ENDPOINT>/api`, which is correct for Logto Cloud. A self-hosted Logto names the Management API of its default tenant `https://default.logto.app/api`, so `AcceptInvitation` and member display names could not get a Management API token without this setting.
- 30898f1: Wait for Paddle to confirm the payment outcome of an accepted top-up before deleting its billing account.
- 31800cf: Share a failed Logto Management API token refresh between the concurrent lookups that wait for it, so a burst of lookups sends one token request instead of one per caller.
- 00cdb2b: `accounts-api` no longer queues the "credit expires in 7 days" email for a credit grant that expires while the billing worker waits for the billing account lock. The worker now reads the time again after it holds the account lock and the grant row lock, and skips a grant whose expiry time has passed without setting its expiry notice time. A grant that still expires in the future keeps its single notice.
- 49d6440: Start the manual top-up replay window when the server records the top-up. Honor retries that start inside the window while they wait for the billing account lock.
- 4b7efcc: Suppress queued organization billing emails after the organization recovers.
- 1d3ad40: Stop sending the payment-failed email for a top-up that completed after its failure was queued. Before, a top-up that timed out and then completed through a late verified Paddle webhook still emailed the owners and admins that no credit was added, although the credit was applied. The worker now reads the top-up status on the first delivery and on every retry, abandons the notification and writes `billing_notification_suppressed` when the top-up has completed; failed top-ups still send the email.
- f7743de: Record every due suspension in one call instead of at most 100 billing accounts, so a status poll or a usage report no longer returns a `BLOCKED` organization after its suspension time when more than 100 billing accounts are due.
- 0fc0e05: Billing account renames now read their time after the billing account lock, so a rename that waited for an earlier invitation, member or deletion change stores an audit time and an account update time that follow it. The account update time equals the rename audit event time. A request with the current name still writes nothing.
- aace2d2: `UnlinkOrganization` now reads the clock for the unlink time and its audit event after it holds the billing account lock, instead of at the start of the request. A usage window that starts while the unlink waits for the lock is still attributed to the billing account.
- a56685c: An automatic top-up now counts toward the monthly cap and `month_to_date_usd_micros` in the UTC month in which the worker claims it, not the month in which it was queued. Migration `00006_top_up_cap_time.sql` adds a nullable `top_ups.cap_time`; apply it before the new worker runs. Rows without a cap time keep counting in the month of their `create_time`.
- 554638b: A top-up now records the result of its Paddle charge under its own 10-second deadline that starts after the call returned. Before, the charge call and the outcome write shared one 20-second deadline, so a Paddle timeout left too little time for the billing account lock and the write: the unknown result was lost, a manual caller got a database error instead of the provider-unavailable answer, and an automatic top-up run stopped.
- a56685c: A repeated manual top-up key within 24 hours now returns success after the 1-hour timeout when Paddle had accepted the charge, instead of `failed_precondition`. Migration `00007_top_up_provider_accept_time.sql` adds a nullable `top_ups.provider_accept_time`, set when Paddle accepts the charge; apply it before the new binary runs. A timed-out top-up without that evidence (an unknown result or a row from before the migration) returns `unavailable`, and a rejected or payment-failed top-up still returns `failed_precondition`.
- 036a402: Serialize an attributed usage report with the creation of a link of its organization: the report now takes the organization lock after its billing account lock and holds both until it commits, so a link to another billing account can no longer commit between the report's last attribution read and its insert.
- 9ef6bd9: Ignore an empty organization link, whose unlink time equals its link time, when a usage report is attributed, so an empty link no longer takes a report from the older link that overlapped the window or hides that the report is unattributed.
- 68c3287: Serialize the first link of an organization with its unattributed usage reports through a per-organization advisory lock, so a report that finds a link that committed before the report's last attribution read is charged to that link instead of being stored as unattributed. A report that commits as unattributed first keeps that result even when a first link that waited for it starts before the end of the report window.
- b7b61f2: Compute the total and the rows of `ListUsageSummary` in one statement, so that a usage report committed during the read cannot appear in the rows but not in the total.
- 7f35e30: Reject a `user_id` that contains a NUL character with `invalid_argument` in `UpdateMemberRole`, `RemoveMember`, `TransferOwnership`, `LinkOrganization` and `ListManageableBillingAccounts`. Before, Postgres refused the value and the call failed with `internal` and an `rpc_internal_error` log record.
- 0c0e690: Wait for a verified payment failure before sending a failure email for a manual top-up that timed out.
- 93a2120: Answer `400` with the log reason `body_read_failed` when the server cannot read the body of a Paddle webhook to its end, such as after a broken connection or a truncated body. Only a body over 1 MiB gets `413` with `body_too_large`, as before.
- b20f87e: Apply confirmed subscription cancellations to organization billing standing at the paid period end.
- 47b06de: Record billing account deletion and invitation revocation after the account lock wait and billing closure. Use the same timestamp for the account update and deletion audit event.
- b7bcdc6: Evaluate billing invitation quotas and expiry using the time after the server acquires the invitation locks.
- f11f669: Log successful refunds and pending adjustment reconciliations only after their database transactions commit.
- 967e4fe: Use Read Committed for Accounts transactions so a usage report can see an overlapping billing link that commits while the report waits.
- 0f03b98: Emit organization billing status logs and counters only after the database transaction commits.
- 1d34eab: Give Accounts API at least 60 seconds to stop during deployments and rollbacks so in-flight automatic top-ups can finish and record their outcomes.
- 496a7bf: Log queued automatic top-ups after the usage transaction commits.
- 2d8f0a7: Validate usage summary page positions. Continue after legacy stored meter keys that contain newlines.
- 3e5ed58: Log only the migration versions that a run committed itself when goose loses the run result. A version that a concurrent run commits afterwards is no longer logged for the first run.
- 6e4a9a0: Bound the release of the startup migration advisory lock to 10 seconds, so a stalled database connection no longer blocks startup shutdown. A failed release discards the connection, which frees the lock.
- bf36834: Build Go binaries with Go 1.26.11 to include the latest Go 1.26 standard library security fixes.
- 4b57be6: Store an IPv4 host of each `CORS_ORIGINS` and `WEB_ORIGIN` entry in dotted decimal, as a browser serializes it in the `Origin` header, so `http://127.1:3000` matches `http://127.0.0.1:3000`. A host whose last label is a number but that is not a valid IPv4 address, such as `1.2.3.4.5`, now stops the server at startup.
- 4b57be6: Store an IPv6 host of each `CORS_ORIGINS` and `WEB_ORIGIN` entry in the compressed lower-case form that a browser serializes in the `Origin` header, so `https://[0:0:0:0:0:0:0:1]:443` is stored as `https://[::1]` and matches the preflight from `https://[::1]`. An IPv6 address with a zone, which browsers reject, now stops the server at startup.
- 9dcfe75: Report a Resend client timeout that expires while the client reads the response body as a `network` failure in the `billing_email_failed` log, not as a `provider` failure. The send still reports that Resend may have accepted the email.
- a5ee8da: Allow billing account deletion when Paddle rejects checkout cancellation and then confirms that the checkout is missing.
- 9ac9c60: Return a subscription checkout ID only after Paddle confirms an automatic transaction in `draft`, `ready` or `billed` status. An unconfirmed response gives callers a retryable error and preserves any pending checkout.
- 0ce1d50: Deploy `accounts-api` to the shared VPS behind the Caddy reverse proxy instead of Railway.
- 1124aeb: Describe organization block and suspension emails as recorded billing transitions.
- 5612f9f: Let active requests finish within the shutdown deadline after the public listener fails. Report the original listener error and any drain error at exit.
- 79ed8a7: Expire all credit that is due when the billing worker acquires the account lock. Use the same time for ledger entries and billing status updates.
- a13c105: Expire due credit before recording a Paddle purchase balance and checking the low-balance alert.
- 3e12d54: Expire credit that is already due, with its expiry ledger entry and log, before an account closure forfeits the remaining credit. The reported forfeited amount now excludes due credit.
- d4db0b1: List manageable billing accounts in creation order for new traversals. Existing page tokens that carry only an account ID continue in ID order.
- 861113d: Flush the OTLP log export in parallel with the metrics export at shutdown. A metrics collector that does not answer no longer uses up the shutdown deadline before the queued log records are sent.
- 4714531: Require a Resend email ID before confirming acceptance. Retry billing emails with missing IDs and revoke invitations when acceptance cannot be confirmed. Finalize billing recipients when Resend confirms that the key was used with a different payload.
- fb8c4f6: Ship `THIRD-PARTY-LICENSES.txt`, the license files of every third-party Go module that the server binary links, in `/usr/share/licenses/<service>/` of the container image. The image build fails when a linked module has no license file.
- 211570f: Keep the first recipient failure and the failed recipient count in the billing notification failure record when the final organization-status read fails after an earlier recipient failed.
- 0c00925: Keep refund and chargeback reconciliation moving when an individual purchase fails. Failed purchases stay pending for retry.
- 8abd8f2: Keep a recorded suspension or deadline-triggered standing change when a later recomputation reads a lower clock sample. Genuine recovery still returns the links to allowed.
- a269d16: Keep a manual top-up retry on the original top-up when another request reuses the same idempotency key after the replay window ends while the retry waits for the account lock.
- 5145781: Keep a top-up pending when Paddle answers a charge with a 404 that lacks the `not_found` error code. Only a provider-confirmed missing subscription fails the top-up as `no_subscription`.
- 6df2890: Record billing membership audit timestamps after taking the account lock so a role change, removal or ownership transfer follows the invitation acceptance that let it succeed.
- b367c00: Log a billing account closure only after its deletion transaction commits.
- 6bfcd69: Log each migration that committed before a failed final version read, so the startup log keeps the applied versions. The startup error is unchanged.
- a42e6c4: Log each committed migration once, with its duration, when releasing the migration lock fails after a successful run.
- 8288a99: Trim ASCII whitespace around OTLP log endpoints and use the generic endpoint when the log override contains only ASCII whitespace.
- c05a30f: Keep logging the requests that follow a large request head on a kept-alive connection, such as a `417 Expectation Failed` rejection or a header read timeout.
- 07b97c7: Order the suspension sweep by the uuid of the billing account, so it visits every due account once in a database whose collation sorts digit runs numerically.
- 8c90863: Record Accounts recovery sequences so OwnSand can start a new 72-hour grace period after a missed recovery, including for links upgraded from the prior billing schema.
- 606dbe4: Preserve Paddle cancellations that arrive before a checkout binds its subscription.
- acf07c1: Keep an invitation expired when its delivery failure is confirmed after the expiry, instead of revoking it.
- f4dca9d: Preserve cached Logto signing keys when the issuer sends a key set with missing or null keys.
- 466fc18: Keep pending invitations when Resend acceptance is unconfirmed. Replay the original message once and keep its token valid while the invitation is pending.
- 32a52d8: Suppress subscription renewal failure emails when the billing account already has credit for the same Paddle transaction.
- 66248fd: The automatic top-up worker now claims a pending top-up in a READ COMMITTED transaction. Before, a database default of REPEATABLE READ could leave a claim that waited for the billing account lock on an older snapshot, so it charged a top-up after a committed settings update had disabled it.
- 0c49ed3: Refresh organization billing status when expired credit leaves no usable balance.
- 788e7e9: Logto token and user lookups now accept a response body only when it holds exactly one JSON value within the 1 MiB bound. Trailing non-whitespace data, a body that ends early, and an oversized body now fail with the existing "response is not valid" errors, where before the first value was used and the rest was ignored.
- d51b37b: Reject configured browser origins with forbidden hostname characters during API startup.
- 8b087d1: Reject a Logto Management API token response whose lifetime is not positive or overflows a duration, before the token is cached.
- ea693d2: Stop startup when an `OTEL_RESOURCE_ATTRIBUTES` value contains invalid percent encoding. The startup error names the variable and omits its contents.
- f947944: Reject malformed dotted-decimal IPv4 hosts in listen settings at startup. The error names the setting and quotes the host.
- b4d4a4e: Reject `LOG_LEVEL` values that only match a level name after Unicode case mapping, such as `İNFO` (U+0130 followed by `NFO`), instead of accepting them as `info`. The server now ignores only ASCII letter case when it matches `LOG_LEVEL`, so such a value stops the server at startup.
- 39bc0cb: Reject service and meter identifiers that only match a stable identifier after Unicode case mapping, such as `ownſand` (U+017F) in `USAGE_SERVICE_CLIENTS` or in a stored key. The configuration and the billing parsers now accept only the bytes `a-z`, `0-9` and `_` (and exactly one `.` between the two parts of a meter identifier), so such a value stops the server at startup instead of resolving to `ownsand`.
- f4b7187: Reject a `pool_health_check_period` of zero or less in the database URL at startup with a clear error. Before, the pool panicked in a background goroutine.
- 149a744: Reject Unicode whitespace in decoded hostnames in `CORS_ORIGINS` and in Accounts API's `WEB_ORIGIN`. Correct affected settings before upgrading. Use Punycode for internationalized hostnames.
- 13191c1: Reject Logto JWKS responses larger than 1 MiB instead of truncating them, so an oversized response keeps the cached keys and starts the refresh cooldown.
- c719ad6: Reject configured browser origins with a percent sign in the decoded hostname at startup.
- 716bc24: Reject a `LOGTO_AUDIENCE` that contains Unicode white space at startup instead of using it as the expected token audience. Remove the white space from the setting before starting the server.
- 40a6153: Reject a `LOGTO_M2M_CLIENT_ID` that contains Unicode white space at startup instead of sending it in the Management API token request. Remove the white space from the setting before starting the server.
- b1cd82d: Reject `ADDR` and `LOG_LEVEL` values that contain Unicode white space instead of trimming them, so a value such as a no-break space no longer selects the default or passes validation.
- 7ff6f46: Reject a usage report whose deduction would take the balance below the minimum signed 64-bit micro-USD value with `failed_precondition` and a `UsageReportRejection` detail that names the report index, instead of an internal error. The rejected report leaves no stored report, ledger entry or balance change, and a retry after credit deducts it once.
- ca52353: Release a top-up reservation when the Paddle charge failed to connect and was never sent.
- 640bcdc: Show the organization name in blocked and suspended notices between plain double quotes, without Go escape sequences for quotes, backslashes and control characters.
- 59b3364: Require Paddle confirmation before deleting a billing account with a pending checkout.
- 37f8eab: Restore the credit that a chargeback removed when Paddle decides the dispute for the seller. A `chargeback_reverse` adjustment writes a `CHARGEBACK_REVERSAL` ledger entry, which `LedgerEntryKind` exposes. A reversal event that an instance of the previous release receives during the rollout is recorded as ignored and Paddle does not redeliver it, so check the Paddle webhook log for reversal events in that window.
- e89410f: Resume billing emails after the last recipient the worker started before the delivery deadline. This gives later recipients a chance to receive the email when earlier profile lookups are slow.
- 8e9c447: Resume credit expiry notices after the last recipient started before the delivery deadline so that later recipients can receive their email before the credit expires.
- 18fd304: Report permanent metrics listener errors that occur during Accounts API shutdown.
- 82f74e5: Keep billing account deletion retryable when a Paddle lookup cannot confirm the subscription or checkout after a cancellation rejection.
- 4c4f1fd: Send the payment-failed email only for a failed renewal payment, not for a failed immediate subscription change.
- 6ef9bd4: Send `Vary: Origin` on every response, including responses to requests without an allowed origin, so shared caches no longer reuse a response without CORS headers for an allowed origin.
- eb5f185: Share Logto token validation and signing key refresh across the three APIs. Cached keys remain available while the key set refreshes.
- c66c4a3: Show verified, fully discounted subscription payments in billing invoice history and support invoice links when Paddle provides a PDF.
- 4c4f1fd: Treat a fully discounted renewal that completed as a completed payment, so a later failure of the same transaction queues no payment-failed email and a queued email is abandoned.
- 04e6742: Suppress payment-failure emails for replaced Paddle subscriptions.
- 3146d43: Keep collector response text out of telemetry failure logs. Report export and shutdown failures with a fixed error class on standard output.
- d942c43: Send OTLP logs to the generic collector when its URL has surrounding whitespace and the logs-specific override is malformed.
- 0662b93: Stamp credit mutations (subscription changes and top-up and alert settings) with the time after the billing account lock is held. A mutation that waited behind an earlier one no longer records an earlier time than that change.
- b4e7917: Use google/uuid to generate UUID v7 identifiers. Within a process, new identifiers still sort in generation order.
- 562b0b3: Verify that the Paddle response to a cancellation at the end of the billing period carries an effective date equal to the end of the current billing period.
- 6e62b26: Keep a Paddle top-up outcome unknown when the charge response omits the subscription ID or returns a different ID. A retry with the same key continues to use the recorded outcome.

# Repository Billing Contract

## Scope

This contract defines the currency and monetary precision for every user-facing charge, price, balance and credit in the repository, and the shared billing model that every service uses. Project and domain contracts own their pricing, products and enforcement, but they must follow these rules.

## Currency

- All charges to users use USD. Do not price, charge or keep balances in another currency.
- Displaying an approximate amount in another currency is allowed only as an informational label. The charged and stored amount stays in USD.

## Credit display

- Show Delino prepaid credit in credits, not USD. **1 USD = 1,000 credits**. One credit is 1,000 micro-USD. Show the exact signed value with up to three decimal places and omit trailing fractional zeros. One micro-USD shows as 0.001 credits, including when the balance is negative.
- Use credits for balances, grants, debt, usage prices and costs, ledger entries, top-ups, thresholds and monthly caps in the web apps, CLI text, emails and public guides. Localize the number and unit in the web apps. A credit input must be a multiple of 10 credits (one USD cent). Convert it to micro-USD before sending it to the API.
- Show actual payments in USD, including subscription prices, the pre-tax payment for a top-up, payment confirmations, taxes and invoices. This is a display and input convention, not a new currency. Storage, API fields, CLI JSON and calculations stay in micro-USD. Self-hosted Gateway provider costs and local budgets are not Delino credits.

## Precision

- The smallest monetary unit is 0.000001 USD (one micro-USD). Store and compute all prices, usage costs, credit amounts and balances with this precision.
- Represent amounts as signed 64-bit integers that count micro-USD (1 USD = 1,000,000 micro-USD). Never use binary floating-point types (`float`, `double`, JavaScript `number` arithmetic) for monetary values.
- Name integer amount fields and columns with a `_usd_micros` suffix, for example `balance_usd_micros` or `unit_price_usd_micros`. The existing Gateway v1 `HybridUsage.micro_usd` field keeps its name for compatibility. It stores signed 64-bit micro-USD.
- In TypeScript, handle amounts as `bigint`, which is the default protobuf-es mapping for `int64`. In Go, use `int64`. In SQL, use a 64-bit integer column such as `BIGINT`.
- Payment providers can charge at a coarser precision, such as USD cents. Convert at the payment boundary only. Document the conversion in the owning domain contract and apply its documented rounding direction when rounding is required. Preserve exact conversions.
- If a calculation such as per-unit usage pricing produces a fractional micro-USD amount, round when a whole micro-USD result is required. Use the rounding direction documented in the owning domain contract. Do not round implicitly. Use the resulting whole micro-USD amount when storing or reporting usage.
- You may round amounts for display. Never store rounded display values or use them in further calculations.

## Billing ownership

Every Delino-hosted service uses [Delino Accounts](project-accounts.md) for billing. [Self-hosted Gateway](project-delino-gateway.md) operators track provider costs and local budgets separately. These records do not charge a Delino account.

- Delino Accounts owns payment methods, billing contacts, the payment-provider integration, balances, credits, charges and invoices. It is the only component that calls a payment provider.
- Other services must not integrate a payment provider directly, store payment methods or keep their own balances or credits.
- Other services report billable usage or charges to the Delino Accounts API at `https://accounts.api.delino.io`. Each service owns the pricing of its own products and documents it in its domain contract. Record each consuming service in the [API server contract](servers-accounts-api-foundation.md) before it calls the API.
- User-facing billing management lives in the Delino Accounts web app at `https://accounts.delino.io`. Other services link to it. They must not build their own payment or invoice pages.

## Shared billing accounts and prepaid credits

The [Delino Accounts API server contract](servers-accounts-api-foundation.md) and [protos contract](protos-accounts-api-contract.md) own the details. Billing accounts, prepaid credits, the Paddle integration, the billing emails, usage reports, organization links and billing statuses are implemented in `accounts-api`.

- Billing accounts: Delino Accounts keeps shared billing accounts with the roles `owner`, `admin` and `viewer`. Any Logto user can create one. One billing account can pay for organizations of several services. Each organization of a service links to at most one billing account. The organization owner links the organization in Delino Accounts.
- Prepaid credits: services charge from prepaid credits in the billing account, never by a direct payment per charge. Usage is deducted also when the balance goes below zero, down to exactly -2^63 micro-USD; a negative balance is debt. A usage report whose exact result would be below that floor is rejected atomically with `failed_precondition` and retried later by the sender, as the [protos contract](protos-accounts-api-contract.md#usage-reports) describes.
- Payment provider (recorded decision): [Paddle](https://www.paddle.com/) is the payment provider and merchant of record. Charges are tax-exclusive: Paddle adds the tax on top, and the balance receives the full purchased amount. Paddle amounts are whole USD cents; Delino Accounts converts them to micro-USD by multiplying by 10,000, only at the payment boundary, which is exact and needs no rounding.
- Credits come from a required $10/month subscription (up to 10,000 credits per payment, capped at the positive tax-exclusive amount paid after discounts), manual top-ups of 25,000 to 10,000,000 credits and optional automatic top-ups. New billing accounts are limited to 100,000 credits per top-up and 200,000 credits in combined manual and automatic top-ups per UTC calendar month until 14 days after their first recorded paid credit grant with no open dispute or unreversed chargeback. Credit is added only by verified and deduplicated Paddle webhooks. Credit grants expire 12 months after purchase and are consumed first-expiring first (FIFO); a new grant pays off debt first. Credits are non-refundable except by a manual refund in the Paddle dashboard. When a dispute is decided for the seller, the credit that the chargeback removed is restored, at most what the purchase's chargebacks and refunds removed and not yet restored.
- Usage reports: a service reports each usage aggregate with the amount that it computed from its own prices, with its documented rounding, and with the idempotency key (service, organization, meter, window start). A repeated key deducts nothing again. Services call the usage-report API with a Logto machine-to-machine access token and the scope `accounts:report-usage`, according to the [authentication contract](repository-auth-contract.md#service-to-service-calls).
- Billing status: Delino Accounts returns the status `ALLOWED`, `BLOCKED` or `SUSPENDED` of each linked organization. Each service documents in its own contract how it enforces these statuses and how it treats organizations without a link.
- Retention: usage records, the ledger, credit grants and billing audit events are kept for 7 years. Deleting a billing account or an organization keeps these records.
- Consuming services: [OwnSand](project-ownsand.md#billing), SandRun, SandFlow and Gateway Cloud.

## References

- [Repository defaults](repository-defaults.md)
- [Delino Accounts project index](project-accounts.md)
- [Delino Accounts API server contract](servers-accounts-api-foundation.md)
- [Delino Accounts protos contract](protos-accounts-api-contract.md)

## Shared product billing

The organization owner links OwnSand, SandRun, SandFlow and Gateway Cloud to one billing account in Delino Accounts. Keep existing links and usage history. Linking again adds missing services. If another account pays for any service, reject the entire request. A billing owner or admin can unlink all services paid by that account for the selected organization, even after losing organization access. The user must manage the billing account to link it. Unlink before transferring or deleting a team. The shared directory identifies organizations by UUID. Legacy installations outside the shared directory retain their previous pricing.

## Usage delivery

For SandRun, SandFlow and Gateway Cloud, grant each machine client `accounts:report-usage` and set its service mapping in Accounts before deployment. Keep service credentials in Infisical. New paid work requires a linked account with status `ALLOWED`. Treat missing links, blocked and suspended accounts and status lookup failures as unavailable for new paid work. Keep reads, cleanup and account recovery available.

Each service stores a counter and the exact amount in its database per organization, meter and aligned five-minute UTC window. A first report attempt freezes the window. Workers claim closed windows with row locks and send one report per call outside the transaction. Failed attempts and missing or mismatched acknowledgements retry after 30 seconds with exponential backoff capped at 16 minutes. A matching duplicate is a successful delivery. Log unattributed usage. Accounts keeps the ledger and the authoritative usage history.

-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Polar replaces Paddle as the payment provider. Owning contract:
-- docs/servers-accounts-api-foundation.md (Payments and credits, Polar
-- webhook, Storage).
--
-- The tables and columns with the prefix `paddle_` keep their names, because
-- the previous release runs next to the new one during a deployment. They hold
-- the IDs of the payment provider: Polar IDs from this migration on, and Paddle
-- IDs in older rows. `paddle_checkouts.paddle_transaction_id` and
-- `subscriptions.checkout_transaction_id` hold Polar checkout IDs.

-- +goose Up

-- The Polar order that charges a top-up. The server records it before the
-- charge, so it can look up a charge whose answer was lost.
ALTER TABLE top_ups ADD COLUMN provider_order_id text;

-- The disputes of paid orders. New charges of a billing account stop while a
-- dispute is open. Polar does not order its deliveries, so a decided dispute
-- never opens again.
CREATE TABLE payment_disputes (
    dispute_id text PRIMARY KEY,
    order_id text NOT NULL,
    open boolean NOT NULL,
    update_time timestamptz NOT NULL
);

CREATE INDEX payment_disputes_open ON payment_disputes (order_id) WHERE open;

-- End the Paddle subscriptions and checkouts. The new release cannot charge,
-- cancel or renew them, and an active row would block a Polar subscription.
-- Only Paddle sandbox subscriptions exist, because no deployment used the
-- Paddle production environment. Paddle IDs start with `sub_` and `txn_`;
-- Polar IDs are UUIDs, so the statements never match a Polar row. The credit
-- and the ledger stay unchanged.
UPDATE top_ups SET status = 'failed', failure_reason = 'no_subscription', update_time = now()
    WHERE status IN ('pending', 'charging', 'charged', 'unknown') AND paddle_subscription_id LIKE 'sub\_%';

UPDATE subscriptions
    SET status = 'canceled', cancel_at_period_end = false, current_period_end = NULL,
        checkout_transaction_id = NULL, paddle_customer_id = NULL, update_time = now()
    WHERE paddle_subscription_id LIKE 'sub\_%' OR checkout_transaction_id LIKE 'txn\_%';

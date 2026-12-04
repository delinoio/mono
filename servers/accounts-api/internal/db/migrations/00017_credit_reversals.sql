-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Credit restoration after Paddle decides a chargeback for the seller (a
-- `chargeback_reverse` adjustment). Owning contract:
-- docs/servers-accounts-api-foundation.md (Payments and credits, Paddle
-- webhook, Storage). The change adds a table, a ledger kind and a pending
-- action, so the previous release keeps working while the new one starts.

-- +goose Up

-- One row per applied reversal, so a Paddle adjustment restores credit once.
-- amount_usd_micros is the restored amount after the cap of the credit that
-- the purchase's refunds and chargebacks removed and not yet restored; it is
-- zero when nothing was left to restore.
CREATE TABLE credit_reversals (
    paddle_adjustment_id text PRIMARY KEY,
    credit_grant_id uuid NOT NULL REFERENCES credit_grants (credit_grant_id),
    amount_usd_micros bigint NOT NULL CHECK (amount_usd_micros >= 0),
    ledger_entry_id uuid REFERENCES ledger_entries (ledger_entry_id),
    create_time timestamptz NOT NULL
);

-- CHARGEBACK_REVERSAL is a credit entry with a positive amount.
ALTER TABLE ledger_entries DROP CONSTRAINT ledger_entries_kind_check;
ALTER TABLE ledger_entries ADD CONSTRAINT ledger_entries_kind_check CHECK (kind IN
    ('subscription_credit', 'manual_top_up', 'auto_top_up', 'usage', 'expiry', 'refund', 'chargeback_reversal'));
ALTER TABLE ledger_entries DROP CONSTRAINT ledger_entries_check;
ALTER TABLE ledger_entries ADD CONSTRAINT ledger_entries_check CHECK (CASE
    WHEN kind IN ('subscription_credit', 'manual_top_up', 'auto_top_up', 'chargeback_reversal')
    THEN amount_usd_micros > 0 ELSE amount_usd_micros <= 0 END);

-- Pending reversals wait for the grant of their purchase and for a refund or
-- chargeback to restore.
ALTER TABLE pending_credit_adjustments DROP CONSTRAINT pending_credit_adjustments_action_check;
ALTER TABLE pending_credit_adjustments ADD CONSTRAINT pending_credit_adjustments_action_check
    CHECK (action IN ('refund', 'chargeback', 'chargeback_reverse'));

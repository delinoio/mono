-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Pending chargeback reversals move out of pending_credit_adjustments into a
-- table of their own. Owning contract: docs/servers-accounts-api-foundation.md
-- (Payments and credits, Paddle webhook, Storage).
--
-- Why: migration 00017 let a `chargeback_reverse` row wait in
-- pending_credit_adjustments, the table that the release before 00017 drains
-- with an unfiltered SELECT. That release applies every row as a debit
-- (refund or chargeback) and deletes it, so a rollback or a rollout overlap
-- would debit the account for a reversal that must restore credit, and would
-- delete the reversal. The release before 00017 has no knowledge of the new
-- table, so it can neither debit nor delete a row here.
--
-- Compatibility: the change is additive and moves rows. The release that
-- writes `chargeback_reverse` rows to pending_credit_adjustments (the 00017
-- release) keeps working and the current release still reads and drains those
-- rows. The `pending_credit_adjustments_action_check` constraint keeps the
-- `chargeback_reverse` value on purpose: tightening it before no 00017
-- release can run would make that release fail its INSERT. A later migration
-- may remove the value once the rollout note in the owning contract allows it.

-- +goose Up

-- One row per approved reversal that cannot apply yet: its purchase has no
-- credit grant, or its grant has no refunded credit to restore. The grant-
-- creating webhook, the payment event that finds the grant and the worker task
-- `reconcile_pending_adjustments` apply the row through credit_reversals and
-- delete it in the same transaction. amount_usd_micros is the magnitude of the
-- tax-exclusive subtotal; the cap of the grant applies when the row is applied.
CREATE TABLE pending_credit_reversals (
    paddle_adjustment_id text PRIMARY KEY,
    paddle_transaction_id text NOT NULL,
    amount_usd_micros bigint NOT NULL CHECK (amount_usd_micros >= 0),
    create_time timestamptz NOT NULL
);

CREATE INDEX pending_credit_reversals_by_transaction
    ON pending_credit_reversals (paddle_transaction_id, create_time, paddle_adjustment_id);

-- Move the reversals that the 00017 release stored. A row whose adjustment ID
-- the new table already has (a redelivery) is only deleted from the old table.
INSERT INTO pending_credit_reversals (paddle_adjustment_id, paddle_transaction_id, amount_usd_micros, create_time)
SELECT paddle_adjustment_id, paddle_transaction_id, amount_usd_micros, create_time
FROM pending_credit_adjustments
WHERE action = 'chargeback_reverse'
ON CONFLICT (paddle_adjustment_id) DO NOTHING;

DELETE FROM pending_credit_adjustments WHERE action = 'chargeback_reverse';

-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Owning contract: docs/servers-accounts-api-foundation.md (Payments and credits, Storage).

-- +goose Up

-- The provider state can precede the purchase or its original refund event.
CREATE TABLE polar_refund_states (
    refund_id text PRIMARY KEY,
    order_id text NOT NULL,
    provider_update_time timestamptz NOT NULL,
    succeeded boolean NOT NULL
);

-- An older process can try to debit a stale successful event after a new
-- process records the refund's failure. Reject the insertion so its debit
-- and event record roll back together and delivery can retry on the new code.
-- This guard can be removed when all deployment and rollback targets check
-- the recorded provider state before applying refunds.
-- +goose StatementBegin
CREATE FUNCTION require_current_polar_refund() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM polar_refund_states WHERE refund_id = NEW.paddle_adjustment_id AND NOT succeeded) THEN
        RAISE EXCEPTION 'refund previously became unsuccessful' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER require_current_polar_refund BEFORE INSERT ON credit_refunds
    FOR EACH ROW WHEN (NEW.action = 'refund') EXECUTE FUNCTION require_current_polar_refund();

ALTER TABLE ledger_entries DROP CONSTRAINT ledger_entries_kind_check;
ALTER TABLE ledger_entries ADD CONSTRAINT ledger_entries_kind_check CHECK (kind IN
    ('subscription_credit', 'manual_top_up', 'auto_top_up', 'usage', 'expiry', 'refund', 'chargeback_reversal', 'refund_reversal'));
ALTER TABLE ledger_entries DROP CONSTRAINT ledger_entries_check;
ALTER TABLE ledger_entries ADD CONSTRAINT ledger_entries_check CHECK (CASE
    WHEN kind IN ('subscription_credit', 'manual_top_up', 'auto_top_up', 'chargeback_reversal', 'refund_reversal')
    THEN amount_usd_micros > 0 ELSE amount_usd_micros <= 0 END);

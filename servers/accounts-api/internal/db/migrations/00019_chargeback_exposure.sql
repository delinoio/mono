-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Chargeback accounting that does not depend on the delivery order of the
-- adjustments of a purchase. Owning contract:
-- docs/servers-accounts-api-foundation.md (Payments and credits, Paddle
-- webhook, Storage). The change adds nullable columns and indexes only, so
-- the previous release keeps working while the new one starts: it writes
-- rows without the new values, and the new release reads a missing value as
-- the behavior that the previous release had.

-- +goose Up

-- action is the adjustment action that the row applied: `refund` or
-- `chargeback`. A chargeback reversal restores only credit that chargebacks
-- removed, so an unrelated refund of the purchase is not restored by it. A
-- row without an action (written before this migration, or by the previous
-- release) counts as a chargeback, which is the cap that the reversal used
-- before: all removed credit.
--
-- requested_usd_micros is the amount that the adjustment asked for before the
-- cap of the credit that the purchase had not lost yet. amount_usd_micros is
-- what the cap allowed, and grows when a chargeback reversal frees credit
-- that an earlier chargeback could not remove (the shortfall of the
-- chargeback). A row without a requested amount has no shortfall.
ALTER TABLE credit_refunds
    ADD COLUMN action text CHECK (action IN ('refund', 'chargeback')),
    ADD COLUMN requested_usd_micros bigint CHECK (requested_usd_micros >= 0);

-- consumed_usd_micros is the part of the reversal amount that reduced the
-- chargeback exposure of the purchase: the credit that the reversal restored
-- and the shortfall of chargebacks that it cancelled. amount_usd_micros stays
-- the restored credit. A row without a consumed amount consumed what it
-- restored.
ALTER TABLE credit_reversals
    ADD COLUMN consumed_usd_micros bigint CHECK (consumed_usd_micros >= 0);

-- The chargeback accounting of a grant reads all of its adjustment rows.
CREATE INDEX credit_refunds_by_grant ON credit_refunds (credit_grant_id);
CREATE INDEX credit_reversals_by_grant ON credit_reversals (credit_grant_id);

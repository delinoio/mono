-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- create_uncertain is set once a CreateSandbox call of the runner ended
-- without an answer that proves the idempotency key created nothing, so an
-- earlier call may have committed a sandbox. The billing columns record the
-- typed billing rejections of the call: the driver sends no CreateSandbox
-- before create_billing_retry_after, so a blocked organization is not
-- replayed on every poll.
--
-- A runner that exists now predates call tracking, so an earlier call may
-- have committed a sandbox: it starts uncertain. The default changes after
-- the column exists, which keeps those rows uncertain without an UPDATE that
-- would stamp every runner for the watch streams.
ALTER TABLE runners
    ADD COLUMN create_uncertain boolean NOT NULL DEFAULT true,
    ADD COLUMN create_billing_failures smallint NOT NULL DEFAULT 0,
    ADD COLUMN create_billing_retry_after timestamptz;

ALTER TABLE runners ALTER COLUMN create_uncertain SET DEFAULT false;

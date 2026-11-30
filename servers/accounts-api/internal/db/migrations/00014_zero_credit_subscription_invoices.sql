-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

CREATE TABLE zero_credit_subscription_invoices (
    invoice_id uuid PRIMARY KEY,
    billing_account_id uuid NOT NULL REFERENCES billing_accounts (billing_account_id),
    paddle_transaction_id text NOT NULL UNIQUE,
    create_time timestamptz NOT NULL
);

CREATE INDEX zero_credit_subscription_invoices_by_account
    ON zero_credit_subscription_invoices (billing_account_id, create_time DESC, invoice_id DESC);

-- Keep the existing grant date and pagination key when a transaction has a grant.
CREATE VIEW billing_invoices AS
SELECT credit_grant_id AS invoice_id, billing_account_id, paddle_transaction_id,
       source AS kind, original_usd_micros AS amount_usd_micros, create_time
FROM credit_grants
UNION ALL
SELECT invoice_id, billing_account_id, paddle_transaction_id,
       'subscription_credit'::text, 0::bigint, create_time
FROM zero_credit_subscription_invoices AS zero_credit
WHERE NOT EXISTS (
    SELECT 1 FROM credit_grants AS credit
    WHERE credit.paddle_transaction_id = zero_credit.paddle_transaction_id
);

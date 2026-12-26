-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
-- A delayed delegated request must not recreate work after cancellation.
CREATE TABLE delegated_cancellations (
    organization_id uuid NOT NULL,
    owner_user_id text NOT NULL,
    delegate_client_id text NOT NULL,
    client_request_id uuid NOT NULL,
    PRIMARY KEY (organization_id, owner_user_id, delegate_client_id, client_request_id)
);

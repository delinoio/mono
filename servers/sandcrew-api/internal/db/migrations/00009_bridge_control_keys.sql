-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
CREATE TABLE bridge_control_keys (
    exec_id uuid PRIMARY KEY,
    session_id uuid NOT NULL UNIQUE REFERENCES sessions ON DELETE CASCADE,
    key_id text NOT NULL,
    ciphertext bytea NOT NULL
);

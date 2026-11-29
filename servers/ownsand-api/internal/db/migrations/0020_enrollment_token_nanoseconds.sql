-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

ALTER TABLE enrollment_tokens
    ADD COLUMN create_time_ns_remainder smallint NOT NULL DEFAULT 0 CHECK (create_time_ns_remainder BETWEEN 0 AND 999),
    ADD COLUMN expire_time_ns_remainder smallint NOT NULL DEFAULT 0 CHECK (expire_time_ns_remainder BETWEEN 0 AND 999);

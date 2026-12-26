-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- The signed release sequence is an unsigned 64-bit integer. The single
-- row serializes the first import as well as later refreshes. Sequence zero
-- means that the worker has not yet accepted a signed manifest.

-- +goose Up
CREATE TABLE agent_release_checkpoint (
    singleton boolean PRIMARY KEY CHECK (singleton),
    sequence numeric(20, 0) NOT NULL CHECK (sequence BETWEEN 0 AND 18446744073709551615),
    digest bytea,
    CHECK ((sequence = 0 AND digest IS NULL)
        OR (sequence > 0 AND digest IS NOT NULL AND octet_length(digest) = 32))
);
INSERT INTO agent_release_checkpoint (singleton, sequence) VALUES (true, 0);

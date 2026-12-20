-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- operator_message_uncertain_time records when SandRun sent the operator
-- message of a claim (Devin) and could not tell whether the vendor delivered
-- it: the call timed out, dropped its reply or ended in an unresolved
-- redirect. A release that fails after such a message keeps the claim held
-- and retries, and the retry skips the message when this column is set, so the
-- session gets at most one message. It stays separate from
-- operator_message_time, which only a confirmed message sets. NULL means that
-- SandRun made no uncertain attempt. Existing claims start with NULL.
ALTER TABLE agent_claims ADD COLUMN operator_message_uncertain_time timestamptz;

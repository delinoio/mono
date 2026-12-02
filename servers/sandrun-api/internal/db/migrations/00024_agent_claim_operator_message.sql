-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- operator_message_time records when the vendor confirmed the operator message
-- that SandRun shows in a session that it gave up before a worker took it
-- (Devin). A release that fails after the message keeps the claim held and
-- retries, and the retry skips the message when this column is set, so the
-- session gets one message. NULL means that SandRun sent none, or that the
-- vendor did not confirm it. Existing claims start with NULL.
ALTER TABLE agent_claims ADD COLUMN operator_message_time timestamptz;

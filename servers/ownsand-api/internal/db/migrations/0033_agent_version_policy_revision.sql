-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Give each agent version policy an ordering token.
--
-- A save response can reach a client after a newer read of the same policy.
-- update_time cannot order the two, because a write after a backward clock
-- step keeps the stored time. The policy writer increments revision in the
-- same statement that changes the policy, and AgentVersionPolicy.revision
-- returns the value on every read and on every save response.
--
-- A policy that exists already starts at revision 0. The column can be dropped
-- together with AgentVersionPolicy.revision.

-- +goose Up
ALTER TABLE agent_version_policies ADD COLUMN revision bigint NOT NULL DEFAULT 0;

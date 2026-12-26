// SPDX-License-Identifier: Apache-2.0

/**
 * The management actions that the console offers. The Gateway Cloud API
 * (`managedAction` in oss-servers/gateway/managed.go) rejects every action
 * outside its own list. That list is longer: the console does not offer the
 * configuration, monitoring, audit and service token actions yet. Before you
 * add one, check that its page works with the limits of the hosted API.
 */
export const HOSTED_ACTIONS: ReadonlySet<string> = new Set([
  "identity.list",
  "team.create",
  "workspace.create",
  "provider.list",
  "provider.set",
  "provider.delete",
  "credential.list",
  "credential.set",
  "credential.revoke",
  "account.usage",
  "account.connect",
  "pool.list",
  "pool.set",
  "pool.delete",
  "alias.list",
  "alias.set",
  "alias.delete",
  "policy.get",
  "policy.set",
  "cache.invalidate",
  "key.list",
  "key.issue",
  "key.rotate",
  "key.revoke",
  "key.derive",
  "key.update",
  "catalog.search",
  "model.list",
  "model.status",
  "model.set",
  "model.sync",
  "model.compare",
  "model.retirements",
  "model.review",
  "model.resolve",
  "usage.get",
  "usage.list",
  "usage.reconcile",
  "request.list",
  "request.get",
  "estimate",
  "simulate",
  "playground",
  "shadow.compare",
]);

// SPDX-License-Identifier: Apache-2.0
import type { Values } from "./operations";

/**
 * The routes of an alias in priority-tier order. A weighted tier keeps listed
 * order for display because its candidates are sampled in a request-specific
 * order by the gateway.
 */
export function attemptOrder<T extends Values>(routes: T[]): T[] {
  return [...routes].sort(
    (a, b) =>
      Number(a.Priority ?? 0) - Number(b.Priority ?? 0) ||
      Number(a.KeyPriority ?? 0) - Number(b.KeyPriority ?? 0),
  );
}

/** The effective sampling weight, or null when the route is not weighted. */
export function candidateWeight<T extends Values>(
  route: T,
  routes: T[],
): number | null {
  const priority = Number(route.Priority ?? 0);
  const keyPriority = Number(route.KeyPriority ?? 0);
  const weightedTier = routes.some(
    (candidate) =>
      Number(candidate.Priority ?? 0) === priority &&
      Number(candidate.KeyPriority ?? 0) === keyPriority &&
      Number(candidate.Weight) > 0,
  );
  if (!weightedTier) return null;
  return Number(route.Weight) > 0 ? Number(route.Weight) : 1;
}

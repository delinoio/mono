// SPDX-License-Identifier: Apache-2.0
import type { Values } from "./operations";

/**
 * The routes of an alias in the order the gateway tries them: by `Priority`,
 * then `KeyPriority`, then listed order. A weight makes the order random for
 * each request, so an alias with a weight keeps its listed order.
 */
export function attemptOrder<T extends Values>(routes: T[]): T[] {
  if (routes.some((route) => Number(route.Weight) > 0)) return routes;
  return [...routes].sort(
    (a, b) =>
      Number(a.Priority ?? 0) - Number(b.Priority ?? 0) ||
      Number(a.KeyPriority ?? 0) - Number(b.KeyPriority ?? 0),
  );
}

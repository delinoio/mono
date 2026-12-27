// SPDX-License-Identifier: Apache-2.0
import type { ConsoleName } from "./issuer.ts";

export async function runSuites(
  apps: readonly ConsoleName[],
  suite: (app: ConsoleName) => Promise<void>,
) {
  // Each suite disposes its own services and database before it settles.
  // A failed suite must not cut short another suite's tests or cleanup.
  const results = await Promise.allSettled(apps.map(suite));
  const failures = results.flatMap((result, index) =>
    result.status === "rejected"
      ? [new Error(`${apps[index]} API suite failed`, { cause: result.reason })]
      : [],
  );
  if (failures.length) throw new AggregateError(failures, "API suites failed");
}

// SPDX-License-Identifier: Apache-2.0
import type { ConsoleName } from "./issuer.ts";

export async function runSuites(
  apps: readonly ConsoleName[],
  suite: (app: ConsoleName, waitForPorts: () => Promise<void>) => Promise<void>,
) {
  // Finish binding fixtures and reserving suite ports before closing any
  // reservation. Until the child binds, the kernel can reassign that port.
  const setup = apps.map(() => Promise.withResolvers<void>());
  const ready = Promise.all(setup.map(({ promise }) => promise));
  const results = await Promise.allSettled(
    apps.map(async (app, index) => {
      const { resolve } = setup[index]!;
      try {
        await suite(app, async () => {
          resolve();
          await ready;
        });
      } finally {
        // Failed setup must also let the other suites start their tests.
        resolve();
      }
    }),
  );
  // Each suite disposes its own services and database before it settles.
  const failures = results.flatMap((result, index) =>
    result.status === "rejected"
      ? [new Error(`${apps[index]} API suite failed`, { cause: result.reason })]
      : [],
  );
  if (failures.length) throw new AggregateError(failures, "API suites failed");
}

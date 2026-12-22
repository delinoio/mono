// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { awaitFirstPull } from "./first-pull.ts";
import { VirtualClock } from "./virtual-clock.ts";

const never = new Promise<never>(() => {});

describe("awaitFirstPull", () => {
  test("reports the original error of a write that fails before the pull", async () => {
    const sentinel = new Error("sentinel write failure");
    await expect(
      awaitFirstPull(new VirtualClock(), never, Promise.resolve(sentinel)),
    ).rejects.toBe(sentinel);
  });

  test("fails for a write that resolves before the pull", async () => {
    await expect(
      awaitFirstPull(new VirtualClock(), never, Promise.resolve("resolved")),
    ).rejects.toThrow("resolved before its first pull");
  });

  test("fails for a write that never pulls", async () => {
    await expect(
      awaitFirstPull(new VirtualClock(), never, never),
    ).rejects.toThrow("no timer is pending");
  });

  test("returns once the source is pulled and the write is pending", async () => {
    await awaitFirstPull(new VirtualClock(), Promise.resolve(), never);
  });
});

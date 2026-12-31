// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { compareTimestamps } from "./compare-timestamps.ts";

describe("compareTimestamps", () => {
  test("orders by seconds and then nanoseconds", () => {
    const base = { seconds: 10n, nanos: 0 };
    expect(
      compareTimestamps({ ...base, nanos: 1 }, { ...base, nanos: 2 }),
    ).toBeLessThan(0);
    expect(
      compareTimestamps({ ...base, nanos: 2 }, { ...base, nanos: 1 }),
    ).toBeGreaterThan(0);
    expect(
      compareTimestamps(
        { seconds: 12n, nanos: 0 },
        { seconds: 10n, nanos: 999 },
      ),
    ).toBeGreaterThan(0);
    expect(compareTimestamps(base, { ...base })).toBe(0);
  });

  test("treats a missing timestamp as the epoch", () => {
    expect(
      compareTimestamps(undefined, { seconds: 1n, nanos: 0 }),
    ).toBeLessThan(0);
    expect(
      compareTimestamps({ seconds: 1n, nanos: 0 }, undefined),
    ).toBeGreaterThan(0);
    expect(compareTimestamps(undefined, undefined)).toBe(0);
    expect(
      compareTimestamps({ seconds: 0n, nanos: 1 }, undefined),
    ).toBeGreaterThan(0);
  });
});

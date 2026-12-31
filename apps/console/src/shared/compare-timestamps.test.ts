// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { describe, expect, test } from "@rstest/core";
import { compareTimestamps } from "./compare-timestamps.ts";

const at = (seconds: bigint, nanos: number) =>
  create(TimestampSchema, { seconds, nanos });

describe("compareTimestamps", () => {
  test("orders by seconds and then nanoseconds", () => {
    expect(compareTimestamps(at(10n, 1), at(10n, 2))).toBeLessThan(0);
    expect(compareTimestamps(at(10n, 2), at(10n, 1))).toBeGreaterThan(0);
    expect(compareTimestamps(at(12n, 0), at(10n, 999))).toBeGreaterThan(0);
    expect(compareTimestamps(at(10n, 0), at(10n, 0))).toBe(0);
  });

  test("treats a missing timestamp as the epoch", () => {
    expect(compareTimestamps(undefined, at(1n, 0))).toBeLessThan(0);
    expect(compareTimestamps(at(1n, 0), undefined)).toBeGreaterThan(0);
    expect(compareTimestamps(undefined, undefined)).toBe(0);
    expect(compareTimestamps(at(0n, 1), undefined)).toBeGreaterThan(0);
  });
});

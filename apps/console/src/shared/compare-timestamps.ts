// SPDX-License-Identifier: Apache-2.0
import type { Timestamp } from "@bufbuild/protobuf/wkt";

/** Compares timestamps at nanosecond precision, treating a missing time as the epoch. */
export function compareTimestamps(
  a: Timestamp | undefined,
  b: Timestamp | undefined,
): number {
  return (
    Number((a?.seconds ?? 0n) - (b?.seconds ?? 0n)) ||
    (a?.nanos ?? 0) - (b?.nanos ?? 0)
  );
}

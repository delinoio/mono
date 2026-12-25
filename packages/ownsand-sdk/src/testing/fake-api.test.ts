// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { Code, ConnectError } from "@connectrpc/connect";
import { ErrorDetailSchema } from "@delino/ownsand-protos/v1/common_pb";
import { retryAfterMs } from "../errors.ts";

describe("FakeApi unary errors", () => {
  test("rounds a retry delay to the nearest millisecond", () => {
    const error = new ConnectError("retry", Code.ResourceExhausted, undefined, [
      {
        desc: ErrorDetailSchema,
        value: { retryAfter: { seconds: 1n, nanos: 999_600_000 } },
      },
    ]);
    expect(retryAfterMs(error)).toBe(2000);
    expect(retryAfterMs(new ConnectError("no delay"))).toBe(0);
  });
});

// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { isTerminalError } from "./errors.ts";

describe("isTerminalError", () => {
  test("a not_found, permission_denied or unauthenticated error is terminal", () => {
    for (const code of [
      Code.NotFound,
      Code.PermissionDenied,
      Code.Unauthenticated,
    ]) {
      expect(isTerminalError(new ConnectError("x", code))).toBe(true);
    }
  });

  test("a transient or non-RPC error is not terminal", () => {
    for (const code of [
      Code.Unavailable,
      Code.Internal,
      Code.DeadlineExceeded,
      Code.ResourceExhausted,
    ]) {
      expect(isTerminalError(new ConnectError("x", code))).toBe(false);
    }
    expect(isTerminalError(new TypeError("Failed to fetch"))).toBe(false);
    expect(isTerminalError(null)).toBe(false);
  });
});

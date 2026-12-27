// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { expect, test } from "@rstest/core";
import { blocksProduct } from "./access.ts";
import { sandflowResource } from "./config.ts";

test("keeps a lost SandFlow delivery mounted but hides it on a failed access check", () => {
  expect(
    blocksProduct(
      sandflowResource,
      new ConnectError("response lost", Code.Unavailable),
    ),
  ).toBe(false);
  expect(
    blocksProduct(
      sandflowResource,
      new ConnectError("organization directory unavailable", Code.Unavailable),
    ),
  ).toBe(true);
  expect(
    blocksProduct(
      sandflowResource,
      new ConnectError("denied", Code.PermissionDenied),
    ),
  ).toBe(true);
});

// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { expect, test } from "@rstest/core";
import { blocksProduct } from "./access.ts";
import { gatewayResource, sandflowResource } from "./config.ts";

test("keeps a lost SandFlow delivery mounted but hides it on a failed access check", () => {
  const startRun = "delino.sandflow.v1.WorkflowService/StartRun";
  expect(
    blocksProduct(
      sandflowResource,
      startRun,
      new ConnectError("response lost", Code.Unavailable),
    ),
  ).toBe(false);
  expect(
    blocksProduct(
      sandflowResource,
      startRun,
      new ConnectError("organization directory unavailable", Code.Unavailable),
    ),
  ).toBe(true);
  expect(
    blocksProduct(
      sandflowResource,
      startRun,
      new ConnectError("denied", Code.PermissionDenied),
    ),
  ).toBe(true);
});

test("preserves a Gateway policy draft on an unavailable publication and hides it on a failed access check", () => {
  const publish = "delino.gateway.v1.CloudService/PublishPolicy";
  const unavailable = new ConnectError(
    "installation state unavailable",
    Code.Unavailable,
  );
  expect(blocksProduct(gatewayResource, publish, unavailable)).toBe(false);
  expect(
    blocksProduct(
      gatewayResource,
      publish,
      new ConnectError("organization directory unavailable", Code.Unavailable),
    ),
  ).toBe(true);
  expect(
    blocksProduct(
      gatewayResource,
      publish,
      new ConnectError(
        "Gateway organization access required",
        Code.PermissionDenied,
      ),
    ),
  ).toBe(true);
  expect(
    blocksProduct(
      gatewayResource,
      "delino.gateway.v1.CloudService/ListInstallations",
      unavailable,
    ),
  ).toBe(true);
});

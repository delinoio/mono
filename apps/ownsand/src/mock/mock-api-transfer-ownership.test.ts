// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;
const ADMIN = "user-admin-jun";

async function errorOf(call: Promise<unknown>) {
  const error = await call.then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(error).toBeInstanceOf(ConnectError);
  return error as ConnectError;
}

describe("mock ownership transfer to the caller", () => {
  test("still authorizes the owner first", async () => {
    const transport = createMockTransport({ userId: ADMIN });
    const error = await errorOf(
      createClient(OrganizationService, transport).transferOwnership({
        organizationId,
        userId: ADMIN,
      }),
    );
    expect(error.code).toBe(Code.PermissionDenied);
  });

  // The control plane authorizes before it validates the target as well.
  test("authorizes the owner before it validates the target", async () => {
    const transport = createMockTransport({ userId: ADMIN });
    const error = await errorOf(
      createClient(OrganizationService, transport).transferOwnership({
        organizationId,
        userId: "",
      }),
    );
    expect(error.code).toBe(Code.PermissionDenied);
  });
});

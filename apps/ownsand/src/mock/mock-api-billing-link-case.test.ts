// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import {
  BillingAccountRole,
  BillingPhase,
  BillingService,
} from "@delino/ownsand-protos/v1/billing_pb";
import {
  createMockTransport,
  type MockBillingAccount,
  MockBillingState,
  MOCK_IDS,
} from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;
const ADMIN = "user-admin-jun";
const UNKNOWN_ID = "0193a000-0000-7000-8000-00000000ffff";

// The mock stores lower-case IDs; the upper-case spelling names the same ID.
const upper = (id: string): string => id.toUpperCase();

const codeOf = async (call: Promise<unknown>) =>
  ((await call.catch((e: unknown) => e)) as ConnectError).code;

// A fresh transport per call, so each link starts from an unlinked state.
function unlinkedClient(
  options: { userId?: string; accounts?: MockBillingAccount[] } = {},
) {
  return createClient(
    BillingService,
    createMockTransport({
      userId: options.userId,
      billing: { [organizationId]: MockBillingState.BlockedUnlinked },
      linkableBillingAccounts: options.accounts,
    }),
  );
}

describe("mock billing account link UUID case variants", () => {
  test("links an eligible account by its upper-case ID like lower case", async () => {
    const lowerClient = unlinkedClient();
    const upperClient = unlinkedClient();
    const lowerResult = await lowerClient.linkBillingAccount({
      organizationId,
      billingAccountId: MOCK_IDS.acmeBillingAccount,
    });
    const upperResult = await upperClient.linkBillingAccount({
      organizationId,
      billingAccountId: upper(MOCK_IDS.acmeBillingAccount),
    });
    expect(upperResult.billingAccountName).toBe("Acme Robotics billing");
    expect(upperResult.billingAccountName).toBe(lowerResult.billingAccountName);
    expect(upperResult.billing?.phase).toBe(BillingPhase.ALLOWED);
    expect(upperResult.billing?.phase).toBe(lowerResult.billing?.phase);

    // The stored link holds the canonical lower-case ID.
    const status = await upperClient.getBillingStatus({ organizationId });
    expect(status.billingAccountId).toBe(MOCK_IDS.acmeBillingAccount);
    const usage = await upperClient.getBillingUsage({ organizationId });
    expect(usage.billingAccountId).toBe(MOCK_IDS.acmeBillingAccount);
    expect(usage.billingAccountName).toBe("Acme Robotics billing");
  });

  test("links an admin account by a mixed-case ID", async () => {
    const mixed = MOCK_IDS.labBillingAccount.replace("e2", "E2").toUpperCase();
    const result = await unlinkedClient().linkBillingAccount({
      organizationId,
      billingAccountId: mixed,
    });
    expect(result.billingAccountName).toBe("Research lab credits");
  });

  test("relinking the same account in another spelling is not a conflict", async () => {
    const client = unlinkedClient();
    await client.linkBillingAccount({
      organizationId,
      billingAccountId: MOCK_IDS.acmeBillingAccount,
    });
    const again = await client.linkBillingAccount({
      organizationId,
      billingAccountId: upper(MOCK_IDS.acmeBillingAccount),
    });
    expect(again.billingAccountName).toBe("Acme Robotics billing");
    expect(
      await codeOf(
        client.linkBillingAccount({
          organizationId,
          billingAccountId: upper(MOCK_IDS.labBillingAccount),
        }),
      ),
    ).toBe(Code.AlreadyExists);
  });

  test("an unknown account stays not found in either case", async () => {
    const client = unlinkedClient();
    for (const billingAccountId of [UNKNOWN_ID, upper(UNKNOWN_ID)]) {
      expect(
        await codeOf(
          client.linkBillingAccount({ organizationId, billingAccountId }),
        ),
      ).toBe(Code.NotFound);
    }
  });

  test("an account the caller only views is denied in either case", async () => {
    const viewerAccount: MockBillingAccount = {
      billingAccountId: "0193a000-0000-7000-8000-0000000000ab",
      name: "Viewer-only billing",
      role: BillingAccountRole.VIEWER,
      createTimeUnixMicros: 1n,
      balanceUsdMicros: 1_000_000n,
      subscriptionActive: true,
    };
    const client = unlinkedClient({ accounts: [viewerAccount] });
    for (const billingAccountId of [
      viewerAccount.billingAccountId,
      upper(viewerAccount.billingAccountId),
    ]) {
      expect(
        await codeOf(
          client.linkBillingAccount({ organizationId, billingAccountId }),
        ),
      ).toBe(Code.PermissionDenied);
      const status = await client.getBillingStatus({ organizationId });
      expect(status.billingAccountId).toBeUndefined();
    }
    const listed = await client.listLinkableBillingAccounts({ organizationId });
    expect(listed.billingAccounts).toEqual([]);
  });

  test.each(["", "not-a-uuid", "0193a000-0000-4000-8000-0000000000e1"])(
    "rejects the billing account ID %j and leaves the link unchanged",
    async (billingAccountId) => {
      const client = unlinkedClient();
      expect(
        await codeOf(
          client.linkBillingAccount({ organizationId, billingAccountId }),
        ),
      ).toBe(Code.InvalidArgument);
      const status = await client.getBillingStatus({ organizationId });
      expect(status.billingAccountId).toBeUndefined();
    },
  );

  test("a non-owner is denied before the ID is validated", async () => {
    expect(
      await codeOf(
        unlinkedClient({ userId: ADMIN }).linkBillingAccount({
          organizationId,
          billingAccountId: "not-a-uuid",
        }),
      ),
    ).toBe(Code.PermissionDenied);
  });

  test("a non-owner is still denied with an upper-case ID", async () => {
    expect(
      await codeOf(
        unlinkedClient({ userId: ADMIN }).linkBillingAccount({
          organizationId,
          billingAccountId: upper(MOCK_IDS.acmeBillingAccount),
        }),
      ),
    ).toBe(Code.PermissionDenied);
  });
});

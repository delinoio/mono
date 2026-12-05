// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import { CreateResponseFault, createFakeApi } from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";

/**
 * The armed `CreateBillingAccount` response fault binds to the next call that
 * arrives, even while a deferral holds that call and a later call completes.
 */
describe("fake CreateBillingAccount response fault", () => {
  test.each([
    CreateResponseFault.NoAccount,
    CreateResponseFault.EmptyAccountId,
  ])(
    "applies a %s fault to the held call and not to a later call that finishes first",
    async (fault) => {
      const api = createFakeApi();
      const client = createClient(BillingAccountService, api.transport);
      const before = api.accounts.size;
      const held = deferNextCall(api, "CreateBillingAccount");
      api.nextCreateResponseFault = fault;

      const first = client.createBillingAccount({ name: "First" });
      // Let the first call reach the fake handler and take the fault.
      await new Promise((resolve) => setTimeout(resolve, 0));
      const second = await client.createBillingAccount({ name: "Second" });
      expect(second.billingAccount?.billingAccountId).toBeTruthy();
      expect(second.billingAccount?.name).toBe("Second");

      held.release();
      const response = await first;
      if (fault === CreateResponseFault.NoAccount) {
        expect(response.billingAccount).toBeUndefined();
      } else {
        expect(response.billingAccount?.billingAccountId).toBe("");
      }
      // Both accounts exist, and the fault does not apply to a third call.
      expect(api.accounts.size).toBe(before + 2);
      const third = await client.createBillingAccount({ name: "Third" });
      expect(third.billingAccount?.billingAccountId).toBeTruthy();
      expect(api.nextCreateResponseFault).toBeUndefined();
    },
  );

  test("inserts no account when the deferral rejects the held call", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const before = api.accounts.size;
    const held = deferNextCall(api, "CreateBillingAccount");
    api.nextCreateResponseFault = CreateResponseFault.NoAccount;

    const first = client.createBillingAccount({ name: "First" });
    await new Promise((resolve) => setTimeout(resolve, 0));
    held.fail(new ConnectError("busy", Code.Unavailable));
    await expect(first).rejects.toMatchObject({ code: Code.Unavailable });
    expect(api.accounts.size).toBe(before);
    expect(api.nextCreateResponseFault).toBeUndefined();
  });
});

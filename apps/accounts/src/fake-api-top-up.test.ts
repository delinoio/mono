// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  CreditService,
  SubscriptionStatus,
  TopUpReplayRejectionSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  ACCOUNT_ID,
  ADMIN,
  createFakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";

const AMOUNT_USD_MICROS = 25_000_000n;
const KEY_ONE = "0193a1b2-0000-7000-8000-000000000001";
const KEY_TWO = "0193a1b2-0000-7000-8000-000000000002";

const rejection = async (promise: Promise<unknown>) => {
  try {
    await promise;
  } catch (error) {
    return ConnectError.from(error);
  }
  throw new Error("the call did not fail");
};

function setup(caller: string, status: SubscriptionStatus) {
  const api = createFakeApi();
  api.userId = caller;
  api.accounts.get(ACCOUNT_ID)!.subscription.status = status;
  const client = createClient(CreditService, api.transport);
  const topUp = (idempotencyKey: string) =>
    client.createTopUp({
      billingAccountId: ACCOUNT_ID,
      amountUsdMicros: AMOUNT_USD_MICROS,
      idempotencyKey,
    });
  const snapshot = () => structuredClone(api.accounts.get(ACCOUNT_ID)!);
  return { api, topUp, snapshot };
}

describe("fake CreateTopUp subscription check", () => {
  const inactive = [
    ["NONE", SubscriptionStatus.NONE],
    ["PENDING", SubscriptionStatus.PENDING],
    ["PAST_DUE", SubscriptionStatus.PAST_DUE],
    ["CANCELED", SubscriptionStatus.CANCELED],
  ] as const;

  for (const caller of [OWNER, ADMIN]) {
    for (const [name, status] of inactive) {
      test(`rejects a fresh key from ${caller} while the subscription is ${name} and keeps the account`, async () => {
        const { topUp, snapshot } = setup(caller, status);
        const before = snapshot();

        const error = await rejection(topUp(KEY_ONE));

        expect(error.code).toBe(Code.FailedPrecondition);
        expect(snapshot()).toEqual(before);
      });
    }
  }

  test("accepts a fresh key while the subscription is ACTIVE", async () => {
    const { topUp } = setup(OWNER, SubscriptionStatus.ACTIVE);

    await expect(topUp(KEY_ONE)).resolves.toBeDefined();
    await expect(topUp(KEY_TWO)).resolves.toBeDefined();
  });

  test("replays a key that was accepted while ACTIVE after the subscription is canceled", async () => {
    const { api, topUp } = setup(OWNER, SubscriptionStatus.ACTIVE);
    await topUp(KEY_ONE);
    api.accounts.get(ACCOUNT_ID)!.subscription.status =
      SubscriptionStatus.CANCELED;

    await expect(topUp(KEY_ONE)).resolves.toBeDefined();
    const error = await rejection(topUp(KEY_TWO));
    expect(error.code).toBe(Code.FailedPrecondition);
  });

  test("does not record a rejected key, so it succeeds once the subscription is ACTIVE", async () => {
    const { api, topUp } = setup(OWNER, SubscriptionStatus.PENDING);
    const error = await rejection(topUp(KEY_ONE));
    expect(error.code).toBe(Code.FailedPrecondition);
    api.accounts.get(ACCOUNT_ID)!.subscription.status =
      SubscriptionStatus.ACTIVE;

    await expect(topUp(KEY_ONE)).resolves.toBeDefined();
  });

  test("rejects a replay-only request without a recorded key and records nothing", async () => {
    const { api, topUp } = setup(OWNER, SubscriptionStatus.ACTIVE);
    const replay = () =>
      createClient(CreditService, api.transport).createTopUp({
        billingAccountId: ACCOUNT_ID,
        amountUsdMicros: AMOUNT_USD_MICROS,
        idempotencyKey: KEY_ONE,
        replayOnly: true,
      });

    const error = await rejection(replay());
    expect(error.code).toBe(Code.NotFound);
    expect(error.findDetails(TopUpReplayRejectionSchema)).toHaveLength(1);

    await topUp(KEY_ONE);
    await expect(replay()).resolves.toBeDefined();
  });

  test("keeps the role check first: a viewer is denied whatever the subscription status", async () => {
    for (const status of [SubscriptionStatus.ACTIVE, SubscriptionStatus.NONE]) {
      const { topUp } = setup(VIEWER, status);

      const error = await rejection(topUp(KEY_ONE));

      expect(error.code).toBe(Code.PermissionDenied);
    }
  });
});

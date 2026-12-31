// SPDX-License-Identifier: Apache-2.0
import { test, expect } from "@rstest/core";
import { WarmPoolService } from "@delino/ownsand-protos/v1/warm_pool_pb";
import { setup, ORG, SANDBOX } from "./testing/harness.ts";

test("warm pool methods use the default organization and preserve explicit zero targets", async () => {
  const { client, api } = setup();
  const pool = {
    organizationId: ORG,
    warmPoolId: SANDBOX,
    name: "build",
    targetCount: 2,
  };
  api.unary(WarmPoolService, "CreateWarmPool", (req) => {
    expect(req.organizationId).toBe(ORG);
    expect(req.name).toBe(pool.name);
    return { warmPool: pool };
  });
  api.unary(WarmPoolService, "GetWarmPool", (req) => {
    expect(req.warmPoolId).toBe(SANDBOX);
    return { warmPool: pool };
  });
  api.unary(WarmPoolService, "ListWarmPools", (req) => {
    expect(req.pageToken).toBe("page");
    return { warmPools: [pool] };
  });
  api.unary(WarmPoolService, "UpdateWarmPool", (req) => {
    expect(req.targetCount).toBe(0);
    expect(req.labels.labels).toEqual({});
    return { warmPool: { ...pool, targetCount: 0 } };
  });
  api.unary(WarmPoolService, "DeleteWarmPool", (req) => {
    expect(req.organizationId).toBe(ORG);
    return {};
  });
  const created = await client.createWarmPool({
    name: pool.name,
    targetCount: 2,
  });
  expect(await client.getWarmPool(created.warmPoolId)).toEqual(created);
  expect((await client.listWarmPools({ pageToken: "page" })).warmPools).toEqual(
    [created],
  );
  expect(
    (
      await client.updateWarmPool({
        warmPoolId: SANDBOX,
        targetCount: 0,
        labels: {},
      })
    ).targetCount,
  ).toBe(0);
  await client.deleteWarmPool(SANDBOX);
});

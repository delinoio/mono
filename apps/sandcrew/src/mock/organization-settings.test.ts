// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { OrganizationService } from "@delino/sandcrew-protos/v1/organization_pb";
import { expect, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const daySeconds = 86_400n;

test("accepts only whole days within the retention range", async () => {
  const client = createClient(OrganizationService, createMockTransport());
  const organization = { organizationId: MOCK_IDS.acme };
  const update = {
    ...organization,
    updateMask: { paths: ["paused_session_retention"] },
  };
  const setDuration = (seconds: bigint, nanos = 0) =>
    client.updateOrganizationSettings({
      ...update,
      settings: {
        pausedSessionRetention: {
          retention: { case: "duration", value: { seconds, nanos } },
        },
      },
    });

  const oneDay = await setDuration(daySeconds);
  expect(oneDay.settings?.pausedSessionRetention?.retention).toMatchObject({
    case: "duration",
    value: { seconds: daySeconds, nanos: 0 },
  });

  for (const [seconds, nanos] of [
    [daySeconds, 1],
    [daySeconds + 1n, 0],
    [0n, 0],
    [366n * daySeconds, 0],
  ] as const) {
    await expect(setDuration(seconds, nanos)).rejects.toMatchObject({
      code: Code.InvalidArgument,
    });
    const read = await client.getOrganizationSettings(organization);
    expect(read.settings).toEqual(oneDay.settings);
  }

  const upperBound = await setDuration(365n * daySeconds);
  expect(upperBound.settings?.pausedSessionRetention?.retention).toMatchObject({
    case: "duration",
    value: { seconds: 365n * daySeconds, nanos: 0 },
  });

  const unlimited = await client.updateOrganizationSettings({
    ...update,
    settings: {
      pausedSessionRetention: {
        retention: { case: "unlimited", value: true },
      },
    },
  });
  expect(unlimited.settings?.pausedSessionRetention?.retention).toEqual({
    case: "unlimited",
    value: true,
  });

  const reset = await client.updateOrganizationSettings(update);
  expect(reset.settings?.pausedSessionRetention?.retention).toMatchObject({
    case: "duration",
    value: { seconds: 30n * daySeconds, nanos: 0 },
  });
});

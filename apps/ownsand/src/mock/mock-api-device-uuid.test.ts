// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { BaseImage } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { uuidV7 } from "../uuid.ts";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;
const unknownId = "0193a000-0000-7000-8000-00000000ffff";

/**
 * Uppercases every other letter, so an ID with at least two letters is neither
 * case. Letters are counted instead of positions because digits and hyphens
 * have no case.
 */
const mixedCase = (id: string): string => {
  let letters = 0;
  return id.replace(/[a-f]/gi, (c) =>
    letters++ % 2 === 0 ? c.toUpperCase() : c.toLowerCase(),
  );
};

/** Guards the fixture: a uniform-case ID would not exercise case folding. */
const expectMixedCase = (id: string): void => {
  expect(id).toMatch(/[A-F]/);
  expect(id).toMatch(/[a-f]/);
  expect(id).not.toBe(id.toUpperCase());
  expect(id).not.toBe(id.toLowerCase());
};

/** Device IDs that production rejects with InvalidArgument. */
const invalidDeviceIds = [
  { name: "empty", id: "" },
  { name: "padded", id: ` ${MOCK_IDS.buildBox} ` },
  { name: "non-UUID", id: "not-a-device" },
  { name: "UUID v4", id: "6ba7b810-9dad-41d1-80b4-00c04fd430c8" },
];

describe("mock device ID validation", () => {
  const newClient = () =>
    createClient(
      DeviceService,
      createMockTransport({ userId: "user-admin-jun" }),
    );
  const limits = {
    vcpuCount: 2,
    memoryMib: 1024n,
    diskGib: 10n,
    vcpuOvercommitPercent: 100,
  };

  test.each(invalidDeviceIds)(
    "every device RPC rejects a $name device ID",
    async ({ id }) => {
      const client = newClient();
      const calls = [
        client.getDevice({ organizationId, deviceId: id }),
        client.updateDeviceLimits({ organizationId, deviceId: id, limits }),
        client.replaceDeviceLimits({ organizationId, deviceId: id, limits }),
        client.removeDevice({ organizationId, deviceId: id }),
      ];
      for (const call of calls) {
        await expect(call).rejects.toMatchObject({
          code: Code.InvalidArgument,
        });
      }
      // Nothing was removed or changed.
      const { devices } = await client.listDevices({ organizationId });
      expect(devices.map((d) => d.deviceId)).toContain(MOCK_IDS.buildBox);
    },
  );

  test("a valid unknown device ID keeps not found", async () => {
    const client = newClient();
    await expect(
      client.getDevice({ organizationId, deviceId: unknownId }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      client.removeDevice({ organizationId, deviceId: unknownId }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });
});

describe("mock sandbox and snapshot device filters", () => {
  const sandboxes = () => createClient(SandboxService, createMockTransport());
  const snapshots = () => createClient(SnapshotService, createMockTransport());

  test.each(invalidDeviceIds)(
    "listSandboxes and listSnapshots reject a $name device filter",
    async ({ id }) => {
      await expect(
        sandboxes().listSandboxes({ organizationId, deviceId: id }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
      await expect(
        snapshots().listSnapshots({ organizationId, deviceId: id }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
    },
  );

  test("an omitted filter lists every row and a mixed-case filter matches the lower-case one", async () => {
    const sandboxClient = sandboxes();
    const snapshotClient = snapshots();
    const sandboxIds = async (deviceId?: string) =>
      (
        await sandboxClient.listSandboxes({
          organizationId,
          includeEnded: true,
          deviceId,
        })
      ).sandboxes.map((s) => s.sandboxId);
    const snapshotIds = async (deviceId?: string) =>
      (
        await snapshotClient.listSnapshots({ organizationId, deviceId })
      ).snapshots.map((s) => s.snapshotId);

    const mixedBuildBox = mixedCase(MOCK_IDS.buildBox);
    expectMixedCase(mixedBuildBox);

    const allSandboxes = await sandboxIds();
    const lowerSandboxes = await sandboxIds(MOCK_IDS.buildBox);
    expect(lowerSandboxes.length).toBeGreaterThan(0);
    expect(lowerSandboxes.length).toBeLessThan(allSandboxes.length);
    expect(await sandboxIds(mixedBuildBox)).toEqual(lowerSandboxes);

    const lowerSnapshots = await snapshotIds(MOCK_IDS.buildBox);
    expect(lowerSnapshots.length).toBeGreaterThan(0);
    expect(await snapshotIds(mixedBuildBox)).toEqual(lowerSnapshots);
    expect((await snapshotIds()).length).toBeGreaterThanOrEqual(
      lowerSnapshots.length,
    );
  });

  test("a valid unknown device filter lists nothing", async () => {
    expect(
      (await sandboxes().listSandboxes({ organizationId, deviceId: unknownId }))
        .sandboxes,
    ).toEqual([]);
    expect(
      (await snapshots().listSnapshots({ organizationId, deviceId: unknownId }))
        .snapshots,
    ).toEqual([]);
  });
});

describe("mock explicit placement device ID", () => {
  const request = (idempotencyKey: string, deviceId?: string) => ({
    organizationId,
    idempotencyKey,
    source: {
      source: { case: "baseImage" as const, value: BaseImage.LINUX },
    },
    resources: { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
    placement: deviceId === undefined ? undefined : { deviceId },
  });

  test.each(invalidDeviceIds)(
    "rejects a $name placement and the same key succeeds afterwards",
    async ({ id }) => {
      const transport = createMockTransport();
      const sandboxes = createClient(SandboxService, transport);
      const devices = createClient(DeviceService, transport);
      const key = uuidV7();
      const allocation = async () =>
        (
          await devices.getDevice({
            organizationId,
            deviceId: MOCK_IDS.buildBox,
          })
        ).device?.allocation;
      const before = await allocation();
      const listed = async () =>
        (await sandboxes.listSandboxes({ organizationId, includeEnded: true }))
          .sandboxes.length;
      const count = await listed();

      await expect(
        sandboxes.createSandbox(request(key, id)),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
      expect(await listed()).toBe(count);
      expect(await allocation()).toEqual(before);

      // The rejected request did not consume the idempotency key.
      const { sandbox } = await sandboxes.createSandbox(request(key));
      expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
      expect(await listed()).toBe(count + 1);
    },
  );

  test("a mixed-case placement runs on the device and an unknown one is not found", async () => {
    const sandboxes = createClient(SandboxService, createMockTransport());
    const mixedBuildBox = mixedCase(MOCK_IDS.buildBox);
    expectMixedCase(mixedBuildBox);
    const { sandbox } = await sandboxes.createSandbox(
      request(uuidV7(), mixedBuildBox),
    );
    expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
    await expect(
      sandboxes.createSandbox(request(uuidV7(), unknownId)),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });
});

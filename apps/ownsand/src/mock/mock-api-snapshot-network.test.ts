// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { BaseImage, NetworkMode } from "@delino/ownsand-protos/v1/common_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const KEYS = {
  [NetworkMode.NONE]: "0193a000-0000-7000-8000-00000000fc01",
  [NetworkMode.OUTBOUND]: "0193a000-0000-7000-8000-00000000fc02",
} as const;

describe("mock snapshot network mode", () => {
  const organizationId = MOCK_IDS.acme;

  const snapshotOf = async (network: { mode: NetworkMode } | undefined) => {
    const transport = createMockTransport();
    const sandboxes = createClient(SandboxService, transport);
    const snapshots = createClient(SnapshotService, transport);
    const { sandbox } = await sandboxes.createSandbox({
      organizationId,
      idempotencyKey: network
        ? KEYS[network.mode as keyof typeof KEYS]
        : "0193a000-0000-7000-8000-00000000fc03",
      source: {
        source: { case: "baseImage" as const, value: BaseImage.LINUX },
      },
      resources: { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n },
      network,
      idleTtl: { seconds: 600n },
      maxTtl: { seconds: 3600n },
    });
    const created = await snapshots.createSnapshot({
      organizationId,
      sandboxId: sandbox?.sandboxId,
    });
    const fetched = await snapshots.getSnapshot({
      organizationId,
      snapshotId: created.snapshot?.snapshotId,
    });
    return { sandbox, created: created.snapshot, fetched: fetched.snapshot };
  };

  test.each([NetworkMode.NONE, NetworkMode.OUTBOUND])(
    "reports the source sandbox mode %s",
    async (mode) => {
      const { sandbox, created, fetched } = await snapshotOf({ mode });
      expect(sandbox?.network?.mode).toBe(mode);
      expect(created?.networkMode).toBe(mode);
      expect(fetched?.networkMode).toBe(mode);
    },
  );

  test("a sandbox without an explicit network snapshots as outbound", async () => {
    const { created, fetched } = await snapshotOf(undefined);
    expect(created?.networkMode).toBe(NetworkMode.OUTBOUND);
    expect(fetched?.networkMode).toBe(NetworkMode.OUTBOUND);
  });
});

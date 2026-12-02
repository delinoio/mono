// SPDX-License-Identifier: Apache-2.0
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { type Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  type Arch,
  BaseImage,
  DeviceState,
  type HostOs,
  NetworkMode,
} from "@delino/ownsand-protos/v1/common_pb";
import { GuestOs } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  type ListSandboxesRequest,
  type Placement,
  type Sandbox,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

const client = createClient(SandboxService, createMockTransport());
const organizationId = MOCK_IDS.acme;
const createRequest = {
  organizationId,
  source: { source: { case: "baseImage" as const, value: BaseImage.LINUX } },
  resources: { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n },
};

async function createSandbox(
  timeMs: number,
  team: string,
  deviceId: string | null,
  idempotencyKey: string | null = "0193a000-0000-7000-8000-0000000000f1",
): Promise<{ id: string; team: string } | { code: Code; message: string }> {
  const realNow = Date.now;
  Date.now = () => timeMs;
  try {
    const { sandbox } = await client.createSandbox({
      ...createRequest,
      idempotencyKey: idempotencyKey ?? undefined,
      idleTtl: { seconds: 600n },
      maxTtl: { seconds: 3600n },
      labels: { team },
      placement: deviceId === null ? undefined : { deviceId },
    });
    if (!sandbox) throw new Error("CreateSandbox returned no sandbox");
    return { id: sandbox.sandboxId, team: sandbox.labels.team ?? "" };
  } catch (error) {
    if (error instanceof ConnectError) {
      return { code: error.code, message: error.rawMessage };
    }
    throw error;
  } finally {
    Date.now = realNow;
  }
}

async function restoreFromDeletedTemplate() {
  const transport = createMockTransport();
  const sandboxes = createClient(SandboxService, transport);
  const snapshots = createClient(SnapshotService, transport);
  const request = {
    ...createRequest,
    idempotencyKey: "0193a000-0000-7000-8000-0000000000f1",
    source: {
      source: { case: "templateId" as const, value: MOCK_IDS.template },
    },
    resources: { vcpuCount: 2, memoryMib: 4096n, diskGib: 20n },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
  };
  const ids = ({ sandbox }: { sandbox?: Sandbox }) => {
    if (!sandbox) throw new Error("The RPC returned no sandbox");
    return {
      sandboxId: sandbox.sandboxId,
      sourceSnapshotId: sandbox.sourceSnapshotId,
    };
  };

  const created = ids(await sandboxes.createSandbox(request));
  const readRequest = { organizationId, sandboxId: created.sandboxId };
  const read = ids(await sandboxes.getSandbox(readRequest));

  await snapshots.deleteTemplate({
    organizationId,
    templateId: MOCK_IDS.template,
  });
  const { templates } = await snapshots.listTemplates({ organizationId });
  return {
    created,
    read,
    templateExists: templates.some(
      ({ templateId }) => templateId === MOCK_IDS.template,
    ),
    readAfterDelete: ids(await sandboxes.getSandbox(readRequest)),
    replay: ids(await sandboxes.createSandbox(request)),
  };
}

async function exportedSnapshotRestoreFixture(
  source: "snapshotId" | "templateId",
  holderOffline = false,
) {
  const transport = createMockTransport({
    devicePlacement: holderOffline
      ? {
          [MOCK_IDS.buildBox]: { state: DeviceState.OFFLINE },
          [MOCK_IDS.studioMac]: { state: DeviceState.ONLINE },
        }
      : undefined,
  });
  const sandboxes = createClient(SandboxService, transport);
  const snapshots = createClient(SnapshotService, transport);
  await snapshots.exportSnapshot({
    organizationId,
    snapshotId: MOCK_IDS.snapshot,
  });

  return {
    async restore(
      idempotencyKey: string,
      placement?: Pick<Placement, "deviceId" | "hostOs" | "arch">,
    ): Promise<
      | { sandboxId: string; deviceId: string; sourceSnapshotId: string }
      | { code: Code; message: string }
    > {
      try {
        const { sandbox } = await sandboxes.createSandbox({
          ...createRequest,
          source: {
            source:
              source === "snapshotId"
                ? { case: source, value: MOCK_IDS.snapshot }
                : { case: source, value: MOCK_IDS.template },
          },
          idempotencyKey,
          resources: { ...createRequest.resources, diskGib: 20n },
          idleTtl: { seconds: 600n },
          maxTtl: { seconds: 3600n },
          placement,
        });
        if (!sandbox) throw new Error("CreateSandbox returned no sandbox");
        const { sandboxId, deviceId, sourceSnapshotId } = sandbox;
        return { sandboxId, deviceId, sourceSnapshotId };
      } catch (error) {
        if (error instanceof ConnectError) {
          return { code: error.code, message: error.rawMessage };
        }
        throw error;
      }
    },
    async listIds() {
      const { sandboxes: listed } = await sandboxes.listSandboxes({
        organizationId,
        includeEnded: true,
      });
      return listed.map((sandbox) => sandbox.sandboxId);
    },
  };
}

const timestampNs = ({ seconds, nanos }: Timestamp) =>
  seconds * 1_000_000_000n + BigInt(nanos);

async function createSandboxWithTtls(
  clockMs: number,
  advanceMs: number,
  idleNanos: number,
  maxNanos: number,
): Promise<
  | { id: string; created: string; idleOffset: number; maxOffset: number }
  | { code: Code }
> {
  const realNow = Date.now;
  Date.now = () => {
    const current = clockMs;
    clockMs += advanceMs;
    return current;
  };
  try {
    const { sandbox } = await client.createSandbox({
      ...createRequest,
      idempotencyKey: "0193a000-0000-7000-8000-0000000000f3",
      idleTtl: {
        seconds: BigInt(Math.floor(idleNanos / 1e9)),
        nanos: idleNanos % 1e9,
      },
      maxTtl: {
        seconds: BigInt(Math.floor(maxNanos / 1e9)),
        nanos: maxNanos % 1e9,
      },
    });
    if (!sandbox?.createTime || !sandbox.idleDeadline || !sandbox.maxDeadline) {
      throw new Error("CreateSandbox returned no timestamps");
    }
    const created = timestampNs(sandbox.createTime);
    return {
      id: sandbox.sandboxId,
      created: created.toString(),
      idleOffset: Number(timestampNs(sandbox.idleDeadline) - created),
      maxOffset: Number(timestampNs(sandbox.maxDeadline) - created),
    };
  } catch (error) {
    if (error instanceof ConnectError) return { code: error.code };
    throw error;
  } finally {
    Date.now = realNow;
  }
}

async function createSandboxWithPlacement(
  idempotencyKey: string,
  placement?: Pick<Placement, "deviceId" | "hostOs" | "arch">,
): Promise<
  | { sandboxId: string; deviceId: string; hostOs: HostOs; arch: Arch }
  | { code: Code }
> {
  try {
    const { sandbox } = await client.createSandbox({
      ...createRequest,
      idempotencyKey,
      idleTtl: { seconds: 600n },
      maxTtl: { seconds: 3600n },
      placement,
    });
    if (!sandbox) throw new Error("CreateSandbox returned no sandbox");
    const { sandboxId, deviceId, hostOs, arch } = sandbox;
    return { sandboxId, deviceId, hostOs, arch };
  } catch (error) {
    if (error instanceof ConnectError) return { code: error.code };
    throw error;
  }
}

async function listSandboxIds() {
  const { sandboxes } = await client.listSandboxes({ organizationId });
  return sandboxes.map((sandbox) => sandbox.sandboxId);
}

async function listSandboxesForFilterTest(
  filter: Partial<
    Pick<
      ListSandboxesRequest,
      "state" | "includeEnded" | "deviceId" | "pageSize" | "pageToken"
    >
  >,
): Promise<
  { ids: string[]; nextPageToken: string } | { code: Code; rawMessage: string }
> {
  try {
    const { sandboxes, nextPageToken } = await client.listSandboxes({
      organizationId,
      ...filter,
    });
    return {
      ids: sandboxes.map((sandbox) => sandbox.sandboxId),
      nextPageToken,
    };
  } catch (error) {
    if (error instanceof ConnectError) {
      return { code: error.code, rawMessage: error.rawMessage };
    }
    throw error;
  }
}

function sandboxPlacementFixture(windows?: "offline" | "both") {
  const windowsCapabilities = {
    guestOses: [GuestOs.LINUX, GuestOs.WINDOWS],
    builtBaseImages: [BaseImage.LINUX, BaseImage.WINDOWS],
  };
  const transport = createMockTransport({
    deviceCapabilities: {
      ...(windows && { [MOCK_IDS.studioMac]: windowsCapabilities }),
      ...(windows === "both" && { [MOCK_IDS.buildBox]: windowsCapabilities }),
    },
  });
  const sandboxes = createClient(SandboxService, transport);
  const devices = createClient(DeviceService, transport);

  return {
    buildBoxId: MOCK_IDS.buildBox,
    studioMacId: MOCK_IDS.studioMac,
    async create(
      image: BaseImage,
      idempotencyKey: string,
      deviceId?: string,
    ): Promise<{ deviceId: string } | { code: Code }> {
      try {
        const { sandbox } = await sandboxes.createSandbox({
          ...createRequest,
          source: { source: { case: "baseImage", value: image } },
          idempotencyKey,
          idleTtl: { seconds: 600n },
          maxTtl: { seconds: 3600n },
          placement: deviceId === undefined ? undefined : { deviceId },
          // A Windows guest rejects outbound networking, so choose none.
          network: { mode: NetworkMode.NONE },
        });
        if (!sandbox) throw new Error("CreateSandbox returned no sandbox");
        return { deviceId: sandbox.deviceId };
      } catch (error) {
        if (error instanceof ConnectError) return { code: error.code };
        throw error;
      }
    },
    async listIds() {
      const { sandboxes: listed } = await sandboxes.listSandboxes({
        organizationId,
        includeEnded: true,
      });
      return listed.map((sandbox) => sandbox.sandboxId);
    },
    async removeStudioMac() {
      await devices.removeDevice({
        organizationId,
        deviceId: MOCK_IDS.studioMac,
      });
    },
  };
}

declare global {
  interface Window {
    sandboxPlacementFixture: typeof sandboxPlacementFixture;
    exportedSnapshotRestoreFixture: typeof exportedSnapshotRestoreFixture;
    restoreFromDeletedTemplate: typeof restoreFromDeletedTemplate;
    createSandboxForIdempotencyTest: typeof createSandbox;
    createSandboxWithTtls: typeof createSandboxWithTtls;
    createSandboxWithPlacement: typeof createSandboxWithPlacement;
    listSandboxIds: typeof listSandboxIds;
    listSandboxesForFilterTest: typeof listSandboxesForFilterTest;
  }
}

window.sandboxPlacementFixture = sandboxPlacementFixture;
window.exportedSnapshotRestoreFixture = exportedSnapshotRestoreFixture;
window.restoreFromDeletedTemplate = restoreFromDeletedTemplate;
window.createSandboxForIdempotencyTest = createSandbox;
window.createSandboxWithTtls = createSandboxWithTtls;
window.createSandboxWithPlacement = createSandboxWithPlacement;
window.listSandboxIds = listSandboxIds;
window.listSandboxesForFilterTest = listSandboxesForFilterTest;

const ready = document.createElement("p");
ready.textContent = "Sandbox RPC fixture ready";
document.body.append(ready);

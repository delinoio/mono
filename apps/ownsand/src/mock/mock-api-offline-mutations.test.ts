// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { DeviceState, SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  createMockTransport,
  MOCK_IDS,
  type MockTransportOptions,
} from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;

const setup = (options?: MockTransportOptions) => {
  const transport = createMockTransport(options);
  return {
    sandboxes: createClient(SandboxService, transport),
    snapshots: createClient(SnapshotService, transport),
  };
};

const offlineBuildBox: MockTransportOptions = {
  devicePlacement: { [MOCK_IDS.buildBox]: { state: DeviceState.OFFLINE } },
};

type Clients = ReturnType<typeof setup>;

const readSandbox = async (clients: Clients, sandboxId: string) =>
  (await clients.sandboxes.getSandbox({ organizationId, sandboxId })).sandbox;

const snapshotIds = async (clients: Clients) =>
  (await clients.snapshots.listSnapshots({ organizationId })).snapshots.map(
    (s) => s.snapshotId,
  );

const live = [
  {
    name: "running",
    sandboxId: MOCK_IDS.runningSandbox,
    state: SandboxState.RUNNING,
  },
  {
    name: "paused",
    sandboxId: MOCK_IDS.pausedSandbox,
    state: SandboxState.PAUSED,
  },
];

const mutations = [
  {
    name: "pause",
    call: (clients: Clients, sandboxId: string) =>
      clients.sandboxes.pauseSandbox({ organizationId, sandboxId }),
  },
  {
    name: "resume",
    call: (clients: Clients, sandboxId: string) =>
      clients.sandboxes.resumeSandbox({ organizationId, sandboxId }),
  },
  {
    name: "snapshot",
    call: (clients: Clients, sandboxId: string) =>
      clients.snapshots.createSnapshot({ organizationId, sandboxId }),
  },
];

describe("mock mutations of a sandbox on an offline device", () => {
  for (const { name, sandboxId, state } of live) {
    test(`a ${name} sandbox rejects pause, resume and snapshot`, async () => {
      const clients = setup(offlineBuildBox);
      const before = await readSandbox(clients, sandboxId);
      expect(before).toMatchObject({
        state: SandboxState.UNREACHABLE,
        lastKnownState: state,
      });
      const snapshots = await snapshotIds(clients);

      for (const mutation of mutations) {
        await expect(mutation.call(clients, sandboxId)).rejects.toMatchObject({
          code: Code.Unavailable,
          rawMessage: "the sandbox's device is offline",
        });
      }

      expect(await readSandbox(clients, sandboxId)).toEqual(before);
      expect(await snapshotIds(clients)).toEqual(snapshots);
    });
  }

  test("a deleted sandbox keeps its terminal errors", async () => {
    const clients = setup(offlineBuildBox);
    const sandboxId = MOCK_IDS.deletedSandbox;
    const before = await readSandbox(clients, sandboxId);
    expect(before?.state).toBe(SandboxState.DELETED);
    const snapshots = await snapshotIds(clients);

    for (const mutation of mutations) {
      await expect(mutation.call(clients, sandboxId)).rejects.toMatchObject({
        code: Code.FailedPrecondition,
      });
    }

    expect(await readSandbox(clients, sandboxId)).toEqual(before);
    expect(await snapshotIds(clients)).toEqual(snapshots);
  });

  test("the same calls succeed while the device is online", async () => {
    const clients = setup();
    const snapshots = await snapshotIds(clients);
    const { sandbox: paused } = await clients.sandboxes.pauseSandbox({
      organizationId,
      sandboxId: MOCK_IDS.runningSandbox,
    });
    expect(paused?.state).toBe(SandboxState.PAUSED);
    const { sandbox: resumed } = await clients.sandboxes.resumeSandbox({
      organizationId,
      sandboxId: MOCK_IDS.pausedSandbox,
    });
    expect(resumed?.state).toBe(SandboxState.RUNNING);
    for (const { sandboxId } of live) {
      await clients.snapshots.createSnapshot({ organizationId, sandboxId });
    }
    expect(await snapshotIds(clients)).toHaveLength(snapshots.length + 2);
  });
});

// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { expect, test } from "@rstest/core";
import {
  SandboxDeleteOutcome,
  sandboxDeleteTransport,
} from "../e2e/sandbox-delete-mock.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";

const organizationId = MOCK_IDS.acme;

async function vcpus(transport: ReturnType<typeof sandboxDeleteTransport>) {
  const { devices } = await createClient(DeviceService, transport).listDevices({
    organizationId,
  });
  return devices.find((device) => device.deviceId === MOCK_IDS.buildBox)
    ?.allocation?.vcpuTotalCount;
}

test("a pending deletion is DELETING before ListSandboxes filters and pages", async () => {
  const transport = sandboxDeleteTransport(
    createMockTransport,
    SandboxDeleteOutcome.Delayed,
  );
  const client = createClient(SandboxService, transport);
  const list = (state?: SandboxState, pageToken?: string) =>
    client.listSandboxes({ organizationId, state, pageSize: 1, pageToken });
  await client
    .deleteSandbox({ organizationId, sandboxId: MOCK_IDS.runningSandbox })
    .catch(() => undefined);

  // The pending target is the first row, and the paused sandbox follows.
  const deleting = await list(SandboxState.DELETING);
  expect(deleting.sandboxes.map((s) => s.sandboxId)).toEqual([
    MOCK_IDS.runningSandbox,
  ]);
  expect(deleting.sandboxes[0]?.state).toBe(SandboxState.DELETING);
  const running = await list(SandboxState.RUNNING);
  expect(running.sandboxes.map((s) => s.sandboxId)).not.toContain(
    MOCK_IDS.runningSandbox,
  );
  for (const sandbox of running.sandboxes) {
    expect(sandbox.state).toBe(SandboxState.RUNNING);
  }
  // The default list pages through the projected row, then its continuation.
  const first = await list();
  expect(first.sandboxes[0]?.sandboxId).toBe(MOCK_IDS.runningSandbox);
  expect(first.sandboxes[0]?.state).toBe(SandboxState.DELETING);
  expect(first.nextPageToken).not.toBe("");
  const second = await list(undefined, first.nextPageToken);
  expect(second.sandboxes.map((s) => s.sandboxId)).toEqual([
    MOCK_IDS.pausedSandbox,
  ]);
  expect(second.sandboxes[0]?.state).toBe(SandboxState.PAUSED);

  // The allocation stays while pending and drops once the deletion settles.
  expect(await vcpus(transport)).toBe(10n);
  window.sandboxDeleteFixture.setPollAction("settle");
  const settled = await list(SandboxState.RUNNING);
  expect(settled.sandboxes.map((s) => s.sandboxId)).not.toContain(
    MOCK_IDS.runningSandbox,
  );
  expect(await vcpus(transport)).toBe(8n);
});

const wrongIds = [
  {
    name: "an alternate organization",
    ids: {
      organizationId: MOCK_IDS.northwind,
      sandboxId: MOCK_IDS.runningSandbox,
    },
  },
  {
    name: "an alternate sandbox",
    ids: { organizationId, sandboxId: MOCK_IDS.pausedSandbox },
  },
  {
    name: "an empty organization ID",
    ids: { organizationId: "", sandboxId: MOCK_IDS.runningSandbox },
  },
  {
    name: "an empty sandbox ID",
    ids: { organizationId, sandboxId: "" },
  },
];

for (const outcome of Object.values(SandboxDeleteOutcome)) {
  for (const { name, ids } of wrongIds) {
    test(`${outcome}: ${name} is InvalidArgument and changes nothing`, async () => {
      const transport = sandboxDeleteTransport(createMockTransport, outcome);
      const client = createClient(SandboxService, transport);

      const error = await client.deleteSandbox(ids).catch((e: unknown) => e);

      expect(ConnectError.from(error).code).toBe(Code.InvalidArgument);
      expect(window.sandboxDeleteFixture.readCounts().deletes).toBe(0);
      // The target is neither pending nor deleted, and keeps its allocation.
      const { sandbox } = await client.getSandbox({
        organizationId,
        sandboxId: MOCK_IDS.runningSandbox,
      });
      expect(sandbox?.state).toBe(SandboxState.RUNNING);
      const deleting = await client.listSandboxes({
        organizationId,
        state: SandboxState.DELETING,
      });
      expect(deleting.sandboxes).toEqual([]);
      expect(await vcpus(transport)).toBe(10n);
    });
  }

  for (const [name, ids] of [
    ["the exact IDs", { organizationId, sandboxId: MOCK_IDS.runningSandbox }],
    [
      "case-equivalent IDs",
      {
        organizationId: organizationId.toUpperCase(),
        sandboxId: MOCK_IDS.runningSandbox.toUpperCase(),
      },
    ],
  ] as const) {
    test(`${outcome}: ${name} keep the existing response and effects`, async () => {
      const transport = sandboxDeleteTransport(createMockTransport, outcome);
      const client = createClient(SandboxService, transport);

      const result = await client.deleteSandbox(ids).then(
        (response) => response,
        (e: unknown) => e,
      );

      expect(window.sandboxDeleteFixture.readCounts().deletes).toBe(1);
      if (outcome === SandboxDeleteOutcome.Accepted) {
        expect(
          (result as { sandbox?: { state: SandboxState } }).sandbox?.state,
        ).toBe(SandboxState.DELETING);
      } else {
        expect(ConnectError.from(result).code).toBe(Code.DeadlineExceeded);
      }
      const deleting = await client.listSandboxes({
        organizationId,
        state: SandboxState.DELETING,
      });
      const pending = outcome !== SandboxDeleteOutcome.StillRunning;
      const settledNow = outcome === SandboxDeleteOutcome.Immediate;
      expect(deleting.sandboxes.length).toBe(pending && !settledNow ? 1 : 0);
      expect(await vcpus(transport)).toBe(settledNow ? 8n : 10n);
    });
  }
}

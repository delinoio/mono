// SPDX-License-Identifier: Apache-2.0
import { Code, createClient, type Transport } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MockBillingState, MOCK_IDS } from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;
const UNKNOWN_ID = "0193a000-0000-7000-8000-00000000ffff";
// A UUID v4 has the right shape but the wrong version.
const MALFORMED = [
  "",
  "not-a-uuid",
  "0193a000-0000-4000-8000-000000000001",
  `${UNKNOWN_ID} `,
];

type Call = (
  transport: Transport,
  organizationId: string,
  id: string,
) => Promise<unknown>;

interface Rpc {
  name: string;
  field: "sandbox_id" | "snapshot_id";
  /** Whether the RPC checks billing, which precedes the ID check. */
  billed: boolean;
  call: Call;
}

const sandboxes = (transport: Transport) =>
  createClient(SandboxService, transport);
const snapshots = (transport: Transport) =>
  createClient(SnapshotService, transport);

const RPCS: Rpc[] = [
  {
    name: "GetSandbox",
    field: "sandbox_id",
    billed: false,
    call: (t, organizationId, sandboxId) =>
      sandboxes(t).getSandbox({ organizationId, sandboxId }),
  },
  {
    name: "DeleteSandbox",
    field: "sandbox_id",
    billed: false,
    call: (t, organizationId, sandboxId) =>
      sandboxes(t).deleteSandbox({ organizationId, sandboxId }),
  },
  {
    name: "PauseSandbox",
    field: "sandbox_id",
    billed: false,
    call: (t, organizationId, sandboxId) =>
      sandboxes(t).pauseSandbox({ organizationId, sandboxId }),
  },
  {
    name: "ResumeSandbox",
    field: "sandbox_id",
    billed: true,
    call: (t, organizationId, sandboxId) =>
      sandboxes(t).resumeSandbox({ organizationId, sandboxId }),
  },
  {
    name: "CreateSnapshot",
    field: "sandbox_id",
    billed: true,
    call: (t, organizationId, sandboxId) =>
      snapshots(t).createSnapshot({ organizationId, sandboxId }),
  },
  {
    name: "GetSnapshot",
    field: "snapshot_id",
    billed: false,
    call: (t, organizationId, snapshotId) =>
      snapshots(t).getSnapshot({ organizationId, snapshotId }),
  },
  {
    name: "DeleteSnapshot",
    field: "snapshot_id",
    billed: false,
    call: (t, organizationId, snapshotId) =>
      snapshots(t).deleteSnapshot({ organizationId, snapshotId }),
  },
  {
    name: "ExportSnapshot",
    field: "snapshot_id",
    billed: true,
    call: (t, organizationId, snapshotId) =>
      snapshots(t).exportSnapshot({ organizationId, snapshotId }),
  },
  {
    name: "CreateTemplate",
    field: "snapshot_id",
    billed: true,
    call: (t, organizationId, snapshotId) =>
      snapshots(t).createTemplate({
        organizationId,
        snapshotId,
        name: "resource-id-template",
      }),
  },
];

describe("mock required sandbox and snapshot IDs", () => {
  test.each(RPCS)(
    "$name rejects an empty or malformed $field",
    async ({ field, call }) => {
      const transport = createMockTransport();
      for (const id of MALFORMED) {
        await expect(call(transport, organizationId, id)).rejects.toMatchObject(
          {
            code: Code.InvalidArgument,
            rawMessage: expect.stringContaining(field),
          },
        );
      }
    },
  );

  test.each(RPCS)(
    "$name keeps not_found for a valid unknown $field",
    async ({ call }) => {
      const transport = createMockTransport();
      for (const id of [UNKNOWN_ID, UNKNOWN_ID.toUpperCase()]) {
        await expect(call(transport, organizationId, id)).rejects.toMatchObject(
          { code: Code.NotFound },
        );
      }
    },
  );

  test.each(RPCS)("$name checks membership before $field", async ({ call }) => {
    await expect(
      call(createMockTransport(), UNKNOWN_ID, "not-a-uuid"),
    ).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "organization not found",
    });
  });

  test.each(RPCS.filter((rpc) => rpc.billed))(
    "$name checks billing before $field",
    async ({ call }) => {
      const transport = createMockTransport({
        billing: { [organizationId]: MockBillingState.BlockedUnlinked },
      });
      await expect(
        call(transport, organizationId, "not-a-uuid"),
      ).rejects.toMatchObject({ code: Code.ResourceExhausted });
    },
  );

  test("both hex cases read the same sandbox and snapshot", async () => {
    const transport = createMockTransport();
    for (const sandboxId of [
      MOCK_IDS.runningSandbox,
      MOCK_IDS.runningSandbox.toUpperCase(),
    ]) {
      const { sandbox } = await sandboxes(transport).getSandbox({
        organizationId,
        sandboxId,
      });
      expect(sandbox?.sandboxId).toBe(MOCK_IDS.runningSandbox);
    }
    for (const snapshotId of [
      MOCK_IDS.snapshot,
      MOCK_IDS.snapshot.toUpperCase(),
    ]) {
      const { snapshot } = await snapshots(transport).getSnapshot({
        organizationId,
        snapshotId,
      });
      expect(snapshot?.snapshotId).toBe(MOCK_IDS.snapshot);
    }
  });
});

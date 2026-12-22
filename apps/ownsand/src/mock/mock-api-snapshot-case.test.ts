// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { SnapshotExportState } from "@delino/ownsand-protos/v1/common_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

// Every seeded ID has hex letters, so the upper-case spelling always differs.
const upper = (id: string): string => {
  const spelled = id.toUpperCase();
  expect(spelled).not.toBe(id);
  return spelled;
};

describe("mock snapshot UUID case variants", () => {
  const organizationId = MOCK_IDS.acme;
  const newClient = () => createClient(SnapshotService, createMockTransport());

  test("get names the same snapshot in either spelling", async () => {
    const client = newClient();
    const lower = await client.getSnapshot({
      organizationId,
      snapshotId: MOCK_IDS.snapshot,
    });
    const mixed = await client.getSnapshot({
      organizationId: upper(organizationId),
      snapshotId: upper(MOCK_IDS.snapshot),
    });
    expect(mixed.snapshot?.snapshotId).toBe(MOCK_IDS.snapshot);
    expect(mixed.snapshot).toEqual(lower.snapshot);
  });

  test("a missing snapshot is still not found", async () => {
    const client = newClient();
    await expect(
      client.getSnapshot({
        organizationId,
        snapshotId: "0193a000-0000-7000-8000-00000000ffff",
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });

  test("list filters in any case list the same snapshots", async () => {
    const client = newClient();
    const expected = [MOCK_IDS.snapshot];
    const ids = async (filter: { sandboxId?: string; deviceId?: string }) =>
      (await client.listSnapshots({ organizationId, ...filter })).snapshots.map(
        (s) => s.snapshotId,
      );
    expect(await ids({ sandboxId: MOCK_IDS.runningSandbox })).toEqual(expected);
    expect(await ids({ sandboxId: upper(MOCK_IDS.runningSandbox) })).toEqual(
      expected,
    );
    expect(await ids({ deviceId: MOCK_IDS.buildBox })).toEqual(expected);
    expect(await ids({ deviceId: upper(MOCK_IDS.buildBox) })).toEqual(expected);
    expect(
      await ids({
        sandboxId: upper(MOCK_IDS.runningSandbox),
        deviceId: upper(MOCK_IDS.buildBox),
      }),
    ).toEqual(expected);
    // A filter that matches nothing still lists nothing.
    expect(await ids({ deviceId: upper(MOCK_IDS.studioMac) })).toEqual([]);
  });

  test("list validates a present source sandbox filter", async () => {
    const client = newClient();
    const ids = async (sandboxId?: string) =>
      (await client.listSnapshots({ organizationId, sandboxId })).snapshots.map(
        (s) => s.snapshotId,
      );
    // Omission and both spellings of the source sandbox list the snapshot.
    expect(await ids()).toContain(MOCK_IDS.snapshot);
    expect(await ids(MOCK_IDS.runningSandbox)).toEqual([MOCK_IDS.snapshot]);
    expect(await ids(upper(MOCK_IDS.runningSandbox))).toEqual([
      MOCK_IDS.snapshot,
    ]);
    // A valid ID that is not a source sandbox lists nothing.
    expect(await ids("0193a000-0000-7000-8000-00000000ffff")).toEqual([]);
    // An empty or malformed ID is rejected, like the control plane does.
    for (const bad of ["", "not-a-uuid"]) {
      await expect(ids(bad)).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: expect.stringContaining("sandbox_id"),
      });
    }
  });

  test("export names the same snapshot in either spelling", async () => {
    const client = newClient();
    const { snapshot } = await client.exportSnapshot({
      organizationId: upper(organizationId),
      snapshotId: upper(MOCK_IDS.snapshot),
    });
    expect(snapshot?.snapshotId).toBe(MOCK_IDS.snapshot);
    expect(snapshot?.exportState).toBe(SnapshotExportState.EXPORTED);
  });

  test("create-template stores the canonical snapshot ID", async () => {
    const client = newClient();
    const { template } = await client.createTemplate({
      organizationId: upper(organizationId),
      snapshotId: upper(MOCK_IDS.snapshot),
      name: "upper-case-template",
    });
    expect(template?.snapshotId).toBe(MOCK_IDS.snapshot);
    expect(template?.organizationId).toBe(organizationId);
    const listed = await client.listTemplates({ organizationId });
    expect(
      listed.templates.find((t) => t.name === "upper-case-template")
        ?.snapshotId,
    ).toBe(MOCK_IDS.snapshot);
  });

  test("delete keeps a referenced snapshot in either spelling", async () => {
    const client = newClient();
    // The seeded template references the seeded snapshot.
    for (const snapshotId of [MOCK_IDS.snapshot, upper(MOCK_IDS.snapshot)]) {
      await expect(
        client.deleteSnapshot({ organizationId, snapshotId }),
      ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    }
    const got = await client.getSnapshot({
      organizationId,
      snapshotId: MOCK_IDS.snapshot,
    });
    expect(got.snapshot?.snapshotId).toBe(MOCK_IDS.snapshot);
  });

  test("delete of an unreferenced snapshot works in either spelling", async () => {
    for (const spell of [(id: string) => id, upper]) {
      const client = newClient();
      const { snapshot } = await client.createSnapshot({
        organizationId,
        sandboxId: MOCK_IDS.runningSandbox,
      });
      const snapshotId = snapshot!.snapshotId;
      await client.deleteSnapshot({
        organizationId,
        snapshotId: spell(snapshotId),
      });
      await expect(
        client.getSnapshot({ organizationId, snapshotId }),
      ).rejects.toMatchObject({ code: Code.NotFound });
    }
  });

  test("template delete frees the snapshot in either spelling", async () => {
    for (const spell of [(id: string) => id, upper]) {
      const client = newClient();
      await client.deleteTemplate({
        organizationId,
        templateId: spell(MOCK_IDS.template),
      });
      const remaining = await client.listTemplates({ organizationId });
      expect(
        remaining.templates.some((t) => t.templateId === MOCK_IDS.template),
      ).toBe(false);
      await client.deleteSnapshot({
        organizationId,
        snapshotId: upper(MOCK_IDS.snapshot),
      });
      await expect(
        client.deleteTemplate({
          organizationId,
          templateId: upper(MOCK_IDS.template),
        }),
      ).rejects.toMatchObject({ code: Code.NotFound });
    }
  });

  test("a mixed-case create stores the canonical organization ID", async () => {
    const client = newClient();
    for (const sandboxId of [MOCK_IDS.runningSandbox, MOCK_IDS.pausedSandbox]) {
      const { snapshot } = await client.createSnapshot({
        organizationId: upper(organizationId),
        sandboxId: upper(sandboxId),
      });
      expect(snapshot?.organizationId).toBe(organizationId);
      expect(snapshot?.sourceSandboxId).toBe(sandboxId);
      const listed = await client.listSnapshots({
        organizationId,
        sandboxId: upper(sandboxId),
      });
      expect(listed.snapshots.map((s) => s.snapshotId)).toContain(
        snapshot?.snapshotId,
      );
    }
  });
});

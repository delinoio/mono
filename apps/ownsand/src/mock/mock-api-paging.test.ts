// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { describe, expect, rs, test } from "@rstest/core";
import {
  BaseImage,
  DeviceState,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { uuidV7 } from "../uuid.ts";
import {
  createMockTransport,
  createMockTransportFactory,
  MOCK_IDS,
  MOCK_USER,
} from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;

/** A seeded user that belongs to Contoso only, so it is not an Acme member. */
const NONMEMBER = "user-owner-ray";

/** The page token that the control plane builds: base64url("v1:" + last ID). */
const tokenOf = (id: string) =>
  btoa(`v1:${id}`).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");

async function codeOf(call: Promise<unknown>) {
  const error = await call.then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(error).toBeInstanceOf(ConnectError);
  return (error as ConnectError).code;
}

describe("mock sandbox list paging", () => {
  test.each([SandboxState.UNSPECIFIED, 99 as SandboxState])(
    "rejects explicit state %s",
    async (state) => {
      const client = createClient(SandboxService, createMockTransport());
      const request = client.listSandboxes({ organizationId, state });
      await expect(request).rejects.toBeInstanceOf(ConnectError);
      await expect(request).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "invalid state: must be a sandbox state",
      });
    },
  );

  test("pages 51 matching sandboxes as 50 and then 1 in ascending ID order", async () => {
    const client = createClient(
      SandboxService,
      createMockTransport({ extraSandboxes: 51 }),
    );
    const first = await client.listSandboxes({ organizationId });
    // 3 seeded live sandboxes and 51 extra ones, and the seeded deleted one
    // is not listed.
    expect(first.sandboxes).toHaveLength(50);
    expect(first.nextPageToken).toBe(
      tokenOf(first.sandboxes.at(-1)!.sandboxId),
    );
    const ids = first.sandboxes.map((s) => s.sandboxId);
    expect(ids).toEqual([...ids].sort());
    const second = await client.listSandboxes({
      organizationId,
      pageToken: first.nextPageToken,
    });
    expect(second.sandboxes).toHaveLength(4);
    expect(second.nextPageToken).toBe("");
    const all = [...ids, ...second.sandboxes.map((s) => s.sandboxId)];
    expect(new Set(all).size).toBe(54);
    expect(all).toEqual([...all].sort());
  });

  test("lists sandboxes created in one millisecond in creation order", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const fixedNow = Date.now();
    const timestamp = fixedNow.toString(16).padStart(12, "0");
    const uuidPrefix = `${timestamp.slice(0, 8)}-${timestamp.slice(8)}-7`;
    const dateNow = rs.spyOn(Date, "now").mockReturnValue(fixedNow);
    try {
      const created: string[] = [];
      for (let i = 0; i < 3; i++) {
        const { sandbox } = await client.createSandbox({
          organizationId,
          idempotencyKey: uuidV7(),
          source: {
            source: { case: "baseImage", value: BaseImage.LINUX },
          },
          resources: { vcpuCount: 1, memoryMib: 512n, diskGib: 5n },
          idleTtl: { seconds: 3600n },
          maxTtl: { seconds: 7200n },
        });
        const id = sandbox!.sandboxId;
        expect(id.slice(0, uuidPrefix.length)).toBe(uuidPrefix);
        created.push(id);
      }
      expect(new Set(created).size).toBe(3);
      const { sandboxes } = await client.listSandboxes({ organizationId });
      expect(sandboxes.map((s) => s.sandboxId).slice(-3)).toEqual(created);
    } finally {
      dateNow.mockRestore();
    }
  });

  test("caps the page size at 200", async () => {
    const client = createClient(
      SandboxService,
      createMockTransport({ extraSandboxes: 201 }),
    );
    const page = await client.listSandboxes({ organizationId, pageSize: 500 });
    expect(page.sandboxes).toHaveLength(200);
    expect(page.nextPageToken).not.toBe("");
  });

  test("walks a filtered list, ends with an empty page after a full one and keeps the filters", async () => {
    const transport = createMockTransport();
    const client = createClient(SandboxService, transport);
    // Seeded: running and paused on build-box, deleted on build-box and
    // unreachable on studio-mac. The filter keeps the two live ones of
    // build-box.
    const filter = { organizationId, deviceId: MOCK_IDS.buildBox };
    const first = await client.listSandboxes({ ...filter, pageSize: 1 });
    expect(first.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.runningSandbox,
    ]);
    expect(first.nextPageToken).toBe(tokenOf(MOCK_IDS.runningSandbox));
    const second = await client.listSandboxes({
      ...filter,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    expect(second.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.pausedSandbox,
    ]);
    // A full page returns a token even though no row follows.
    expect(second.nextPageToken).toBe(tokenOf(MOCK_IDS.pausedSandbox));
    const third = await client.listSandboxes({
      ...filter,
      pageSize: 1,
      pageToken: second.nextPageToken,
    });
    expect(third.sandboxes).toHaveLength(0);
    expect(third.nextPageToken).toBe("");

    // The state and ended filters apply before paging.
    const ended = await client.listSandboxes({
      ...filter,
      includeEnded: true,
      pageSize: 10,
    });
    expect(ended.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.runningSandbox,
      MOCK_IDS.pausedSandbox,
      MOCK_IDS.deletedSandbox,
    ]);
    expect(ended.nextPageToken).toBe("");
    const paused = await client.listSandboxes({
      organizationId,
      state: SandboxState.PAUSED,
    });
    expect(paused.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.pausedSandbox,
    ]);
  });

  test("returns matches for an explicit ended state and an empty page for a state without matches", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const deleted = await client.listSandboxes({
      organizationId,
      state: SandboxState.DELETED,
    });
    expect(deleted.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.deletedSandbox,
    ]);

    const failed = await client.listSandboxes({
      organizationId,
      state: SandboxState.FAILED,
    });
    expect(failed.sandboxes).toHaveLength(0);
    expect(failed.nextPageToken).toBe("");
  });

  test("continues after a deleted cursor row and after a token that names no row", async () => {
    const client = createClient(SandboxService, createMockTransport());
    // A real first-page token: the live list is running, paused and
    // unreachable, so a page size of 1 makes the running sandbox the cursor.
    const first = await client.listSandboxes({ organizationId, pageSize: 1 });
    expect(first.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.runningSandbox,
    ]);
    expect(first.nextPageToken).toBe(tokenOf(MOCK_IDS.runningSandbox));
    // Delete the cursor row so that it leaves the live list.
    await client.deleteSandbox({
      organizationId,
      sandboxId: MOCK_IDS.runningSandbox,
    });
    const live = await client.listSandboxes({ organizationId });
    expect(live.sandboxes.map((s) => s.sandboxId)).not.toContain(
      MOCK_IDS.runningSandbox,
    );
    // The original token still continues after the cursor ID.
    const resumed = await client.listSandboxes({
      organizationId,
      pageToken: first.nextPageToken,
    });
    expect(resumed.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.pausedSandbox,
      MOCK_IDS.unreachableSandbox,
    ]);
    expect(resumed.nextPageToken).toBe("");
    // A token that sorts between fixture IDs and names no live row (the
    // seeded deleted sandbox is hidden from the live list) still returns the
    // later matching row.
    const between = await client.listSandboxes({
      organizationId,
      pageToken: tokenOf(MOCK_IDS.deletedSandbox),
    });
    expect(between.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.unreachableSandbox,
    ]);
    // A token above every ID returns an empty last page.
    const none = await client.listSandboxes({
      organizationId,
      pageToken: tokenOf("0193a000-0000-7000-8000-0000000000ff"),
    });
    expect(none.sandboxes).toHaveLength(0);
    expect(none.nextPageToken).toBe("");
  });

  test("accepts a token with an uppercase UUID", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const page = await client.listSandboxes({
      organizationId,
      pageToken: tokenOf(MOCK_IDS.runningSandbox.toUpperCase()),
    });
    expect(page.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.pausedSandbox,
      MOCK_IDS.unreachableSandbox,
    ]);
  });

  test("rejects a negative page size and a malformed token", async () => {
    const client = createClient(SandboxService, createMockTransport());
    expect(
      await codeOf(client.listSandboxes({ organizationId, pageSize: -1 })),
    ).toBe(Code.InvalidArgument);
    for (const pageToken of [
      "unknown",
      MOCK_IDS.runningSandbox,
      "!!!",
      "a",
      "djE6",
      // 77u_ is the base64url encoding of the three UTF-8 BOM bytes.
      `77u_${tokenOf(MOCK_IDS.runningSandbox)}`,
      tokenOf("not-a-uuid"),
      btoa(`v2:${MOCK_IDS.runningSandbox}`),
    ]) {
      expect(
        await codeOf(client.listSandboxes({ organizationId, pageToken })),
      ).toBe(Code.InvalidArgument);
    }
  });

  test("still checks the membership of the organization", async () => {
    const factory = createMockTransportFactory();
    // Positive control: the member of Acme lists the seeded live sandboxes.
    const member = createClient(SandboxService, factory(MOCK_USER));
    expect(
      (await member.listSandboxes({ organizationId })).sandboxes,
    ).toHaveLength(3);
    // The organization exists, but this caller is not one of its members.
    const nonmember = createClient(SandboxService, factory(NONMEMBER));
    expect(await codeOf(nonmember.listSandboxes({ organizationId }))).toBe(
      Code.NotFound,
    );
    // An unknown organization is also not found.
    expect(
      await codeOf(
        member.listSandboxes({
          organizationId: "0193a000-0000-7000-8000-0000000000f0",
        }),
      ),
    ).toBe(Code.NotFound);
  });
});

describe("mock snapshot list filters and paging", () => {
  async function withSnapshots() {
    const transport = createMockTransport();
    const client = createClient(SnapshotService, transport);
    // The seeded snapshot and this one are both from the running sandbox on
    // build-box, so the device filter of studio-mac matches neither.
    const created = await client.createSnapshot({
      organizationId,
      sandboxId: MOCK_IDS.runningSandbox,
    });
    return { client, created: created.snapshot! };
  }

  test("filters by sandbox, by device and by both", async () => {
    const { client, created } = await withSnapshots();
    const ids = async (filter: { sandboxId?: string; deviceId?: string }) =>
      (await client.listSnapshots({ organizationId, ...filter })).snapshots.map(
        (s) => s.snapshotId,
      );
    expect(await ids({})).toEqual([MOCK_IDS.snapshot, created.snapshotId]);
    expect(await ids({ sandboxId: MOCK_IDS.runningSandbox })).toEqual([
      MOCK_IDS.snapshot,
      created.snapshotId,
    ]);
    expect(await ids({ sandboxId: MOCK_IDS.pausedSandbox })).toEqual([]);
    expect(await ids({ deviceId: MOCK_IDS.buildBox })).toEqual([
      MOCK_IDS.snapshot,
      created.snapshotId,
    ]);
    expect(await ids({ deviceId: MOCK_IDS.studioMac })).toEqual([]);
    expect(
      await ids({
        sandboxId: MOCK_IDS.runningSandbox,
        deviceId: MOCK_IDS.studioMac,
      }),
    ).toEqual([]);
    expect(
      await ids({
        sandboxId: MOCK_IDS.runningSandbox,
        deviceId: MOCK_IDS.buildBox,
      }),
    ).toEqual([MOCK_IDS.snapshot, created.snapshotId]);
    // Both snapshots match the device, so only the sandbox filter rejects them.
    expect(
      await ids({
        sandboxId: MOCK_IDS.pausedSandbox,
        deviceId: MOCK_IDS.buildBox,
      }),
    ).toEqual([]);
  });

  test("pages in ascending ID order and ends with an empty page after a full one", async () => {
    const { client, created } = await withSnapshots();
    const first = await client.listSnapshots({ organizationId, pageSize: 1 });
    expect(first.snapshots.map((s) => s.snapshotId)).toEqual([
      MOCK_IDS.snapshot,
    ]);
    expect(first.nextPageToken).toBe(tokenOf(MOCK_IDS.snapshot));
    const second = await client.listSnapshots({
      organizationId,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    expect(second.snapshots.map((s) => s.snapshotId)).toEqual([
      created.snapshotId,
    ]);
    expect(second.nextPageToken).toBe(tokenOf(created.snapshotId));
    const third = await client.listSnapshots({
      organizationId,
      pageSize: 1,
      pageToken: second.nextPageToken,
    });
    expect(third.snapshots).toHaveLength(0);
    expect(third.nextPageToken).toBe("");
    const short = await client.listSnapshots({ organizationId, pageSize: 5 });
    expect(short.snapshots).toHaveLength(2);
    expect(short.nextPageToken).toBe("");
  });

  test("rejects a negative page size and a malformed token", async () => {
    const client = createClient(SnapshotService, createMockTransport());
    expect(
      await codeOf(client.listSnapshots({ organizationId, pageSize: -1 })),
    ).toBe(Code.InvalidArgument);
    expect(
      await codeOf(
        client.listSnapshots({ organizationId, pageToken: "unknown" }),
      ),
    ).toBe(Code.InvalidArgument);
  });

  test("still checks the membership of the organization", async () => {
    const factory = createMockTransportFactory();
    // Positive control: the member of Acme lists the seeded snapshot.
    const member = createClient(SnapshotService, factory(MOCK_USER));
    expect(
      (await member.listSnapshots({ organizationId })).snapshots,
    ).toHaveLength(1);
    // The organization exists, but this caller is not one of its members.
    const nonmember = createClient(SnapshotService, factory(NONMEMBER));
    expect(await codeOf(nonmember.listSnapshots({ organizationId }))).toBe(
      Code.NotFound,
    );
    // An unknown organization is also not found.
    expect(
      await codeOf(
        member.listSnapshots({
          organizationId: "0193a000-0000-7000-8000-0000000000f0",
        }),
      ),
    ).toBe(Code.NotFound);
  });
});

describe("mock device list paging", () => {
  test("pages devices in ID order and applies the state filter before the page boundary", async () => {
    const client = createClient(
      DeviceService,
      createMockTransport({ extraDevices: 199 }),
    );
    const first = await client.listDevices({ organizationId, pageSize: 200 });
    const firstIds = first.devices.map((d) => d.deviceId);
    expect(firstIds).toHaveLength(200);
    expect(firstIds).toEqual([...firstIds].sort());
    expect(first.nextPageToken).toBe(tokenOf(firstIds.at(-1)!));
    const last = await client.listDevices({
      organizationId,
      pageSize: 200,
      pageToken: first.nextPageToken,
    });
    expect(last.devices.map((d) => d.name)).toEqual(["Device 201"]);
    expect(last.nextPageToken).toBe("");

    const online = { organizationId, pageSize: 200, state: DeviceState.ONLINE };
    const full = await client.listDevices(online);
    expect(full.devices).toHaveLength(200);
    expect(full.devices.every((d) => d.state === DeviceState.ONLINE)).toBe(
      true,
    );
    expect(full.nextPageToken).toBe(tokenOf(last.devices[0]!.deviceId));
    const empty = await client.listDevices({
      ...online,
      pageToken: full.nextPageToken,
    });
    expect(empty.devices).toHaveLength(0);
    expect(empty.nextPageToken).toBe("");
  });
});

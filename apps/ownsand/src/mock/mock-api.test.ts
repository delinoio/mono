// SPDX-License-Identifier: Apache-2.0
import { clone, type MessageInitShape } from "@bufbuild/protobuf";
import { type Timestamp, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  BillingAccountRole,
  BillingMeter,
  BillingPhase,
  BillingService,
} from "@delino/ownsand-protos/v1/billing_pb";
import {
  AgentUpdateState,
  AgentVersionPolicyMode,
  ApiKeyState,
  Arch,
  BaseImage,
  BillingReason,
  DeviceState,
  EnrollmentTokenState,
  ErrorDetailSchema,
  GuestOs,
  HostOs,
  NetworkMode,
  Role,
  SandboxEndReason,
  SandboxState,
  SnapshotExportState,
} from "@delino/ownsand-protos/v1/common_pb";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import {
  PlacementSchema,
  SandboxSchema,
  type SandboxSource,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { MAX_INT64 } from "../forms.ts";
import { uuidV7 } from "../uuid.ts";
import {
  createMockTransport,
  createMockTransportFactory,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
  MockBillingState,
  type MockBillingAccount,
  MOCK_BILLING_ACCOUNTS,
} from "./mock-api.ts";
import { walkFixturePages } from "./walk-fixture-pages.ts";

describe("mock read UUID case variants", () => {
  const organizationId = MOCK_IDS.acme;
  const sandboxId = MOCK_IDS.runningSandbox;
  const upperOrganizationId = organizationId.toUpperCase();
  const upperSandboxId = sandboxId.toUpperCase();
  const missingId = "0193A000-0000-7000-8000-0000000000FF";
  const missingOrganization = {
    code: Code.NotFound,
    rawMessage: "organization not found",
  };

  test("returns the same organization and caller role for both spellings", async () => {
    const client = createClient(OrganizationService, createMockTransport());
    const lower = await client.getOrganization({ organizationId });
    expect(lower.organization).toMatchObject({
      organizationId,
      callerRole: Role.OWNER,
    });
    await expect(
      client.getOrganization({ organizationId: upperOrganizationId }),
    ).resolves.toEqual(lower);
  });

  test("returns the same sandbox when either or both IDs use uppercase", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const lower = await client.getSandbox({ organizationId, sandboxId });
    expect(lower.sandbox).toMatchObject({ organizationId, sandboxId });

    for (const request of [
      { organizationId: upperOrganizationId, sandboxId },
      { organizationId, sandboxId: upperSandboxId },
      { organizationId: upperOrganizationId, sandboxId: upperSandboxId },
    ]) {
      await expect(client.getSandbox(request)).resolves.toEqual(lower);
    }
  });

  test("pauses, resumes and deletes a sandbox addressed with uppercase IDs", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const request = {
      organizationId: upperOrganizationId,
      sandboxId: upperSandboxId,
    };

    const paused = await client.pauseSandbox(request);
    expect(paused.sandbox).toMatchObject({
      sandboxId,
      state: SandboxState.PAUSED,
    });
    expect((await client.resumeSandbox(request)).sandbox?.state).toBe(
      SandboxState.RUNNING,
    );
    expect((await client.deleteSandbox(request)).sandbox).toMatchObject({
      sandboxId,
      state: SandboxState.DELETED,
    });
  });

  test("lists sandboxes for an uppercase organization and device ID", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const lower = await client.listSandboxes({
      organizationId,
      deviceId: MOCK_IDS.buildBox,
    });
    expect(lower.sandboxes.length).toBeGreaterThan(0);
    await expect(
      client.listSandboxes({
        organizationId: upperOrganizationId,
        deviceId: MOCK_IDS.buildBox.toUpperCase(),
      }),
    ).resolves.toEqual(lower);
  });

  test("returns identical members and pagination data for both spellings", async () => {
    const client = createClient(MemberService, createMockTransport());
    const lower = await client.listMembers({ organizationId });
    expect(lower.members.length).toBeGreaterThan(0);
    await expect(
      client.listMembers({ organizationId: upperOrganizationId }),
    ).resolves.toEqual(lower);
    const paged = await client.listMembers({ organizationId, pageSize: 1 });
    expect(paged.nextPageToken).not.toBe("");
    await expect(
      client.listMembers({
        organizationId: upperOrganizationId,
        pageSize: 1,
      }),
    ).resolves.toEqual(paged);
  });

  test("keeps not found for unknown and nonmember organizations on ListMembers", async () => {
    await expect(
      createClient(MemberService, createMockTransport()).listMembers({
        organizationId: missingId,
      }),
    ).rejects.toMatchObject(missingOrganization);
    await expect(
      createClient(
        MemberService,
        createMockTransport({ userId: "user-outside-acme" }),
      ).listMembers({ organizationId: upperOrganizationId }),
    ).rejects.toMatchObject(missingOrganization);
  });

  test("retains not found responses for missing UUIDs", async () => {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const sandboxes = createClient(SandboxService, transport);

    await expect(
      organizations.getOrganization({ organizationId: missingId }),
    ).rejects.toMatchObject(missingOrganization);
    await expect(
      sandboxes.getSandbox({
        organizationId: missingId,
        sandboxId: upperSandboxId,
      }),
    ).rejects.toMatchObject(missingOrganization);
    await expect(
      sandboxes.getSandbox({
        organizationId: upperOrganizationId,
        sandboxId: missingId,
      }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "sandbox not found",
    });
  });

  test("requires organization membership for both reads", async () => {
    const transport = createMockTransport({ userId: "user-outside-acme" });
    const organizations = createClient(OrganizationService, transport);
    const sandboxes = createClient(SandboxService, transport);

    await expect(
      organizations.getOrganization({ organizationId: upperOrganizationId }),
    ).rejects.toMatchObject(missingOrganization);
    await expect(
      sandboxes.getSandbox({
        organizationId: upperOrganizationId,
        sandboxId: upperSandboxId,
      }),
    ).rejects.toMatchObject(missingOrganization);
  });
});

describe("mock device UUID case variants", () => {
  const organizationId = MOCK_IDS.acme;
  const deviceId = MOCK_IDS.buildBox;
  const upperDeviceId = deviceId.toUpperCase();
  const missingId = "0193A000-0000-7000-8000-0000000000FF";

  test("getDevice returns the same device for both spellings", async () => {
    const client = createClient(DeviceService, createMockTransport());
    const lower = await client.getDevice({ organizationId, deviceId });
    expect(lower.device).toMatchObject({ deviceId });
    await expect(
      client.getDevice({ organizationId, deviceId: upperDeviceId }),
    ).resolves.toEqual(lower);
  });

  test("replaceDeviceLimits and removeDevice accept an uppercase device ID", async () => {
    const client = createClient(
      DeviceService,
      createMockTransport({ userId: "user-admin-jun" }),
    );
    const { device } = await client.replaceDeviceLimits({
      organizationId,
      deviceId: upperDeviceId,
      limits: {
        vcpuCount: 2,
        memoryMib: 1024n,
        diskGib: 10n,
        vcpuOvercommitPercent: 100,
      },
    });
    expect(device).toMatchObject({ deviceId });
    const removed = await client.removeDevice({
      organizationId,
      deviceId: upperDeviceId,
    });
    expect(removed.device).toMatchObject({
      deviceId,
      state: DeviceState.REMOVED,
    });
  });

  test("keeps not found for an absent device and a wrong organization", async () => {
    const client = createClient(DeviceService, createMockTransport());
    await expect(
      client.getDevice({ organizationId, deviceId: missingId }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "device not found",
    });
    await expect(
      client.getDevice({ organizationId: missingId, deviceId: upperDeviceId }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "organization not found",
    });
  });
});

describe("mock template deletion", () => {
  const organizationId = MOCK_IDS.acme;
  const unknownTemplateId = "0193a000-0000-7000-8000-0000000000ff";
  const missingTemplate = {
    code: Code.NotFound,
    rawMessage: "template not found",
  };

  test("rejects an unknown template without changing the list", async () => {
    const client = createClient(SnapshotService, createMockTransport());
    const before = await client.listTemplates({ organizationId });

    await expect(
      client.deleteTemplate({ organizationId, templateId: unknownTemplateId }),
    ).rejects.toMatchObject(missingTemplate);

    expect(await client.listTemplates({ organizationId })).toEqual(before);
  });

  test("removes only the requested template and keeps its snapshot", async () => {
    const client = createClient(
      SnapshotService,
      createMockTransport({ extraTemplates: 1 }),
    );
    const { templates } = await client.listTemplates({ organizationId });
    expect(templates).toHaveLength(2);
    const request = { organizationId, templateId: MOCK_IDS.template };
    const remaining = templates.filter(
      (t) => t.templateId !== request.templateId,
    );

    expect(await client.deleteTemplate(request)).toEqual({
      $typeName: "delino.ownsand.v1.DeleteTemplateResponse",
    });
    expect(remaining).toHaveLength(1);
    expect((await client.listTemplates({ organizationId })).templates).toEqual(
      remaining,
    );
    expect(
      (
        await client.getSnapshot({
          organizationId,
          snapshotId: MOCK_IDS.snapshot,
        })
      ).snapshot?.snapshotId,
    ).toBe(MOCK_IDS.snapshot);

    await expect(client.deleteTemplate(request)).rejects.toMatchObject(
      missingTemplate,
    );
    expect((await client.listTemplates({ organizationId })).templates).toEqual(
      remaining,
    );
  });

  test.each([MOCK_IDS.template, unknownTemplateId])(
    "checks membership before looking up template %s",
    async (templateId) => {
      const client = createClient(
        SnapshotService,
        createMockTransport({ userId: "user-outside-acme" }),
      );
      await expect(
        client.deleteTemplate({ organizationId, templateId }),
      ).rejects.toMatchObject({
        code: Code.NotFound,
        rawMessage: "organization not found",
      });
    },
  );
});

describe("mock agent version policy", () => {
  afterEach(() => {
    rs.useRealTimers();
  });

  test.each([
    ["omitted mode", {}],
    ["unspecified mode", { mode: AgentVersionPolicyMode.UNSPECIFIED }],
    ["unknown mode", { mode: 999 as AgentVersionPolicyMode }],
    [
      "a version with FOLLOW_DEFAULT",
      { mode: AgentVersionPolicyMode.FOLLOW_DEFAULT, pinnedVersion: "1.4.3" },
    ],
    [
      "a version with HOLD",
      { mode: AgentVersionPolicyMode.HOLD, pinnedVersion: " " },
    ],
  ] as const)(
    "rejects %s and preserves the saved policy",
    async (_, invalid) => {
      rs.useFakeTimers();
      const savedAt = Date.UTC(2026, 0, 1);
      rs.setSystemTime(savedAt);
      const client = createClient(
        DeviceService,
        createMockTransport({ userId: "user-admin-jun" }),
      );
      const request = { organizationId: MOCK_IDS.acme };
      const { policy } = await client.updateAgentVersionPolicy({
        ...request,
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: "1.4.2",
      });
      expect(policy).toMatchObject({
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: "1.4.2",
        updateTime: timestampFromMs(savedAt),
        updatedBy: { id: "user-admin-jun" },
      });

      rs.setSystemTime(savedAt + 1000);
      await expect(
        client.updateAgentVersionPolicy({ ...request, ...invalid }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
      expect((await client.getAgentVersionPolicy(request)).policy).toEqual(
        policy,
      );
    },
  );

  test("never returns an earlier update time after a backward clock step", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    const savedAt = Date.UTC(2026, 0, 1, 12);
    rs.setSystemTime(savedAt);
    const client = createClient(DeviceService, createMockTransport());
    const request = { organizationId: MOCK_IDS.acme };
    await client.updateAgentVersionPolicy({
      ...request,
      mode: AgentVersionPolicyMode.PIN,
      pinnedVersion: "1.4.2",
    });

    rs.setSystemTime(savedAt - 3_600_000);
    const { policy } = await client.updateAgentVersionPolicy({
      ...request,
      mode: AgentVersionPolicyMode.HOLD,
    });
    expect(policy).toMatchObject({
      mode: AgentVersionPolicyMode.HOLD,
      pinnedVersion: "",
      updateTime: timestampFromMs(savedAt),
    });
    expect((await client.getAgentVersionPolicy(request)).policy).toEqual(
      policy,
    );

    rs.setSystemTime(savedAt + 1000);
    const later = await client.updateAgentVersionPolicy({
      ...request,
      mode: AgentVersionPolicyMode.FOLLOW_DEFAULT,
    });
    expect(later.policy?.updateTime).toEqual(timestampFromMs(savedAt + 1000));
  });

  test.each([
    ["ASCII", "v".repeat(64), "v".repeat(65)],
    ["multibyte", "a" + "界".repeat(21), "界".repeat(22)],
  ])(
    "saves a 64-byte %s pin and preserves it after rejecting a longer pin",
    async (_, pinnedVersion, oversizedVersion) => {
      rs.useFakeTimers();
      const savedAt = Date.UTC(2026, 0, 1);
      rs.setSystemTime(savedAt);
      const client = createClient(
        DeviceService,
        createMockTransport({ userId: "user-admin-jun" }),
      );
      const request = { organizationId: MOCK_IDS.acme };
      const pin = { ...request, mode: AgentVersionPolicyMode.PIN };
      const { policy } = await client.updateAgentVersionPolicy({
        ...pin,
        pinnedVersion,
      });
      expect(policy).toMatchObject({
        ...pin,
        pinnedVersion,
        updateTime: timestampFromMs(savedAt),
        updatedBy: { id: "user-admin-jun" },
      });
      expect((await client.getAgentVersionPolicy(request)).policy).toEqual(
        policy,
      );

      rs.setSystemTime(savedAt + 1000);
      await expect(
        client.updateAgentVersionPolicy({
          ...pin,
          pinnedVersion: oversizedVersion,
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "invalid pinned_version: a version is required for PIN",
      });
      expect((await client.getAgentVersionPolicy(request)).policy).toEqual(
        policy,
      );
    },
  );

  test.each([
    ["space", " "],
    ["tab", "\t"],
    ["carriage return", "\r"],
    ["line feed", "\n"],
  ])(
    "rejects a pin with an embedded %s and preserves the policy",
    async (_, whitespace) => {
      rs.useFakeTimers();
      const savedAt = Date.UTC(2026, 0, 1);
      rs.setSystemTime(savedAt);
      const client = createClient(
        DeviceService,
        createMockTransport({ userId: "user-admin-jun" }),
      );
      const request = { organizationId: MOCK_IDS.acme };
      const pin = { ...request, mode: AgentVersionPolicyMode.PIN };
      const { policy } = await client.updateAgentVersionPolicy({
        ...pin,
        pinnedVersion: "1.4.2",
      });
      expect(policy).toMatchObject({
        ...pin,
        pinnedVersion: "1.4.2",
        updateTime: timestampFromMs(savedAt),
        updatedBy: { id: "user-admin-jun" },
      });

      rs.setSystemTime(savedAt + 1000);
      await expect(
        client.updateAgentVersionPolicy({
          ...pin,
          pinnedVersion: `1.${whitespace}4.2`,
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "invalid pinned_version: a version is required for PIN",
      });
      expect((await client.getAgentVersionPolicy(request)).policy).toEqual(
        policy,
      );
    },
  );

  // The control plane rejects only an empty version, more than 64 bytes, the
  // four ASCII whitespace characters and a NUL byte; it does not trim.
  test.each([
    ["a NUL-only pin", "\u0000"],
    ["a pin with an embedded NUL", "1.4\u0000.2"],
  ])("rejects %s and preserves the policy", async (_, pinnedVersion) => {
    const client = createClient(
      DeviceService,
      createMockTransport({ userId: "user-admin-jun" }),
    );
    const request = { organizationId: MOCK_IDS.acme };
    const pin = { ...request, mode: AgentVersionPolicyMode.PIN };
    const { policy } = await client.updateAgentVersionPolicy({
      ...pin,
      pinnedVersion: "1.4.2",
    });

    await expect(
      client.updateAgentVersionPolicy({ ...pin, pinnedVersion }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid pinned_version: must not contain a NUL byte",
    });
    expect((await client.getAgentVersionPolicy(request)).policy).toEqual(
      policy,
    );
  });

  test.each([
    ["an ordinary version", "1.4.3"],
    ["a no-break-space-only version", "\u00a0"],
    ["a version with a trailing no-break space", "1.4.3\u00a0"],
  ])("accepts %s and saves its exact text", async (_, pinnedVersion) => {
    const client = createClient(
      DeviceService,
      createMockTransport({ userId: "user-admin-jun" }),
    );
    const request = { organizationId: MOCK_IDS.acme };
    const { policy } = await client.updateAgentVersionPolicy({
      ...request,
      mode: AgentVersionPolicyMode.PIN,
      pinnedVersion,
    });
    expect(policy).toMatchObject({
      mode: AgentVersionPolicyMode.PIN,
      pinnedVersion,
    });
    expect(
      (await client.getAgentVersionPolicy(request)).policy?.pinnedVersion,
    ).toBe(pinnedVersion);
  });
});

describe("mock device limit updates", () => {
  const request = {
    organizationId: MOCK_IDS.acme,
    deviceId: MOCK_IDS.buildBox,
  };
  const limits = { vcpuCount: 0, memoryMib: 0n, diskGib: 0n };

  test.each([
    { field: "vcpu_count", limits: { memoryMib: 0n, diskGib: 0n } },
    { field: "memory_mib", limits: { vcpuCount: 0, diskGib: 0n } },
    { field: "disk_gib", limits: { vcpuCount: 0, memoryMib: 0n } },
  ])(
    "requires explicit $field in preservation mode",
    async ({ field, limits }) => {
      const client = createClient(DeviceService, createMockTransport());
      await expect(
        client.replaceDeviceLimits({
          ...request,
          limits,
          preserveVcpuOvercommit: true,
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: `limits.${field} is required`,
      });
    },
  );

  test.each([0, 150])(
    "rejects an explicit percentage of %i in preservation mode",
    async (percent) => {
      const client = createClient(DeviceService, createMockTransport());
      const before = await client.getDevice(request);
      await expect(
        client.replaceDeviceLimits({
          ...request,
          limits: { ...limits, vcpuOvercommitPercent: percent },
          preserveVcpuOvercommit: true,
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage:
          "limits.vcpu_overcommit_percent must be omitted when preserve_vcpu_overcommit is true",
      });
      expect(await client.getDevice(request)).toEqual(before);
    },
  );

  test("preserves the latest percentage and accepts explicit zero capacities", async () => {
    const client = createClient(DeviceService, createMockTransport());
    await expect(
      client.replaceDeviceLimits({ ...request, limits }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "limits.vcpu_overcommit_percent is required",
    });
    // The legacy request treats omitted capacities as zero.
    await expect(
      client.updateDeviceLimits({
        ...request,
        limits: { vcpuOvercommitPercent: 400 },
      }),
    ).resolves.toMatchObject({
      device: {
        limits: { ...limits, vcpuOvercommitPercent: 400 },
        effectiveVcpuLimit: 0,
        effectiveVcpuLimitCount: 0n,
      },
    });
    const { device } = await client.replaceDeviceLimits({
      ...request,
      limits: { ...limits, vcpuCount: 536870912 },
      preserveVcpuOvercommit: true,
    });
    expect(device).toMatchObject({
      limits: {
        vcpuCount: 536870912,
        memoryMib: 0n,
        diskGib: 0n,
        vcpuOvercommitPercent: 400,
      },
      effectiveVcpuLimit: 2147483647,
      effectiveVcpuLimitCount: 2147483648n,
    });
    expect((await client.getDevice(request)).device).toEqual(device);

    await expect(
      client.replaceDeviceLimits({
        ...request,
        limits,
        preserveVcpuOvercommit: true,
      }),
    ).resolves.toMatchObject({
      device: { limits: { ...limits, vcpuOvercommitPercent: 400 } },
    });
  });

  test("requires admin permission before validating a preservation request", async () => {
    const client = createClient(
      DeviceService,
      createMockTransport({ userId: "user-member-ada" }),
    );
    await expect(
      client.replaceDeviceLimits({ ...request, preserveVcpuOvercommit: true }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
  });
});

describe("mock device list", () => {
  const organizationId = MOCK_IDS.acme;
  const removalTime = Date.UTC(2026, 0, 1);

  afterEach(() => {
    rs.useRealTimers();
  });

  test("lists every seeded device before any removal", async () => {
    const client = createClient(DeviceService, createMockTransport());
    const { devices } = await client.listDevices({ organizationId });
    const ids = devices.map((d) => d.deviceId);
    expect(ids).toContain(MOCK_IDS.buildBox);
    expect(ids).toContain(MOCK_IDS.studioMac);
  });

  test("returns the same scrubbed tombstone from remove, get and filtered list", async () => {
    const client = createClient(
      DeviceService,
      createMockTransport({ userId: "user-admin-jun" }),
    );
    const request = { organizationId, deviceId: MOCK_IDS.buildBox };
    const { device: before } = await client.getDevice(request);
    expect(before).toMatchObject({
      name: "build-box-1",
      hostOs: HostOs.LINUX,
      arch: Arch.AMD64,
      agentVersion: "1.4.2",
      updateState: AgentUpdateState.UP_TO_DATE,
      capabilities: { logicalCpuCount: 32 },
      limits: { vcpuCount: 16, vcpuOvercommitPercent: 150 },
      effectiveVcpuLimit: 24,
      effectiveVcpuLimitCount: 24n,
      allocation: { vcpuTotalCount: 10n },
    });
    expect(before?.createTime).toBeDefined();
    expect(before?.lastSeenTime).toBeDefined();
    const studio = await client.getDevice({
      organizationId,
      deviceId: MOCK_IDS.studioMac,
    });
    expect(studio.device).toMatchObject({
      name: "studio-mac",
      capabilities: { logicalCpuCount: 12 },
    });

    const { device: tombstone } = await client.removeDevice(request);
    expect(tombstone).toMatchObject({
      deviceId: before?.deviceId,
      organizationId: before?.organizationId,
      createTime: before?.createTime,
      state: DeviceState.REMOVED,
      name: "",
      hostOs: HostOs.UNSPECIFIED,
      arch: Arch.UNSPECIFIED,
      agentVersion: "",
      updateState: AgentUpdateState.UNSPECIFIED,
      limits: {
        vcpuCount: 0,
        memoryMib: 0n,
        diskGib: 0n,
        vcpuOvercommitPercent: 100,
      },
      effectiveVcpuLimit: 0,
      effectiveVcpuLimitCount: 0n,
      allocation: {
        vcpuCount: 0,
        vcpuTotalCount: 0n,
        memoryMib: 0n,
        diskGib: 0n,
        macosGuestCount: 0,
      },
    });
    expect(tombstone?.capabilities).toBeUndefined();
    expect(tombstone?.lastSeenTime).toBeUndefined();
    expect(tombstone?.pendingIdleSince).toBeUndefined();
    expect((await client.getDevice(request)).device).toEqual(tombstone);
    const removed = await client.listDevices({
      organizationId,
      state: DeviceState.REMOVED,
    });
    expect(removed.devices).toEqual([tombstone]);

    const { devices } = await client.listDevices({ organizationId });
    expect(devices).toEqual([studio.device]);
  });

  test("rejects both limits updates on a removed device", async () => {
    const client = createClient(
      DeviceService,
      createMockTransport({ userId: "user-admin-jun" }),
    );
    const request = { organizationId, deviceId: MOCK_IDS.buildBox };
    const { device } = await client.removeDevice(request);
    const limits = {
      vcpuCount: 4,
      memoryMib: 2048n,
      diskGib: 20n,
      vcpuOvercommitPercent: 125,
    };

    await expect(
      client.updateDeviceLimits({ ...request, limits }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
    });
    await expect(
      client.replaceDeviceLimits({ ...request, limits }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
    });
    expect((await client.getDevice(request)).device).toEqual(device);
  });

  test.each([DeviceState.UNSPECIFIED, 999 as DeviceState, -1 as DeviceState])(
    "rejects invalid device state %s",
    async (state) => {
      const client = createClient(DeviceService, createMockTransport());
      const error = await client
        .listDevices({ organizationId, state })
        .catch((e: unknown) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect((error as ConnectError).code).toBe(Code.InvalidArgument);
      expect((error as ConnectError).rawMessage).toBe(
        "invalid state: must be a device state",
      );
    },
  );

  test.each([
    { state: DeviceState.ONLINE, ids: [MOCK_IDS.buildBox] },
    { state: DeviceState.OFFLINE, ids: [MOCK_IDS.studioMac] },
    { state: DeviceState.REMOVED, ids: [] },
  ])("lists devices for valid state $state", async ({ state, ids }) => {
    const client = createClient(DeviceService, createMockTransport());
    const { devices, nextPageToken } = await client.listDevices({
      organizationId,
      state,
    });
    expect(devices.map((d) => d.deviceId)).toEqual(ids);
    expect(nextPageToken).toBe("");
  });

  test("still returns a removed device and ends its sandboxes", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(removalTime);
    const transport = createMockTransport({ userId: "user-admin-jun" });
    const devices = createClient(DeviceService, transport);
    const sandboxes = createClient(SandboxService, transport);
    const before = await sandboxes.listSandboxes({ organizationId });
    const onDevice = before.sandboxes.filter(
      (s) =>
        s.deviceId === MOCK_IDS.buildBox && s.state !== SandboxState.DELETED,
    );
    expect(onDevice.length).toBeGreaterThan(1);
    for (const sandbox of onDevice) {
      expect(sandbox.endTime).toBeUndefined();
    }

    await devices.removeDevice({ organizationId, deviceId: MOCK_IDS.buildBox });

    const { device } = await devices.getDevice({
      organizationId,
      deviceId: MOCK_IDS.buildBox,
    });
    expect(device?.state).toBe(DeviceState.REMOVED);
    for (const s of onDevice) {
      const { sandbox } = await sandboxes.getSandbox({
        organizationId,
        sandboxId: s.sandboxId,
      });
      expect(sandbox?.state).toBe(SandboxState.DELETED);
      expect(sandbox?.endReason).toBe(SandboxEndReason.DEVICE_REMOVED);
      expect(sandbox?.endTime).toEqual(timestampFromMs(removalTime));
    }
  });

  test("clears the last known state when removing an unreachable sandbox's device", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(removalTime);
    const transport = createMockTransport({ userId: "user-admin-jun" });
    const devices = createClient(DeviceService, transport);
    const sandboxes = createClient(SandboxService, transport);
    const sandboxId = MOCK_IDS.unreachableSandbox;
    const request = { organizationId, sandboxId };
    const { sandbox: before } = await sandboxes.getSandbox(request);
    expect(before?.state).toBe(SandboxState.UNREACHABLE);
    expect(before?.lastKnownState).toBe(SandboxState.RUNNING);

    await devices.removeDevice({
      organizationId,
      deviceId: MOCK_IDS.studioMac,
    });

    const { sandbox } = await sandboxes.getSandbox(request);
    const { sandboxes: includeEnded } = await sandboxes.listSandboxes({
      organizationId,
      includeEnded: true,
    });
    const { sandboxes: onlyDeleted } = await sandboxes.listSandboxes({
      organizationId,
      state: SandboxState.DELETED,
    });
    for (const ended of [
      sandbox,
      includeEnded.find((s) => s.sandboxId === sandboxId),
      onlyDeleted.find((s) => s.sandboxId === sandboxId),
    ]) {
      expect(ended?.state).toBe(SandboxState.DELETED);
      expect(ended?.endReason).toBe(SandboxEndReason.DEVICE_REMOVED);
      expect(ended?.endTime).toEqual(timestampFromMs(removalTime));
      expect(ended?.lastKnownState).toBeUndefined();
    }
    const defaults = await sandboxes.listSandboxes({ organizationId });
    expect(defaults.sandboxes.some((s) => s.sandboxId === sandboxId)).toBe(
      false,
    );
  });

  test("preserves an already deleted sandbox and a sandbox on another device", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(removalTime - 1000);
    const transport = createMockTransport({ userId: "user-admin-jun" });
    const devices = createClient(DeviceService, transport);
    const sandboxes = createClient(SandboxService, transport);
    const deleted = { organizationId, sandboxId: MOCK_IDS.runningSandbox };
    const other = { organizationId, sandboxId: MOCK_IDS.unreachableSandbox };
    const { sandbox: alreadyDeleted } = await sandboxes.deleteSandbox(deleted);
    expect(alreadyDeleted?.endTime).toEqual(
      timestampFromMs(removalTime - 1000),
    );
    const unaffected = await sandboxes.getSandbox(other);

    rs.setSystemTime(removalTime);
    await devices.removeDevice({ organizationId, deviceId: MOCK_IDS.buildBox });

    const { sandbox } = await sandboxes.getSandbox(deleted);
    expect(sandbox?.state).toBe(SandboxState.DELETED);
    expect(sandbox?.endReason).toBe(SandboxEndReason.DELETED_BY_CALLER);
    expect(sandbox?.endTime).toEqual(timestampFromMs(removalTime - 1000));
    const otherAfter = await sandboxes.getSandbox(other);
    expect(otherAfter.sandbox?.state).toBe(SandboxState.UNREACHABLE);
    expect(otherAfter.sandbox?.lastKnownState).toBe(SandboxState.RUNNING);
    expect(otherAfter).toEqual(unaffected);
  });
});

describe("mock sandbox pause and resume", () => {
  const organizationId = MOCK_IDS.acme;
  const methods = ["pauseSandbox", "resumeSandbox"] as const;

  test.each(methods)("%s rejects an unreachable sandbox", async (method) => {
    const client = createClient(SandboxService, createMockTransport());
    const request = { organizationId, sandboxId: MOCK_IDS.unreachableSandbox };
    const { sandbox } = await client.getSandbox(request);
    if (!sandbox) throw new Error("GetSandbox returned no sandbox");
    const before = clone(SandboxSchema, sandbox);
    expect(before.state).toBe(SandboxState.UNREACHABLE);
    expect(before.lastKnownState).toBe(SandboxState.RUNNING);

    await expect(client[method](request)).rejects.toMatchObject({
      code: Code.Unavailable,
      rawMessage: "the sandbox's device is offline",
    });

    expect((await client.getSandbox(request)).sandbox).toEqual(before);
  });

  test.each([
    { method: "pauseSandbox", message: "the sandbox is not running" },
    { method: "resumeSandbox", message: "the sandbox is not paused" },
  ] as const)(
    "$method rejects a deleted sandbox",
    async ({ method, message }) => {
      const client = createClient(SandboxService, createMockTransport());

      await expect(
        client[method]({ organizationId, sandboxId: MOCK_IDS.deletedSandbox }),
      ).rejects.toMatchObject({
        code: Code.FailedPrecondition,
        rawMessage: message,
      });
    },
  );

  test("pauses and resumes a sandbox idempotently", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const request = { organizationId, sandboxId: MOCK_IDS.runningSandbox };

    expect((await client.pauseSandbox(request)).sandbox?.state).toBe(
      SandboxState.PAUSED,
    );
    expect((await client.pauseSandbox(request)).sandbox?.state).toBe(
      SandboxState.PAUSED,
    );
    expect((await client.resumeSandbox(request)).sandbox?.state).toBe(
      SandboxState.RUNNING,
    );
    expect((await client.resumeSandbox(request)).sandbox?.state).toBe(
      SandboxState.RUNNING,
    );
  });
});

describe("mock createSnapshot source state", () => {
  const organizationId = MOCK_IDS.acme;

  test("rejects an unreachable sandbox without adding a snapshot", async () => {
    const snapshots = createClient(SnapshotService, createMockTransport());
    const before = await snapshots.listSnapshots({ organizationId });

    await expect(
      snapshots.createSnapshot({
        organizationId,
        sandboxId: MOCK_IDS.unreachableSandbox,
      }),
    ).rejects.toMatchObject({
      code: Code.Unavailable,
      rawMessage: "the sandbox's device is offline",
    });

    expect(
      (await snapshots.listSnapshots({ organizationId })).snapshots,
    ).toEqual(before.snapshots);
  });

  test("rejects a deleted sandbox as a failed precondition", async () => {
    const snapshots = createClient(SnapshotService, createMockTransport());

    await expect(
      snapshots.createSnapshot({
        organizationId,
        sandboxId: MOCK_IDS.deletedSandbox,
      }),
    ).rejects.toMatchObject({
      code: Code.FailedPrecondition,
      rawMessage: "the sandbox is not running or paused",
    });
  });

  test("snapshots running and paused sandboxes", async () => {
    const transport = createMockTransport();
    const sandboxes = createClient(SandboxService, transport);
    const snapshots = createClient(SnapshotService, transport);
    const sandboxId = MOCK_IDS.runningSandbox;

    const running = await snapshots.createSnapshot({
      organizationId,
      sandboxId,
    });
    expect(running.snapshot?.sourceSandboxId).toBe(sandboxId);
    await sandboxes.pauseSandbox({ organizationId, sandboxId });
    const paused = await snapshots.createSnapshot({
      organizationId,
      sandboxId,
    });
    expect(paused.snapshot?.sourceSandboxId).toBe(sandboxId);
  });
});

describe("mock idempotent createSandbox", () => {
  const organizationId = MOCK_IDS.acme;
  const createTime = Date.UTC(2026, 0, 1);
  const dayMs = 24 * 60 * 60 * 1000;
  const request = (idempotencyKey: string) => ({
    organizationId,
    idempotencyKey,
    source: {
      source: { case: "baseImage" as const, value: BaseImage.LINUX },
    },
    resources: { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
    labels: { team: "ci" },
  });

  afterEach(() => {
    rs.useRealTimers();
  });

  const timestampNs = ({ seconds, nanos }: Timestamp) =>
    seconds * 1_000_000_000n + BigInt(nanos);

  test.each([
    ["an empty network message", {}],
    ["an unspecified mode", { mode: NetworkMode.UNSPECIFIED }],
    ["an unknown mode", { mode: 99 }],
  ])(
    "%s is rejected before the key is consumed and a corrected request succeeds once",
    async (_name, network) => {
      const transport = createMockTransport();
      const devices = createClient(DeviceService, transport);
      const sandboxes = createClient(SandboxService, transport);
      const listRequest = { organizationId, includeEnded: true };
      const sandboxesBefore = await sandboxes.listSandboxes(listRequest);
      const devicesBefore = await devices.listDevices({ organizationId });

      const key = uuidV7();
      await expect(
        sandboxes.createSandbox({ ...request(key), network }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage:
          "invalid network.mode: must be NETWORK_MODE_OUTBOUND or NETWORK_MODE_NONE",
      });
      expect(await sandboxes.listSandboxes(listRequest)).toEqual(
        sandboxesBefore,
      );
      expect(await devices.listDevices({ organizationId })).toEqual(
        devicesBefore,
      );

      const corrected = {
        ...request(key),
        network: { mode: NetworkMode.OUTBOUND },
      };
      const first = await sandboxes.createSandbox(corrected);
      await expect(sandboxes.createSandbox(corrected)).resolves.toEqual(first);
      const after = await sandboxes.listSandboxes(listRequest);
      expect(after.sandboxes).toHaveLength(
        sandboxesBefore.sandboxes.length + 1,
      );
    },
  );

  const tooMany = Object.fromEntries(
    Array.from({ length: 33 }, (_, i) => [`k${i}`, "v"]),
  );
  test.each([
    ["33 entries", tooMany, "at most 32 entries"],
    ["an empty key", { "": "v" }, "keys must not be empty"],
    [
      "a 64-byte key",
      { ["k".repeat(64)]: "v" },
      "keys must be at most 63 bytes",
    ],
    [
      "a key of 32 two-byte characters",
      { ["\u00e9".repeat(32)]: "v" },
      "keys must be at most 63 bytes",
    ],
    [
      "a 256-byte value",
      { team: "v".repeat(256) },
      "values must be at most 255 bytes",
    ],
    [
      "a value of 128 two-byte characters",
      { team: "\u00e9".repeat(128) },
      "values must be at most 255 bytes",
    ],
    [
      "a NUL character in a key",
      { "a\u0000b": "v" },
      "keys must not contain a NUL byte",
    ],
    [
      "a NUL character in a value",
      { team: "a\u0000b" },
      "values must not contain a NUL byte",
    ],
  ])(
    "%s is rejected without echoing the labels, leaves no state and a corrected request succeeds once",
    async (_name, labels, rule) => {
      const transport = createMockTransport();
      const devices = createClient(DeviceService, transport);
      const sandboxes = createClient(SandboxService, transport);
      const listRequest = { organizationId, includeEnded: true };
      const sandboxesBefore = await sandboxes.listSandboxes(listRequest);
      const devicesBefore = await devices.listDevices({ organizationId });

      const key = uuidV7();
      const error = await sandboxes
        .createSandbox({ ...request(key), labels })
        .then(
          () => undefined,
          (e: unknown) => e,
        );
      expect(error).toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: `invalid labels: ${rule}`,
      });
      expect(await sandboxes.listSandboxes(listRequest)).toEqual(
        sandboxesBefore,
      );
      expect(await devices.listDevices({ organizationId })).toEqual(
        devicesBefore,
      );

      const corrected = { ...request(key), labels: { team: "ci" } };
      const first = await sandboxes.createSandbox(corrected);
      await expect(sandboxes.createSandbox(corrected)).resolves.toEqual(first);
      const after = await sandboxes.listSandboxes(listRequest);
      expect(after.sandboxes).toHaveLength(
        sandboxesBefore.sandboxes.length + 1,
      );
    },
  );

  test("invalid labels are rejected on a reserved key without changing the replay", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const key = uuidV7();
    const first = await client.createSandbox(request(key));
    await expect(
      client.createSandbox({ ...request(key), labels: { "": "v" } }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid labels: keys must not be empty",
    });
    await expect(client.createSandbox(request(key))).resolves.toEqual(first);
  });

  test.each([
    ["omitted labels", undefined],
    ["an empty map", {}],
    ["empty values", { a: "", b: "" }],
    [
      "32 entries",
      Object.fromEntries(Array.from({ length: 32 }, (_, i) => [`k${i}`, "v"])),
    ],
    ["a 63-byte key", { ["k".repeat(63)]: "v" }],
    ["a 255-byte value", { team: "v".repeat(255) }],
    [
      "a 31-character two-byte key plus one byte",
      { ["\u00e9".repeat(31) + "k"]: "v" },
    ],
    [
      "a 127-character two-byte value plus one byte",
      { team: "\u00e9".repeat(127) + "v" },
    ],
  ])("labels at the limit (%s) are accepted", async (_name, labels) => {
    const client = createClient(SandboxService, createMockTransport());
    const created = await client.createSandbox({
      ...request(uuidV7()),
      labels,
    });
    expect(created.sandbox?.labels).toEqual(labels ?? {});
  });

  test("reordered valid labels replay the original sandbox", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const key = uuidV7();
    const first = await client.createSandbox({
      ...request(key),
      labels: { team: "ci", env: "dev" },
    });
    const retry = await client.createSandbox({
      ...request(key),
      labels: { env: "dev", team: "ci" },
    });
    expect(retry.sandbox?.sandboxId).toBe(first.sandbox?.sandboxId);
  });

  test("charges each reservation once in device list and detail", async () => {
    const transport = createMockTransport();
    const devices = createClient(DeviceService, transport);
    const sandboxes = createClient(SandboxService, transport);
    const deviceId = MOCK_IDS.buildBox;
    const readAllocation = async () => {
      const { devices: list } = await devices.listDevices({ organizationId });
      for (const device of list) {
        const detail = await devices.getDevice({
          organizationId,
          deviceId: device.deviceId,
        });
        expect(detail.device?.allocation).toEqual(device.allocation);
      }
      return list.map((device) => device.allocation);
    };
    const before = await readAllocation();
    expect(before[0]).toMatchObject({
      vcpuTotalCount: 10n,
      memoryMib: 20480n,
      diskGib: 80n,
    });

    const params = {
      ...request(uuidV7()),
      placement: { deviceId },
      resources: {
        vcpuCount: 2147483647,
        memoryMib: 9007199254740993n,
        diskGib: 17n,
      },
    };
    const first = await sandboxes.createSandbox(params);
    const afterCreate = await readAllocation();
    expect(afterCreate[0]).toMatchObject({
      vcpuCount: 2147483647,
      vcpuTotalCount: 2147483657n,
      memoryMib: 9007199254761473n,
      diskGib: 97n,
    });
    expect(afterCreate[1]).toEqual(before[1]);

    await expect(sandboxes.createSandbox(params)).resolves.toEqual(first);
    expect(await readAllocation()).toEqual(afterCreate);

    const target = { organizationId, sandboxId: first.sandbox!.sandboxId };
    const deleted = await sandboxes.deleteSandbox(target);
    expect(await readAllocation()).toEqual(before);

    await expect(sandboxes.deleteSandbox(target)).resolves.toEqual(deleted);
    expect((await sandboxes.createSandbox(params)).sandbox).toEqual(
      deleted.sandbox,
    );
    expect(await readAllocation()).toEqual(before);

    await sandboxes.deleteSandbox({
      organizationId,
      sandboxId: MOCK_IDS.pausedSandbox,
    });
    const afterSeedDelete = await readAllocation();
    expect(afterSeedDelete[0]).toMatchObject({
      vcpuTotalCount: 8n,
      memoryMib: 16384n,
      diskGib: 60n,
    });
    expect(afterSeedDelete[1]).toEqual(before[1]);
  });

  describe("device memory allocation at the int64 limit", () => {
    // The seeded build box allocates 20480 MiB, so this request fills the
    // allocated memory of the device up to exactly the int64 maximum.
    const exactMemoryMib = MAX_INT64 - 20480n;

    const setup = (devicePlacement?: { hostOs: HostOs }) => {
      const transport = createMockTransport(
        devicePlacement === undefined
          ? {}
          : { devicePlacement: { [MOCK_IDS.buildBox]: devicePlacement } },
      );
      const devices = createClient(DeviceService, transport);
      const sandboxes = createClient(SandboxService, transport);
      const snapshot = async () => {
        const { devices: list } = await devices.listDevices({
          organizationId,
        });
        const detail = await devices.getDevice({
          organizationId,
          deviceId: MOCK_IDS.buildBox,
        });
        const listed = list.find((d) => d.deviceId === MOCK_IDS.buildBox);
        expect(detail.device?.allocation).toEqual(listed?.allocation);
        const { sandboxes: rows } = await sandboxes.listSandboxes({
          organizationId,
        });
        return {
          memoryMib: detail.device?.allocation?.memoryMib,
          sandboxIds: rows.map((s) => s.sandboxId),
        };
      };
      const params = (key: string, memoryMib: bigint) => ({
        ...request(key),
        placement: { deviceId: MOCK_IDS.buildBox },
        resources: { vcpuCount: 1, memoryMib, diskGib: 10n },
      });
      return { sandboxes, snapshot, params };
    };

    test("rejects a create above the limit and keeps the key usable", async () => {
      const { sandboxes, snapshot, params } = setup();
      const before = await snapshot();
      const key = uuidV7();

      await expect(
        sandboxes.createSandbox(params(key, exactMemoryMib + 1n)),
      ).rejects.toMatchObject({
        code: Code.Unavailable,
        rawMessage: expect.stringContaining("allocated memory of the device"),
      });
      expect(await snapshot()).toEqual(before);

      // The rejected request bound no idempotency key, so the same key works
      // for another request.
      const created = await sandboxes.createSandbox(params(key, 1024n));
      expect(created.sandbox?.resources?.memoryMib).toBe(1024n);
    });

    test("accepts a create at exactly the limit, replays and deletes once", async () => {
      const { sandboxes, snapshot, params } = setup();
      const before = await snapshot();
      const create = params(uuidV7(), exactMemoryMib);

      const first = await sandboxes.createSandbox(create);
      const full = await snapshot();
      expect(full.memoryMib).toBe(MAX_INT64);

      await expect(sandboxes.createSandbox(create)).resolves.toEqual(first);
      expect(await snapshot()).toEqual(full);

      // The device is full now, so any other reservation overflows.
      await expect(
        sandboxes.createSandbox(params(uuidV7(), 1n)),
      ).rejects.toMatchObject({ code: Code.Unavailable });
      expect(await snapshot()).toEqual(full);

      const target = { organizationId, sandboxId: first.sandbox!.sandboxId };
      await sandboxes.deleteSandbox(target);
      await sandboxes.deleteSandbox(target);
      expect((await snapshot()).memoryMib).toBe(before.memoryMib);
    });

    test("counts the Windows 2 MiB rounding in the check", async () => {
      const { sandboxes, snapshot, params } = setup({
        hostOs: HostOs.WINDOWS,
      });
      const before = await snapshot();

      // An odd request rounds up to a whole 2 MiB unit, one above the limit.
      await expect(
        sandboxes.createSandbox(params(uuidV7(), exactMemoryMib)),
      ).rejects.toMatchObject({ code: Code.Unavailable });
      expect(await snapshot()).toEqual(before);

      // The next even request stays one MiB below the limit.
      await sandboxes.createSandbox(params(uuidV7(), exactMemoryMib - 1n));
      expect((await snapshot()).memoryMib).toBe(MAX_INT64 - 1n);
    });
  });

  test("keeps the full subsecond deadlines on replay", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(1_750_000_000_999);
    const client = createClient(SandboxService, createMockTransport());
    const idleTtl = { seconds: 0n, nanos: 500_000 };
    const maxTtl = { seconds: 0n, nanos: 500_000_000 };
    const params = { ...request(uuidV7()), idleTtl, maxTtl };
    const first = await client.createSandbox(params);
    const sandbox = first.sandbox!;

    expect(sandbox.idleTtl).toMatchObject(idleTtl);
    expect(sandbox.maxTtl).toMatchObject(maxTtl);
    expect(sandbox.idleDeadline).toMatchObject({
      seconds: 1_750_000_000n,
      nanos: 999_500_000,
    });
    expect(sandbox.maxDeadline).toMatchObject({
      seconds: 1_750_000_001n,
      nanos: 499_000_000,
    });
    const createdAt = timestampNs(sandbox.createTime!);
    expect(timestampNs(sandbox.idleDeadline!) - createdAt).toBe(500_000n);
    expect(timestampNs(sandbox.maxDeadline!) - createdAt).toBe(500_000_000n);

    rs.setSystemTime(Date.now() + 1_000);
    expect(await client.createSandbox(params)).toEqual(first);
  });

  test("uses one create time for equal TTLs under an advancing clock", async () => {
    let clock = createTime;
    const dateNow = rs.spyOn(Date, "now").mockImplementation(() => clock++);
    try {
      const client = createClient(SandboxService, createMockTransport());
      const ttl = { seconds: 1n };
      const { sandbox } = await client.createSandbox({
        ...request(uuidV7()),
        idleTtl: ttl,
        maxTtl: ttl,
      });

      expect(sandbox?.idleDeadline).toEqual(sandbox?.maxDeadline);
      expect(
        timestampNs(sandbox!.idleDeadline!) - timestampNs(sandbox!.createTime!),
      ).toBe(1_000_000_000n);
    } finally {
      dateNow.mockRestore();
    }
  });

  test("creates a sandbox without a maximum TTL", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const { sandbox } = await client.createSandbox({
      ...request(uuidV7()),
      idleTtl: { seconds: 604_800n },
      maxTtl: undefined,
    });

    expect(sandbox!.maxTtl).toBeUndefined();
    expect(sandbox!.maxDeadline).toBeUndefined();
    expect(
      timestampNs(sandbox!.idleDeadline!) - timestampNs(sandbox!.createTime!),
    ).toBe(604_800_000_000_000n);
  });

  test("accepts a maximum TTL of exactly seven days", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const { sandbox } = await client.createSandbox({
      ...request(uuidV7()),
      maxTtl: { seconds: 604_800n },
    });
    const createdAt = timestampNs(sandbox!.createTime!);

    expect(timestampNs(sandbox!.idleDeadline!) - createdAt).toBe(
      600_000_000_000n,
    );
    expect(timestampNs(sandbox!.maxDeadline!) - createdAt).toBe(
      604_800_000_000_000n,
    );
  });

  test.each([
    ["missing idle TTL", { idleTtl: undefined }],
    [
      "idle TTL above seven days without a maximum TTL",
      { idleTtl: { seconds: 604_800n, nanos: 1 }, maxTtl: undefined },
    ],
    ["zero idle TTL", { idleTtl: { seconds: 0n } }],
    ["zero maximum TTL", { maxTtl: { seconds: 0n } }],
    ["negative idle TTL", { idleTtl: { seconds: 0n, nanos: -1 } }],
    ["negative maximum TTL", { maxTtl: { seconds: -1n } }],
    ["mixed-sign duration", { idleTtl: { seconds: 600n, nanos: -1 } }],
    [
      "noncanonical duration",
      { maxTtl: { seconds: 600n, nanos: 1_000_000_000 } },
    ],
    [
      "duration out of protobuf range",
      { maxTtl: { seconds: 315_576_000_001n } },
    ],
    ["idle TTL above maximum", { idleTtl: { seconds: 3600n, nanos: 1 } }],
    [
      "maximum TTL above seven days",
      { maxTtl: { seconds: 604_800n, nanos: 1 } },
    ],
  ] as const)(
    "rejects %s without creating a sandbox or reserving its key",
    async (_, invalid) => {
      const client = createClient(SandboxService, createMockTransport());
      const params = request(uuidV7());
      const list = await client.listSandboxes({ organizationId });

      await expect(
        client.createSandbox({ ...params, ...invalid }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
      });
      expect(await client.listSandboxes({ organizationId })).toEqual(list);
      expect(
        (await client.createSandbox(params)).sandbox?.sandboxId,
      ).toBeDefined();
      await expect(
        client.createSandbox({ ...params, ...invalid }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
      });
    },
  );

  test("a retry returns the same sandbox and the request labels", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const key = uuidV7();
    const first = await client.createSandbox(request(key));
    const retry = await client.createSandbox(request(key));

    expect(retry.sandbox?.sandboxId).toBe(first.sandbox?.sandboxId);
    expect(retry.sandbox?.labels).toEqual({ team: "ci" });
    expect(retry.sandbox?.labels).toEqual(first.sandbox?.labels);
  });

  test("a new key creates another sandbox and reads keep the labels", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const first = await client.createSandbox(request(uuidV7()));
    const second = await client.createSandbox(request(uuidV7()));
    expect(second.sandbox?.sandboxId).not.toBe(first.sandbox?.sandboxId);
    expect(second.sandbox?.labels).toEqual({ team: "ci" });

    const got = await client.getSandbox({
      organizationId,
      sandboxId: first.sandbox!.sandboxId,
    });
    expect(got.sandbox?.labels).toEqual({ team: "ci" });
    const list = await client.listSandboxes({ organizationId });
    const listed = list.sandboxes.find(
      (s) => s.sandboxId === first.sandbox?.sandboxId,
    );
    expect(listed?.labels).toEqual({ team: "ci" });
  });

  test("a user label named like the old bookkeeping key is preserved", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const labels = { "mock-idempotency-key": "mine" };
    const key = uuidV7();
    const first = await client.createSandbox({ ...request(key), labels });
    expect(first.sandbox?.labels).toEqual(labels);
    const retry = await client.createSandbox({ ...request(key), labels });
    expect(retry.sandbox?.sandboxId).toBe(first.sandbox?.sandboxId);
    expect(retry.sandbox?.labels).toEqual(labels);
    const got = await client.getSandbox({
      organizationId,
      sandboxId: first.sandbox!.sandboxId,
    });
    expect(got.sandbox?.labels).toEqual(labels);
    const list = await client.listSandboxes({ organizationId });
    expect(
      list.sandboxes.find((s) => s.sandboxId === first.sandbox?.sandboxId)
        ?.labels,
    ).toEqual(labels);
  });

  test("a user label equal to another request's key is not a replay", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const key = uuidV7();
    const first = await client.createSandbox({
      ...request(uuidV7()),
      labels: { "mock-idempotency-key": key },
    });
    const second = await client.createSandbox(request(key));
    expect(second.sandbox?.sandboxId).not.toBe(first.sandbox?.sandboxId);
  });

  test("a known key with other parameters fails with AlreadyExists", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const key = uuidV7();
    await client.createSandbox(request(key));
    await expect(
      client.createSandbox({ ...request(key), labels: { team: "other" } }),
    ).rejects.toMatchObject({ code: Code.AlreadyExists });
  });

  test("replays until the 24-hour boundary without extending the reservation", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(createTime);
    const client = createClient(SandboxService, createMockTransport());
    const params = request(uuidV7());
    const first = await client.createSandbox(params);

    rs.setSystemTime(createTime + dayMs - 1);
    expect(await client.createSandbox(params)).toEqual(first);
    await expect(
      client.createSandbox({ ...params, labels: { team: "other" } }),
    ).rejects.toMatchObject({ code: Code.AlreadyExists });

    rs.setSystemTime(createTime + dayMs);
    const second = await client.createSandbox(params);
    expect(second.sandbox?.sandboxId).not.toBe(first.sandbox?.sandboxId);
    expect(
      await client.getSandbox({
        organizationId,
        sandboxId: first.sandbox!.sandboxId,
      }),
    ).toMatchObject({ sandbox: first.sandbox });
  });

  test("reserves a reused key for 24 hours with the new parameters", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(createTime);
    const client = createClient(SandboxService, createMockTransport());
    const params = request(uuidV7());
    const first = await client.createSandbox(params);
    const changed = { ...params, labels: { team: "other" } };
    const reuseTime = createTime + dayMs + 1;

    rs.setSystemTime(reuseTime);
    const second = await client.createSandbox(changed);
    expect(second.sandbox?.sandboxId).not.toBe(first.sandbox?.sandboxId);
    expect(second.sandbox?.labels).toEqual(changed.labels);
    expect(await client.createSandbox(changed)).toEqual(second);

    rs.setSystemTime(reuseTime + dayMs - 1);
    expect(await client.createSandbox(changed)).toEqual(second);
    rs.setSystemTime(reuseTime + dayMs);
    const third = await client.createSandbox(changed);
    expect(third.sandbox?.sandboxId).not.toBe(second.sandbox?.sandboxId);
  });

  test("leaves an expired key available after failed placement", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(createTime);
    const client = createClient(SandboxService, createMockTransport());
    const params = request(uuidV7());
    const first = await client.createSandbox(params);

    rs.setSystemTime(createTime + dayMs);
    await expect(
      client.createSandbox({
        ...params,
        placement: { deviceId: uuidV7() },
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });

    const second = await client.createSandbox(params);
    expect(second.sandbox?.sandboxId).not.toBe(first.sandbox?.sandboxId);
    expect(await client.createSandbox(params)).toEqual(second);
  });

  test("label order does not change the idempotency result", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const key = uuidV7();
    const first = await client.createSandbox({
      ...request(key),
      labels: { team: "ci", env: "dev" },
    });
    const retry = await client.createSandbox({
      ...request(key),
      labels: { env: "dev", team: "ci" },
    });
    expect(retry.sandbox?.sandboxId).toBe(first.sandbox?.sandboxId);
  });
});

describe("mock createSandbox placement", () => {
  const organizationId = MOCK_IDS.acme;
  const request = (placement?: MessageInitShape<typeof PlacementSchema>) => ({
    organizationId,
    idempotencyKey: uuidV7(),
    source: {
      source: { case: "baseImage" as const, value: BaseImage.LINUX },
    },
    resources: { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
    placement,
  });

  test("an explicit online device runs the sandbox", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const { sandbox } = await client.createSandbox(
      request({ deviceId: MOCK_IDS.buildBox }),
    );
    expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
  });

  test("automatic placement picks the first online device", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const { sandbox } = await client.createSandbox(request());
    expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
  });

  test.each([
    { placement: { hostOs: HostOs.WINDOWS }, code: Code.FailedPrecondition },
    { placement: { arch: Arch.ARM64 }, code: Code.Unavailable },
    {
      placement: { hostOs: HostOs.LINUX, arch: Arch.ARM64 },
      code: Code.FailedPrecondition,
    },
  ])(
    "automatic placement checks filters and device availability %j",
    async ({ placement, code }) => {
      const client = createClient(SandboxService, createMockTransport());
      const before = await client.listSandboxes({ organizationId });
      const rejected = request(placement);
      await expect(client.createSandbox(rejected)).rejects.toMatchObject({
        code,
      });
      expect(await client.listSandboxes({ organizationId })).toEqual(before);

      const retry = {
        ...rejected,
        placement: { hostOs: HostOs.LINUX, arch: Arch.AMD64 },
      };
      const created = await client.createSandbox(retry);
      expect(created.sandbox).toMatchObject({
        deviceId: MOCK_IDS.buildBox,
        hostOs: HostOs.LINUX,
        arch: Arch.AMD64,
      });
      expect(await client.createSandbox(retry)).toEqual(created);
    },
  );

  test.each([
    { deviceId: MOCK_IDS.buildBox, arch: Arch.ARM64 },
    { deviceId: MOCK_IDS.studioMac, hostOs: HostOs.LINUX },
  ])("explicit placement rejects a platform mismatch %j", async (placement) => {
    const client = createClient(SandboxService, createMockTransport());
    const before = await client.listSandboxes({ organizationId });
    await expect(
      client.createSandbox(request(placement)),
    ).rejects.toMatchObject({
      code: Code.FailedPrecondition,
    });
    expect(await client.listSandboxes({ organizationId })).toEqual(before);
  });

  test("an explicit offline device fails with Unavailable and creates nothing", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const before = await client.listSandboxes({ organizationId });
    const error = await client
      .createSandbox(
        request({
          deviceId: MOCK_IDS.studioMac,
          hostOs: HostOs.MACOS,
          arch: Arch.ARM64,
        }),
      )
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.Unavailable);
    const after = await client.listSandboxes({ organizationId });
    expect(after.sandboxes).toHaveLength(before.sandboxes.length);
  });

  test("an unknown device fails with NotFound and creates nothing", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const before = await client.listSandboxes({ organizationId });
    const error = await client
      .createSandbox(request({ deviceId: uuidV7(), hostOs: HostOs.LINUX }))
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.NotFound);
    const after = await client.listSandboxes({ organizationId });
    expect(after.sandboxes).toHaveLength(before.sandboxes.length);
  });

  test("a removed device fails with NotFound and creates nothing", async () => {
    const transport = createMockTransport();
    const devices = createClient(DeviceService, transport);
    const client = createClient(SandboxService, transport);
    await devices.removeDevice({ organizationId, deviceId: MOCK_IDS.buildBox });
    const before = await client.listSandboxes({ organizationId });
    await expect(
      client.createSandbox(
        request({ deviceId: MOCK_IDS.buildBox, arch: Arch.ARM64 }),
      ),
    ).rejects.toMatchObject({ code: Code.NotFound });
    const after = await client.listSandboxes({ organizationId });
    expect(after.sandboxes).toHaveLength(before.sandboxes.length);
  });

  test("a failed explicit placement does not store the idempotency key", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const key = uuidV7();
    await expect(
      client.createSandbox({
        ...request({
          deviceId: MOCK_IDS.studioMac,
          hostOs: HostOs.MACOS,
          arch: Arch.ARM64,
        }),
        idempotencyKey: key,
      }),
    ).rejects.toMatchObject({ code: Code.Unavailable });
    // The same key with another placement is a new request, not a replay.
    const { sandbox } = await client.createSandbox({
      ...request({ deviceId: MOCK_IDS.buildBox }),
      idempotencyKey: key,
    });
    expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
  });
});

describe("mock createSandbox base image placement", () => {
  const organizationId = MOCK_IDS.acme;
  const request = (image: BaseImage, deviceId?: string) => ({
    organizationId,
    idempotencyKey: uuidV7(),
    source: { source: { case: "baseImage" as const, value: image } },
    resources: { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
    placement: deviceId === undefined ? undefined : { deviceId },
    // A Windows guest supports no outbound networking, so a create that is
    // meant to be valid must choose another mode.
    network: { mode: NetworkMode.NONE },
  });
  // The offline device can advertise every guest for placement tests.
  const allGuests = {
    [MOCK_IDS.studioMac]: {
      guestOses: [GuestOs.LINUX, GuestOs.MACOS, GuestOs.WINDOWS],
      builtBaseImages: [BaseImage.LINUX, BaseImage.MACOS, BaseImage.WINDOWS],
    },
  };

  test.each([
    [BaseImage.MACOS, Code.Unavailable],
    [BaseImage.WINDOWS, Code.FailedPrecondition],
  ])(
    "the default fixture rejects automatic placement for base image %s with code %s",
    async (image, code) => {
      const client = createClient(SandboxService, createMockTransport());
      await expect(client.createSandbox(request(image))).rejects.toMatchObject({
        code,
      });
      await expect(
        client.createSandbox(request(image, MOCK_IDS.buildBox)),
      ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    },
  );

  test.each([
    [Code.FailedPrecondition, undefined],
    [Code.Unavailable, allGuests],
  ])(
    "automatic rejection with code %s changes no sandboxes and leaves the key reusable",
    async (code, deviceCapabilities) => {
      const client = createClient(
        SandboxService,
        createMockTransport({ deviceCapabilities }),
      );
      const listRequest = { organizationId, includeEnded: true };
      const before = await client.listSandboxes(listRequest);
      const windows = request(BaseImage.WINDOWS);

      await expect(client.createSandbox(windows)).rejects.toMatchObject({
        code,
      });
      expect(await client.listSandboxes(listRequest)).toEqual(before);

      const { sandbox } = await client.createSandbox({
        ...request(BaseImage.LINUX),
        idempotencyKey: windows.idempotencyKey,
      });
      expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
    },
  );

  describe("Windows guest networking", () => {
    const windowsCaps = {
      guestOses: [GuestOs.LINUX, GuestOs.WINDOWS],
      builtBaseImages: [BaseImage.LINUX, BaseImage.WINDOWS],
    };
    const transport = () =>
      createMockTransport({
        deviceCapabilities: { [MOCK_IDS.buildBox]: windowsCaps },
      });
    const outbound = { mode: NetworkMode.OUTBOUND };

    test.each([
      ["explicit outbound", outbound],
      ["omitted network", undefined],
    ])(
      "%s is rejected for automatic and known-device placement without side effects",
      async (_name, network) => {
        const tr = transport();
        const client = createClient(SandboxService, tr);
        const devices = createClient(DeviceService, tr);
        const listRequest = { organizationId, includeEnded: true };

        for (const deviceId of [undefined, MOCK_IDS.buildBox]) {
          const before = await client.listSandboxes(listRequest);
          const devicesBefore = await devices.listDevices({ organizationId });
          const windows = { ...request(BaseImage.WINDOWS, deviceId), network };
          await expect(client.createSandbox(windows)).rejects.toMatchObject({
            code: Code.FailedPrecondition,
          });
          expect(await client.listSandboxes(listRequest)).toEqual(before);
          expect(await devices.listDevices({ organizationId })).toEqual(
            devicesBefore,
          );

          // The key is not bound, so a corrected request can reuse it.
          const { sandbox } = await client.createSandbox({
            ...windows,
            network: { mode: NetworkMode.NONE },
          });
          expect(sandbox?.guestOs).toBe(GuestOs.WINDOWS);
          expect(sandbox?.network?.mode).toBe(NetworkMode.NONE);
          expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
          const replay = await client.createSandbox({
            ...windows,
            network: { mode: NetworkMode.NONE },
          });
          expect(replay.sandbox?.sandboxId).toBe(sandbox?.sandboxId);
        }
      },
    );

    test("an unknown explicit device stays not found for outbound", async () => {
      const client = createClient(SandboxService, transport());
      await expect(
        client.createSandbox({
          ...request(BaseImage.WINDOWS, uuidV7()),
          network: outbound,
        }),
      ).rejects.toMatchObject({ code: Code.NotFound });
    });

    test("Linux outbound and omitted network stay available", async () => {
      const client = createClient(SandboxService, transport());
      for (const network of [outbound, undefined]) {
        const { sandbox } = await client.createSandbox({
          ...request(BaseImage.LINUX),
          network,
        });
        expect(sandbox?.network?.mode).toBe(NetworkMode.OUTBOUND);
      }
    });
  });

  test("a Linux create is unchanged", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const { sandbox } = await client.createSandbox(request(BaseImage.LINUX));
    expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
    expect(sandbox?.guestOs).toBe(GuestOs.LINUX);
  });

  test("a device needs both the guest and the built image", async () => {
    // The online build box advertises the Windows guest but has not built the
    // image, then the other way round; neither can run a Windows sandbox.
    const platform = { hostOs: HostOs.LINUX, arch: Arch.AMD64 };
    for (const caps of [
      { guestOses: [GuestOs.LINUX, GuestOs.WINDOWS] },
      { builtBaseImages: [BaseImage.LINUX, BaseImage.WINDOWS] },
    ]) {
      const client = createClient(
        SandboxService,
        createMockTransport({
          deviceCapabilities: {
            [MOCK_IDS.buildBox]: caps,
            [MOCK_IDS.studioMac]: caps,
          },
        }),
      );
      await expect(
        client.createSandbox({
          ...request(BaseImage.WINDOWS),
          placement: platform,
        }),
      ).rejects.toMatchObject({ code: Code.FailedPrecondition });
      await expect(
        client.createSandbox({
          ...request(BaseImage.WINDOWS),
          placement: { deviceId: MOCK_IDS.buildBox, ...platform },
        }),
      ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    }
  });

  test("automatic placement prefers a compatible online device to an offline one", async () => {
    // Both devices run Linux/AMD64 and advertise every guest, so only the
    // availability differs. The offline device comes first in fixture order,
    // so a policy that ignores availability would pick it.
    const platform = { hostOs: HostOs.LINUX, arch: Arch.AMD64 };
    const transport = createMockTransport({
      deviceCapabilities: {
        ...allGuests,
        [MOCK_IDS.buildBox]: allGuests[MOCK_IDS.studioMac],
      },
      devicePlacement: {
        [MOCK_IDS.buildBox]: { ...platform, state: DeviceState.OFFLINE },
        [MOCK_IDS.studioMac]: { ...platform, state: DeviceState.ONLINE },
      },
    });
    const devices = createClient(DeviceService, transport);
    const client = createClient(SandboxService, transport);
    const { sandbox } = await client.createSandbox({
      ...request(BaseImage.WINDOWS),
      placement: platform,
    });
    expect(sandbox?.deviceId).toBe(MOCK_IDS.studioMac);

    // Only the compatible offline device remains: retryable, not permanent.
    await devices.removeDevice({
      organizationId,
      deviceId: MOCK_IDS.studioMac,
    });
    await expect(
      client.createSandbox({
        ...request(BaseImage.WINDOWS),
        placement: platform,
      }),
    ).rejects.toMatchObject({ code: Code.Unavailable });
  });

  test("removal turns an offline-only rejection into a permanent rejection", async () => {
    const transport = createMockTransport({ deviceCapabilities: allGuests });
    const devices = createClient(DeviceService, transport);
    const client = createClient(SandboxService, transport);
    const windows = request(BaseImage.WINDOWS);

    await expect(client.createSandbox(windows)).rejects.toMatchObject({
      code: Code.Unavailable,
    });
    await devices.removeDevice({
      organizationId,
      deviceId: MOCK_IDS.studioMac,
    });
    await expect(client.createSandbox(windows)).rejects.toMatchObject({
      code: Code.FailedPrecondition,
    });
  });

  describe("Windows guest networking with only an offline compatible device", () => {
    // The offline Mac advertises the Windows guest; the online build box runs
    // Linux only, so automatic Windows placement has only an offline candidate.
    const transport = () =>
      createMockTransport({ deviceCapabilities: allGuests });

    test.each([
      ["explicit outbound", { mode: NetworkMode.OUTBOUND }],
      ["omitted network", undefined],
    ])(
      "%s is a permanent rejection and keeps the key reusable",
      async (_name, network) => {
        const client = createClient(SandboxService, transport());
        const listRequest = { organizationId, includeEnded: true };
        const before = await client.listSandboxes(listRequest);
        const windows = { ...request(BaseImage.WINDOWS), network };

        for (const deviceId of [undefined, MOCK_IDS.studioMac]) {
          await expect(
            client.createSandbox({
              ...windows,
              placement: deviceId === undefined ? undefined : { deviceId },
            }),
          ).rejects.toMatchObject({ code: Code.FailedPrecondition });
        }
        expect(await client.listSandboxes(listRequest)).toEqual(before);

        const { sandbox } = await client.createSandbox({
          ...request(BaseImage.LINUX),
          idempotencyKey: windows.idempotencyKey,
        });
        expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
      },
    );

    test("network mode none stays retryable and an unknown explicit device stays not found", async () => {
      const client = createClient(SandboxService, transport());
      const windows = request(BaseImage.WINDOWS);
      await expect(client.createSandbox(windows)).rejects.toMatchObject({
        code: Code.Unavailable,
      });
      await expect(
        client.createSandbox({
          ...windows,
          network: { mode: NetworkMode.OUTBOUND },
          placement: { deviceId: uuidV7() },
        }),
      ).rejects.toMatchObject({ code: Code.NotFound });
    });
  });

  test("an explicit incompatible device fails even when another device could run it", async () => {
    // build-box-1 is online and runs Windows; the explicit Linux-only device
    // must not hand the request over to it.
    const client = createClient(
      SandboxService,
      createMockTransport({
        deviceCapabilities: {
          [MOCK_IDS.buildBox]: {
            guestOses: [GuestOs.LINUX, GuestOs.WINDOWS],
            builtBaseImages: [BaseImage.LINUX, BaseImage.WINDOWS],
          },
          [MOCK_IDS.studioMac]: {
            guestOses: [GuestOs.LINUX],
            builtBaseImages: [BaseImage.LINUX],
          },
        },
      }),
    );
    await expect(
      client.createSandbox(request(BaseImage.WINDOWS, MOCK_IDS.studioMac)),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    const { sandbox } = await client.createSandbox(request(BaseImage.WINDOWS));
    expect(sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
  });

  test("an explicit offline device that can run the image is Unavailable", async () => {
    const client = createClient(
      SandboxService,
      createMockTransport({ deviceCapabilities: allGuests }),
    );
    await expect(
      client.createSandbox(request(BaseImage.MACOS, MOCK_IDS.studioMac)),
    ).rejects.toMatchObject({ code: Code.Unavailable });
  });
});

describe("mock sandbox guest OS", () => {
  const organizationId = MOCK_IDS.acme;
  const request = (source: Parameters<typeof sourceOf>[0], diskGib = 10n) => ({
    organizationId,
    idempotencyKey: uuidV7(),
    source: sourceOf(source),
    resources: { vcpuCount: 1, memoryMib: 1024n, diskGib },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
    // A Windows guest supports no outbound networking.
    network: { mode: NetworkMode.NONE },
  });
  function sourceOf(
    s:
      | { baseImage: BaseImage }
      | { snapshotId: string }
      | { templateId: string }
      | undefined,
  ) {
    if (s === undefined) return undefined;
    if ("baseImage" in s)
      return { source: { case: "baseImage" as const, value: s.baseImage } };
    if ("snapshotId" in s)
      return { source: { case: "snapshotId" as const, value: s.snapshotId } };
    return { source: { case: "templateId" as const, value: s.templateId } };
  }
  const capable = {
    [MOCK_IDS.buildBox]: {
      guestOses: [GuestOs.LINUX, GuestOs.MACOS, GuestOs.WINDOWS],
      builtBaseImages: [BaseImage.LINUX, BaseImage.MACOS, BaseImage.WINDOWS],
    },
  };

  test.each([
    [BaseImage.LINUX, GuestOs.LINUX],
    [BaseImage.MACOS, GuestOs.MACOS],
    [BaseImage.WINDOWS, GuestOs.WINDOWS],
  ])("a sandbox of base image %s runs guest %s", async (image, guestOs) => {
    const client = createClient(
      SandboxService,
      createMockTransport({ deviceCapabilities: capable }),
    );
    const { sandbox } = await client.createSandbox(
      request({ baseImage: image }),
    );
    expect(sandbox?.guestOs).toBe(guestOs);
  });

  test.each([
    [BaseImage.MACOS, GuestOs.MACOS],
    [BaseImage.WINDOWS, GuestOs.WINDOWS],
  ])(
    "a snapshot, a template and a sandbox from them keep guest %s",
    async (image, guestOs) => {
      const transport = createMockTransport({ deviceCapabilities: capable });
      const sandboxes = createClient(SandboxService, transport);
      const snapshots = createClient(SnapshotService, transport);
      const { sandbox } = await sandboxes.createSandbox(
        request({ baseImage: image }),
      );
      const { snapshot } = await snapshots.createSnapshot({
        organizationId,
        sandboxId: sandbox!.sandboxId,
      });
      expect(snapshot?.guestOs).toBe(guestOs);

      const fromSnapshot = await sandboxes.createSandbox(
        request({ snapshotId: snapshot!.snapshotId }),
      );
      expect(fromSnapshot.sandbox?.guestOs).toBe(guestOs);

      const { template } = await snapshots.createTemplate({
        organizationId,
        snapshotId: snapshot!.snapshotId,
        name: "guest-template",
      });
      const fromTemplate = await sandboxes.createSandbox(
        request({ templateId: template!.templateId }),
      );
      expect(fromTemplate.sandbox?.guestOs).toBe(guestOs);
    },
  );

  test("the seeded snapshot and template keep the Linux guest", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const a = await client.createSandbox(
      request({ snapshotId: MOCK_IDS.snapshot }, 20n),
    );
    const b = await client.createSandbox(
      request({ templateId: MOCK_IDS.template }, 20n),
    );
    expect(a.sandbox?.guestOs).toBe(GuestOs.LINUX);
    expect(b.sandbox?.guestOs).toBe(GuestOs.LINUX);
  });

  test("an unknown snapshot or template, or no source, is rejected", async () => {
    const client = createClient(SandboxService, createMockTransport());
    await expect(
      client.createSandbox(request({ snapshotId: uuidV7() })),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      client.createSandbox(request({ templateId: uuidV7() })),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      client.createSandbox(request(undefined)),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
    await expect(
      client.createSandbox(request({ baseImage: BaseImage.UNSPECIFIED })),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  });
});

describe("mock linkable billing account pagination", () => {
  const organizationId = MOCK_IDS.acme;

  function account(index: number, role = BillingAccountRole.OWNER) {
    return {
      billingAccountId: `0193a000-0000-7000-8000-${index.toString(16).padStart(12, "0")}`,
      name: `Billing fixture ${index}`,
      role,
      createTimeUnixMicros: BigInt(index),
      balanceUsdMicros: 1_000_000n,
      subscriptionActive: true,
    };
  }

  function client(linkableBillingAccounts: MockBillingAccount[]) {
    return createClient(
      BillingService,
      createMockTransport({ linkableBillingAccounts }),
    );
  }

  test("orders eligible accounts by creation time and resumes after the last account", async () => {
    const owner = account(1);
    const admin = account(3, BillingAccountRole.ADMIN);
    const billing = client([
      admin,
      account(2, BillingAccountRole.VIEWER),
      owner,
    ]);
    const request = { organizationId, pageSize: 1 };

    const first = await billing.listLinkableBillingAccounts(request);
    expect(first.billingAccounts).toMatchObject([
      { billingAccountId: owner.billingAccountId, role: owner.role },
    ]);
    expect(first.nextPageToken).not.toBe("");

    const last = await billing.listLinkableBillingAccounts({
      ...request,
      pageToken: first.nextPageToken,
    });
    expect(last.billingAccounts).toMatchObject([
      { billingAccountId: admin.billingAccountId, role: admin.role },
    ]);
    expect(last.nextPageToken).toBe("");
  });

  test("orders by creation time and then ID across small pages", async () => {
    const created = (index: number, createTimeUnixMicros: bigint) => ({
      ...account(index),
      createTimeUnixMicros,
    });
    // ID order differs from creation order, and three accounts share a time.
    const oldest = created(5, 1n);
    const tiedFirst = created(2, 2n);
    const tiedSecond = created(4, 2n);
    const tiedThird = created(6, 2n);
    const newest = created(1, 10n);
    const billing = client([newest, tiedThird, tiedFirst, oldest, tiedSecond]);
    const expected = [oldest, tiedFirst, tiedSecond, tiedThird, newest].map(
      (a) => a.billingAccountId,
    );

    for (const pageSize of [1, 2]) {
      const rows = await walkFixturePages(
        expected.length,
        pageSize,
        async (request) => {
          const page = await billing.listLinkableBillingAccounts({
            organizationId,
            ...request,
          });
          return {
            rows: page.billingAccounts,
            nextPageToken: page.nextPageToken,
          };
        },
      );
      expect(rows.map((a) => a.billingAccountId)).toEqual(expected);
    }
  });

  test("defaults to 50 and caps the page at 200", async () => {
    const accounts = Array.from({ length: 201 }, (_, i) => account(i + 1));
    const billing = client(accounts);
    const ids = accounts.map((a) => a.billingAccountId);

    for (const pageSize of [undefined, 0]) {
      const page = await billing.listLinkableBillingAccounts({
        organizationId,
        pageSize,
      });
      expect(page.billingAccounts.map((a) => a.billingAccountId)).toEqual(
        ids.slice(0, 50),
      );
      expect(page.nextPageToken).not.toBe("");
    }

    const capped = await billing.listLinkableBillingAccounts({
      organizationId,
      pageSize: 500,
    });
    expect(capped.billingAccounts.map((a) => a.billingAccountId)).toEqual(
      ids.slice(0, 200),
    );
    expect(capped.nextPageToken).not.toBe("");

    const last = await billing.listLinkableBillingAccounts({
      organizationId,
      pageSize: 200,
      pageToken: capped.nextPageToken,
    });
    expect(last.billingAccounts.map((a) => a.billingAccountId)).toEqual(
      ids.slice(200),
    );
    expect(last.nextPageToken).toBe("");
  });

  test("omits the cursor when a full page has no eligible account after it", async () => {
    const accounts = Array.from({ length: 200 }, (_, i) => account(i + 1));
    const page = await client([
      ...accounts,
      account(201, BillingAccountRole.VIEWER),
    ]).listLinkableBillingAccounts({ organizationId, pageSize: 200 });
    expect(page.billingAccounts).toHaveLength(200);
    expect(page.nextPageToken).toBe("");
  });

  test("rejects negative sizes and invalid tokens for an authorized caller", async () => {
    const first = account(1);
    const billing = client([first, account(2)]);
    const organizations = createClient(
      OrganizationService,
      createMockTransport(),
    );
    const otherList = await organizations.listOrganizations({ pageSize: 1 });
    expect(otherList.nextPageToken).not.toBe("");

    const otherOwner = createClient(
      BillingService,
      createMockTransport({
        userId: "user-owner-lee",
        linkableBillingAccounts: [first, account(2)],
      }),
    );
    const otherCaller = await otherOwner.listLinkableBillingAccounts({
      organizationId: MOCK_IDS.northwind,
      pageSize: 1,
    });
    expect(otherCaller.nextPageToken).not.toBe("");

    await expect(
      billing.listLinkableBillingAccounts({ organizationId, pageSize: -1 }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
    for (const pageToken of [
      "not-a-token",
      first.billingAccountId,
      otherList.nextPageToken,
      otherCaller.nextPageToken,
    ]) {
      await expect(
        billing.listLinkableBillingAccounts({ organizationId, pageToken }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
    }
  });
});

describe("mock createSandbox restore restrictions", () => {
  const organizationId = MOCK_IDS.acme;
  const baseImage = { case: "baseImage", value: BaseImage.LINUX } as const;
  const restoreSources = [
    { case: "snapshotId", value: MOCK_IDS.snapshot },
    { case: "templateId", value: MOCK_IDS.template },
  ] as const;
  const request = (source: SandboxSource["source"], deviceId?: string) => ({
    organizationId,
    source: { source },
    idempotencyKey: uuidV7(),
    resources: { vcpuCount: 2, memoryMib: 4096n, diskGib: 20n },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
    placement: deviceId === undefined ? undefined : { deviceId },
  });

  async function twoLinuxDevices() {
    const transport = createMockTransport({ extraDevices: 1 });
    const devices = createClient(DeviceService, transport);
    const list = await devices.listDevices({
      organizationId,
      state: DeviceState.ONLINE,
    });
    const other = list.devices.find(
      (device) =>
        device.deviceId !== MOCK_IDS.buildBox &&
        device.hostOs === HostOs.LINUX &&
        device.arch === Arch.AMD64,
    );
    return {
      sandboxes: createClient(SandboxService, transport),
      snapshots: createClient(SnapshotService, transport),
      otherDeviceId: other!.deviceId,
    };
  }

  test.each(restoreSources)(
    "enforces the disk minimum for $case before placement",
    async (source) => {
      const sandboxes = createClient(SandboxService, createMockTransport());
      const restore = request(source, MOCK_IDS.buildBox);
      const before = await sandboxes.listSandboxes({ organizationId });

      await expect(
        sandboxes.createSandbox({
          ...restore,
          resources: { ...restore.resources, diskGib: 19n },
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage:
          "invalid resources.disk_gib: must be at least the snapshot's disk size",
      });
      const after = await sandboxes.listSandboxes({ organizationId });
      expect(after.sandboxes).toHaveLength(before.sandboxes.length);

      const equal = await sandboxes.createSandbox(restore);
      expect(equal.sandbox).toMatchObject({
        deviceId: MOCK_IDS.buildBox,
        state: SandboxState.RUNNING,
        resources: { diskGib: 20n },
      });
      const replay = await sandboxes.createSandbox(restore);
      expect(replay.sandbox?.sandboxId).toBe(equal.sandbox?.sandboxId);

      const larger = await sandboxes.createSandbox({
        ...request(source, MOCK_IDS.buildBox),
        resources: { ...restore.resources, diskGib: 21n },
      });
      expect(larger.sandbox?.resources?.diskGib).toBe(21n);
    },
  );

  test("a base-image sandbox can use a smaller disk", async () => {
    const sandboxes = createClient(SandboxService, createMockTransport());
    const base = request(baseImage, MOCK_IDS.buildBox);
    const { sandbox } = await sandboxes.createSandbox({
      ...base,
      resources: { ...base.resources, diskGib: 19n },
    });
    expect(sandbox).toMatchObject({
      deviceId: MOCK_IDS.buildBox,
      state: SandboxState.RUNNING,
      resources: { diskGib: 19n },
    });
  });

  test.each(restoreSources)(
    "rejects explicit non-holder placement for $case",
    async (source) => {
      const { sandboxes, otherDeviceId } = await twoLinuxDevices();
      const restore = request(source, otherDeviceId);
      const before = await sandboxes.listSandboxes({ organizationId });

      await expect(sandboxes.createSandbox(restore)).rejects.toMatchObject({
        code: Code.FailedPrecondition,
        rawMessage: "the snapshot is not on this device and is not exported",
      });
      const after = await sandboxes.listSandboxes({ organizationId });
      expect(after.sandboxes).toHaveLength(before.sandboxes.length);

      const corrected = {
        ...restore,
        placement: { deviceId: MOCK_IDS.buildBox },
      };
      const { sandbox } = await sandboxes.createSandbox(corrected);
      expect(sandbox).toMatchObject({
        deviceId: MOCK_IDS.buildBox,
        state: SandboxState.RUNNING,
      });
      const replay = await sandboxes.createSandbox(corrected);
      expect(replay.sandbox?.sandboxId).toBe(sandbox?.sandboxId);
    },
  );

  test.each(restoreSources)(
    "rejects the incompatible offline device and preserves the create key for $case",
    async (source) => {
      const transport = createMockTransport();
      const sandboxes = createClient(SandboxService, transport);
      const snapshots = createClient(SnapshotService, transport);
      const restore = request(source, MOCK_IDS.studioMac);
      const list = () =>
        sandboxes.listSandboxes({ organizationId, includeEnded: true });
      const before = await list();

      for (const exported of [false, true]) {
        if (exported) {
          await snapshots.exportSnapshot({
            organizationId,
            snapshotId: MOCK_IDS.snapshot,
          });
        }
        await expect(sandboxes.createSandbox(restore)).rejects.toMatchObject({
          code: Code.FailedPrecondition,
          rawMessage:
            "the snapshot needs a device with the same OS and architecture",
        });
        expect(await list()).toEqual(before);
      }
      await expect(
        sandboxes.createSandbox({
          ...restore,
          placement: { deviceId: MOCK_IDS.studioMac, hostOs: HostOs.LINUX },
        }),
      ).rejects.toMatchObject({
        code: Code.FailedPrecondition,
        rawMessage: "host OS does not match",
      });
      await expect(
        sandboxes.createSandbox({
          ...restore,
          placement: { hostOs: HostOs.MACOS },
        }),
      ).rejects.toMatchObject({ code: Code.FailedPrecondition });
      expect(await list()).toEqual(before);

      const { sandbox } = await sandboxes.createSandbox({
        ...restore,
        placement: undefined,
      });
      expect(sandbox).toMatchObject({
        deviceId: MOCK_IDS.buildBox,
        sourceSnapshotId: MOCK_IDS.snapshot,
      });
      expect((await list()).sandboxes).toHaveLength(
        before.sandboxes.length + 1,
      );

      const devices = createClient(DeviceService, transport);
      await devices.removeDevice({
        organizationId,
        deviceId: MOCK_IDS.buildBox,
      });
      const afterRemoval = await list();
      await expect(
        sandboxes.createSandbox(request(source)),
      ).rejects.toMatchObject({
        code: Code.FailedPrecondition,
      });
      expect(await list()).toEqual(afterRemoval);
    },
  );

  test.each([
    { hostOs: HostOs.MACOS, arch: Arch.AMD64 },
    { hostOs: HostOs.LINUX, arch: Arch.ARM64 },
  ])(
    "rejects an online device that differs in one platform field %j",
    async (platform) => {
      const transport = createMockTransport({
        devicePlacement: {
          [MOCK_IDS.studioMac]: { ...platform, state: DeviceState.ONLINE },
        },
        deviceCapabilities: {
          [MOCK_IDS.studioMac]: { guestOses: [] },
        },
      });
      const snapshots = createClient(SnapshotService, transport);
      const sandboxes = createClient(SandboxService, transport);
      await snapshots.exportSnapshot({
        organizationId,
        snapshotId: MOCK_IDS.snapshot,
      });

      await expect(
        sandboxes.createSandbox(request(restoreSources[0], MOCK_IDS.studioMac)),
      ).rejects.toMatchObject({
        code: Code.FailedPrecondition,
        rawMessage:
          "the snapshot needs a device with the same OS and architecture",
      });
    },
  );

  test.each(restoreSources)(
    "reports a compatible offline holder as unavailable for $case",
    async (source) => {
      const transport = createMockTransport({
        exportedSnapshotIds: [MOCK_IDS.snapshot],
        devicePlacement: {
          [MOCK_IDS.buildBox]: { state: DeviceState.OFFLINE },
          [MOCK_IDS.studioMac]: { state: DeviceState.ONLINE },
        },
      });
      const sandboxes = createClient(SandboxService, transport);
      const before = await sandboxes.listSandboxes({
        organizationId,
        includeEnded: true,
      });

      await expect(
        sandboxes.createSandbox(request(source, MOCK_IDS.buildBox)),
      ).rejects.toMatchObject({ code: Code.Unavailable });
      await expect(
        sandboxes.createSandbox(request(source)),
      ).rejects.toMatchObject({
        code: Code.Unavailable,
      });
      expect(
        await sandboxes.listSandboxes({ organizationId, includeEnded: true }),
      ).toEqual(before);
    },
  );

  test("rejects a first export from an offline holder and keeps NOT_EXPORTED", async () => {
    const transport = createMockTransport({
      devicePlacement: { [MOCK_IDS.buildBox]: { state: DeviceState.OFFLINE } },
    });
    const snapshots = createClient(SnapshotService, transport);

    await expect(
      snapshots.exportSnapshot({
        organizationId,
        snapshotId: MOCK_IDS.snapshot,
      }),
    ).rejects.toMatchObject({ code: Code.Unavailable });
    const { snapshots: listed } = await snapshots.listSnapshots({
      organizationId,
    });
    expect(
      listed.find((s) => s.snapshotId === MOCK_IDS.snapshot)?.exportState,
    ).toBe(SnapshotExportState.NOT_EXPORTED);
  });

  test("keeps an exported snapshot idempotent while its holder is offline", async () => {
    const transport = createMockTransport({
      exportedSnapshotIds: [MOCK_IDS.snapshot],
      devicePlacement: { [MOCK_IDS.buildBox]: { state: DeviceState.OFFLINE } },
    });
    const snapshots = createClient(SnapshotService, transport);

    const { snapshot } = await snapshots.exportSnapshot({
      organizationId,
      snapshotId: MOCK_IDS.snapshot,
    });
    expect(snapshot?.exportState).toBe(SnapshotExportState.EXPORTED);
  });

  test("automatic placement skips non-holders until the snapshot is exported", async () => {
    const { sandboxes, snapshots, otherDeviceId } = await twoLinuxDevices();
    const { sandbox } = await sandboxes.createSandbox(
      request(baseImage, otherDeviceId),
    );
    const { snapshot } = await snapshots.createSnapshot({
      organizationId,
      sandboxId: sandbox!.sandboxId,
    });
    const snapshotId = snapshot!.snapshotId;
    const { template } = await snapshots.createTemplate({
      organizationId,
      snapshotId,
      name: "second-device-template",
    });
    const sources = [
      { case: "snapshotId", value: snapshotId },
      { case: "templateId", value: template!.templateId },
    ] as const;
    for (const source of sources) {
      const restore = await sandboxes.createSandbox(request(source));
      expect(restore.sandbox?.deviceId).toBe(otherDeviceId);
    }

    await snapshots.exportSnapshot({ organizationId, snapshotId });
    for (const source of sources) {
      // Automatic placement picks the first compatible online device in
      // fixture order, so the exported snapshot now lands on buildBox, which
      // precedes the holder.
      const restore = await sandboxes.createSandbox(request(source));
      expect(restore.sandbox?.deviceId).toBe(MOCK_IDS.buildBox);
    }
  });
});

describe("mock template names", () => {
  const organizationId = MOCK_IDS.acme;
  const seededName = "node-24-toolchain";
  const duplicateError = {
    code: Code.AlreadyExists,
    rawMessage: "a template with this name exists",
  };

  test("rejects the seeded name as sent and preserves the list", async () => {
    const client = createClient(SnapshotService, createMockTransport());
    const before = await client.listTemplates({ organizationId });
    expect(before.templates.map((template) => template.templateId)).toEqual([
      MOCK_IDS.template,
    ]);

    await expect(
      client.createTemplate({
        organizationId,
        snapshotId: MOCK_IDS.snapshot,
        name: seededName,
      }),
    ).rejects.toMatchObject(duplicateError);
    expect(await client.listTemplates({ organizationId })).toEqual(before);
  });

  test("rejects the same name across snapshots and accepts an unused name", async () => {
    const client = createClient(
      SnapshotService,
      createMockTransport({ extraSnapshots: 1 }),
    );
    const { snapshots } = await client.listSnapshots({ organizationId });
    const second = snapshots.find(
      ({ snapshotId }) => snapshotId !== MOCK_IDS.snapshot,
    )!;
    const request = { organizationId, snapshotId: second.snapshotId };
    const before = await client.listTemplates({ organizationId });

    await expect(
      client.createTemplate({ ...request, name: seededName }),
    ).rejects.toMatchObject(duplicateError);
    expect(await client.listTemplates({ organizationId })).toEqual(before);

    const { template } = await client.createTemplate({
      ...request,
      name: "  review-template  ",
    });
    expect(template).toMatchObject({ ...request, name: "  review-template  " });
    expect((await client.listTemplates({ organizationId })).templates).toEqual([
      ...before.templates,
      template,
    ]);
  });

  test("allows a different organization to use the same name", async () => {
    const client = createClient(
      SnapshotService,
      createMockTransport({
        northwindReadySnapshot: true,
        billing: { [MOCK_IDS.northwind]: MockBillingState.AllowedLinked },
      }),
    );
    const northwind = { organizationId: MOCK_IDS.northwind };
    const { snapshots } = await client.listSnapshots(northwind);
    const request = { ...northwind, snapshotId: snapshots[0]!.snapshotId };
    const before = await client.listTemplates({ organizationId });

    const { template } = await client.createTemplate({
      ...request,
      name: seededName,
    });
    expect(template).toMatchObject({ ...request, name: seededName });
    expect((await client.listTemplates(northwind)).templates).toEqual([
      template,
    ]);
    expect(await client.listTemplates({ organizationId })).toEqual(before);
  });
});

describe("mock display name control characters", () => {
  const organizationId = MOCK_IDS.acme;
  const invalid = {
    code: Code.InvalidArgument,
    rawMessage: "invalid name: must not contain control characters",
  };
  const names = [
    "a\u0000b",
    "a\u0001b",
    "a\u001fb",
    "a\u007fb",
    "a\u0085b",
    "a\u009fb",
  ];

  test("rejects interior control characters and leaves state unchanged", async () => {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const apiKeys = createClient(ApiKeyService, transport);
    const snapshots = createClient(SnapshotService, transport);
    const orgsBefore = await organizations.listOrganizations({});
    const keysBefore = await apiKeys.listApiKeys({ organizationId });
    const templatesBefore = await snapshots.listTemplates({ organizationId });

    for (const name of names) {
      await expect(
        organizations.createOrganization({ name }),
      ).rejects.toMatchObject(invalid);
      await expect(
        apiKeys.createApiKey({ organizationId, name }),
      ).rejects.toMatchObject(invalid);
      await expect(
        snapshots.createTemplate({
          organizationId,
          snapshotId: MOCK_IDS.snapshot,
          name,
        }),
      ).rejects.toMatchObject(invalid);
    }
    expect(await organizations.listOrganizations({})).toEqual(orgsBefore);
    expect(await apiKeys.listApiKeys({ organizationId })).toEqual(keysBefore);
    expect(await snapshots.listTemplates({ organizationId })).toEqual(
      templatesBefore,
    );
  });

  test("rejects edge control characters and leaves state unchanged", async () => {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const apiKeys = createClient(ApiKeyService, transport);
    const snapshots = createClient(SnapshotService, transport);
    const orgsBefore = await organizations.listOrganizations({});
    const keysBefore = await apiKeys.listApiKeys({ organizationId });
    const templatesBefore = await snapshots.listTemplates({ organizationId });

    for (const edge of ["\t", "\n", "\u0085", "\u0000", "\u001f", "\u007f"]) {
      for (const name of [`${edge}Acme`, `Acme${edge}`, `  ${edge}Acme `]) {
        await expect(
          organizations.createOrganization({ name }),
        ).rejects.toMatchObject(invalid);
        await expect(
          apiKeys.createApiKey({ organizationId, name }),
        ).rejects.toMatchObject(invalid);
        await expect(
          snapshots.createTemplate({
            organizationId,
            snapshotId: MOCK_IDS.snapshot,
            name,
          }),
        ).rejects.toMatchObject(invalid);
      }
    }
    expect(await organizations.listOrganizations({})).toEqual(orgsBefore);
    expect(await apiKeys.listApiKeys({ organizationId })).toEqual(keysBefore);
    expect(await snapshots.listTemplates({ organizationId })).toEqual(
      templatesBefore,
    );
  });

  test("still reports blank and over-long names first", async () => {
    const organizations = createClient(
      OrganizationService,
      createMockTransport(),
    );
    for (const name of ["", "   ", "\t", "\n", " \t\n "]) {
      await expect(
        organizations.createOrganization({ name }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "name is required",
      });
    }
    await expect(
      organizations.createOrganization({ name: "a".repeat(101) }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid name: must be at most 100 bytes",
    });
    // The limit applies to the raw name, as on the server: padding that
    // pushes a name over 100 bytes is rejected even though trimming would
    // shorten it.
    await expect(
      organizations.createOrganization({ name: ` ${"a".repeat(100)} ` }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid name: must be at most 100 bytes",
    });
    const { organization } = await organizations.createOrganization({
      name: "a".repeat(100),
    });
    expect(organization?.name).toBe("a".repeat(100));
  });

  test("stores and returns space-padded names and valid Unicode unchanged", async () => {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const apiKeys = createClient(ApiKeyService, transport);
    const snapshots = createClient(SnapshotService, transport);
    const name = "   한글 \u{1F600} \ufffd Org  ";

    const { organization } = await organizations.createOrganization({ name });
    expect(organization?.name).toBe(name);
    const listed = await organizations.listOrganizations({});
    expect(
      listed.organizations.find(
        ({ organizationId: id }) => id === organization?.organizationId,
      )?.name,
    ).toBe(name);

    const { apiKey } = await apiKeys.createApiKey({ organizationId, name });
    expect(apiKey?.name).toBe(name);
    expect(
      (await apiKeys.listApiKeys({ organizationId })).apiKeys.find(
        ({ apiKeyId }) => apiKeyId === apiKey?.apiKeyId,
      )?.name,
    ).toBe(name);

    const { template } = await snapshots.createTemplate({
      organizationId,
      snapshotId: MOCK_IDS.snapshot,
      name,
    });
    expect(template?.name).toBe(name);
    expect(
      (await snapshots.listTemplates({ organizationId })).templates.find(
        ({ templateId }) => templateId === template?.templateId,
      )?.name,
    ).toBe(name);
  });

  test("deduplicates templates by the raw name like the unique index", async () => {
    const snapshots = createClient(SnapshotService, createMockTransport());
    const request = { organizationId, snapshotId: MOCK_IDS.snapshot };
    await snapshots.createTemplate({ ...request, name: " Base " });
    // The server's UNIQUE (organization_id, name) compares the stored text, so
    // a differently padded name is a different template.
    await expect(
      snapshots.createTemplate({ ...request, name: " Base " }),
    ).rejects.toMatchObject({ code: Code.AlreadyExists });
    const { template } = await snapshots.createTemplate({
      ...request,
      name: "Base",
    });
    expect(template?.name).toBe("Base");
    await expect(
      snapshots.createTemplate({ ...request, name: "Base\t" }),
    ).rejects.toMatchObject(invalid);
  });
});

describe("mock billing", () => {
  afterEach(() => {
    rs.useRealTimers();
  });

  const organizationId = MOCK_IDS.acme;
  const ADMIN = "user-admin-jun";
  const MEMBER = "user-member-ada";
  const billing = (state: MockBillingState, userId?: string) =>
    createClient(
      BillingService,
      createMockTransport({ userId, billing: { [organizationId]: state } }),
    );
  const codeOf = async (call: Promise<unknown>) =>
    ((await call.catch((e: unknown) => e)) as ConnectError).code;
  const meters = [
    BillingMeter.RELAY_EGRESS,
    BillingMeter.R2_STORAGE,
    BillingMeter.CLASS_A_RPC,
    BillingMeter.CLASS_B_RPC,
  ];

  test("seeds each billing state", async () => {
    const cases = [
      [
        MockBillingState.AllowedLinked,
        BillingPhase.ALLOWED,
        BillingReason.UNSPECIFIED,
        true,
      ],
      [
        MockBillingState.BlockedUnlinked,
        BillingPhase.BLOCKED,
        BillingReason.ACCOUNT_REQUIRED,
        false,
      ],
      [
        MockBillingState.BlockedLinked,
        BillingPhase.BLOCKED,
        BillingReason.BLOCKED,
        true,
      ],
      [
        MockBillingState.Suspended,
        BillingPhase.SUSPENDED,
        BillingReason.SUSPENDED,
        true,
      ],
    ] as const;
    for (const [state, phase, reason, linked] of cases) {
      const res = await billing(state, MEMBER).getBillingStatus({
        organizationId,
      });
      expect(res.billing?.phase).toBe(phase);
      expect(res.billing?.reason).toBe(reason);
      expect(res.billing?.linked).toBe(linked);
      expect(res.billing?.suspendTime === undefined).toBe(
        phase === BillingPhase.ALLOWED,
      );
    }
  });

  test("returns this month's usage for every meter in order, with debt", async () => {
    const res = await billing(
      MockBillingState.BlockedLinked,
      ADMIN,
    ).getBillingUsage({ organizationId });
    expect(res.balanceUsdMicros).toBeLessThan(0n);
    expect(res.meterUsages.map((u) => u.meter)).toEqual(meters);
    expect(
      res.meterUsages.some(
        (u) => u.amountUsdMicros > 0n && u.amountUsdMicros < 10_000n,
      ),
    ).toBe(true);
  });

  test("returns seeded usage only in the UTC month that it belongs to", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(Date.UTC(2026, 10, 30, 23, 59));
    const client = billing(MockBillingState.AllowedLinked, ADMIN);
    const seeded = await client.getBillingUsage({ organizationId });
    expect(seeded.monthStart).toEqual(timestampFromMs(Date.UTC(2026, 10, 1)));
    expect(seeded.meterUsages.map((u) => u.meter)).toEqual(meters);
    expect(seeded.meterUsages.every((u) => u.quantity > 0n)).toBe(true);
    expect(seeded.meterUsages.every((u) => u.amountUsdMicros > 0n)).toBe(true);

    rs.setSystemTime(Date.UTC(2026, 11, 1, 0, 1));
    const next = await client.getBillingUsage({ organizationId });
    expect(next.monthStart).toEqual(timestampFromMs(Date.UTC(2026, 11, 1)));
    expect(
      next.meterUsages.map((u) => [u.meter, u.quantity, u.amountUsdMicros]),
    ).toEqual(meters.map((meter) => [meter, 0n, 0n]));
    expect(next.balanceUsdMicros).toBe(seeded.balanceUsdMicros);
  });

  test("applies the role matrix", async () => {
    const state = MockBillingState.AllowedLinked;
    expect(
      await codeOf(billing(state, MEMBER).getBillingUsage({ organizationId })),
    ).toBe(Code.PermissionDenied);
    expect(
      await codeOf(
        billing(state, ADMIN).listLinkableBillingAccounts({ organizationId }),
      ),
    ).toBe(Code.PermissionDenied);
    expect(
      await codeOf(
        billing(state, ADMIN).unlinkBillingAccount({ organizationId }),
      ),
    ).toBe(Code.PermissionDenied);
    expect(
      await codeOf(
        billing(state, "user-stranger").getBillingStatus({ organizationId }),
      ),
    ).toBe(Code.NotFound);
  });

  test("fails usage without a link", async () => {
    expect(
      await codeOf(
        billing(MockBillingState.BlockedUnlinked).getBillingUsage({
          organizationId,
        }),
      ),
    ).toBe(Code.FailedPrecondition);
  });

  test("links, rejects another link and unlinks into a block at once", async () => {
    // Distinct times for setup, link and unlink, so that a block start copied
    // from an earlier step, or cut to whole seconds, cannot pass.
    const setupTime = 1_750_000_000_111;
    const linkTime = setupTime + 60_000;
    const unlinkTime = linkTime + 60_456;
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(setupTime);
    const client = billing(MockBillingState.BlockedUnlinked);
    const { billingAccounts } = await client.listLinkableBillingAccounts({
      organizationId,
    });
    expect(billingAccounts.length).toBeGreaterThan(0);
    rs.setSystemTime(linkTime);
    const linked = await client.linkBillingAccount({
      organizationId,
      billingAccountId: MOCK_IDS.acmeBillingAccount,
    });
    expect(linked.billing?.phase).toBe(BillingPhase.ALLOWED);
    expect(linked.billingAccountName).toBe("Acme Robotics billing");
    expect(
      await codeOf(
        client.linkBillingAccount({
          organizationId,
          billingAccountId: MOCK_IDS.labBillingAccount,
        }),
      ),
    ).toBe(Code.AlreadyExists);
    rs.setSystemTime(unlinkTime);
    const unlinked = await client.unlinkBillingAccount({ organizationId });
    expect(unlinked.billing?.phase).toBe(BillingPhase.BLOCKED);
    expect(unlinked.billing?.reason).toBe(BillingReason.ACCOUNT_REQUIRED);
    // The new block starts at the unlink, after the earlier one ended.
    expect(unlinked.billing?.blockedSince).toEqual(timestampFromMs(unlinkTime));
  });

  test("keeps an earlier block start when a blocked organization unlinks", async () => {
    const client = billing(MockBillingState.BlockedLinked);
    const before = await client.getBillingStatus({ organizationId });
    const after = await client.unlinkBillingAccount({ organizationId });
    expect(after.billing?.reason).toBe(BillingReason.ACCOUNT_REQUIRED);
    expect(after.billing?.blockedSince).toEqual(before.billing?.blockedSince);
  });

  test("retains the billing pause through nonpayment and skips a sandbox deleted before recovery", async () => {
    const transport = createMockTransport({
      billing: { [organizationId]: MockBillingState.Suspended },
      extraSandboxes: 1,
    });
    const client = createClient(BillingService, transport);
    const sandboxes = createClient(SandboxService, transport);
    const { billing: before } = await client.getBillingStatus({
      organizationId,
    });
    const { sandboxes: suspended } = await sandboxes.listSandboxes({
      organizationId,
    });
    const extra = suspended.find((sandbox) => sandbox.labels.extra === "0")!;
    expect(
      suspended.find((sandbox) => sandbox.sandboxId === MOCK_IDS.runningSandbox)
        ?.state,
    ).toBe(SandboxState.PAUSED);
    expect(extra.state).toBe(SandboxState.PAUSED);

    await client.unlinkBillingAccount({ organizationId });
    const { billing: nonpaying } = await client.linkBillingAccount({
      organizationId,
      billingAccountId: MOCK_IDS.labBillingAccount,
    });
    expect(nonpaying?.blockedSince).toEqual(before?.blockedSince);
    expect(nonpaying?.phase).toBe(BillingPhase.SUSPENDED);
    const { sandbox: stillPaused } = await sandboxes.getSandbox({
      organizationId,
      sandboxId: extra.sandboxId,
    });
    expect(stillPaused?.state).toBe(SandboxState.PAUSED);

    const deleted = await sandboxes.deleteSandbox({
      organizationId,
      sandboxId: MOCK_IDS.runningSandbox,
    });
    // Assert the expected state literally: the reply of the operation under
    // test must not be its own oracle.
    expect(deleted.sandbox?.state).toBe(SandboxState.DELETED);
    await client.unlinkBillingAccount({ organizationId });
    await client.linkBillingAccount({
      organizationId,
      billingAccountId: MOCK_IDS.acmeBillingAccount,
    });
    const afterRecovery = await sandboxes.getSandbox({
      organizationId,
      sandboxId: MOCK_IDS.runningSandbox,
    });
    expect(afterRecovery.sandbox?.state).toBe(SandboxState.DELETED);
    expect(afterRecovery).toMatchObject({ sandbox: deleted.sandbox });
    const { sandbox: recovered } = await sandboxes.getSandbox({
      organizationId,
      sandboxId: extra.sandboxId,
    });
    expect(recovered?.state).toBe(SandboxState.RUNNING);
  });

  test("an ownership transfer removes the link", async () => {
    const transport = createMockTransport();
    await createClient(OrganizationService, transport).transferOwnership({
      organizationId,
      userId: ADMIN,
    });
    const res = await createClient(BillingService, transport).getBillingStatus({
      organizationId,
    });
    expect(res.billing?.linked).toBe(false);
    expect(res.billing?.reason).toBe(BillingReason.ACCOUNT_REQUIRED);
  });

  test("checks billing before resuming an unreachable sandbox", async () => {
    const transport = createMockTransport({
      billing: { [organizationId]: MockBillingState.BlockedLinked },
    });
    const error = (await createClient(SandboxService, transport)
      .resumeSandbox({ organizationId, sandboxId: MOCK_IDS.unreachableSandbox })
      .catch((e: unknown) => e)) as ConnectError;
    expect(error.code).toBe(Code.ResourceExhausted);
    expect(error.rawMessage).toContain("https://accounts.delino.io");
    expect(error.findDetails(ErrorDetailSchema)[0]?.billingReason).toBe(
      BillingReason.BLOCKED,
    );
  });
});

describe("mock organization list paging", () => {
  async function withExtras(count: number) {
    const client = createClient(OrganizationService, createMockTransport());
    for (let i = 0; i < count; i++) {
      await client.createOrganization({ name: `Extra ${i}` });
    }
    return client;
  }

  test("returns the first 50 rows by default and a token after a full page", async () => {
    const client = await withExtras(60);
    const first = await client.listOrganizations({});
    expect(first.organizations).toHaveLength(50);
    expect(first.nextPageToken).not.toBe("");
    const second = await client.listOrganizations({
      pageToken: first.nextPageToken,
    });
    // 2 seeded and 60 created organizations.
    expect(second.organizations).toHaveLength(12);
    expect(second.nextPageToken).toBe("");
  });

  test("walks every page once, in order, with the caller's role", async () => {
    const client = await withExtras(4);
    const ids = await walkFixturePages(6, 2, async (request) => {
      const page = await client.listOrganizations(request);
      return {
        rows: page.organizations.map((o) => o.organizationId),
        nextPageToken: page.nextPageToken,
      };
    });
    const all = await client.listOrganizations({ pageSize: 200 });
    expect(ids).toEqual(all.organizations.map((o) => o.organizationId));
    expect(new Set(ids).size).toBe(6);
    expect(
      all.organizations.find((o) => o.organizationId === MOCK_IDS.northwind)!
        .callerRole,
    ).toBe(Role.MEMBER);
  });

  test("returns a token and then an empty last page when the rows fill the page exactly", async () => {
    const client = createClient(OrganizationService, createMockTransport());
    const first = await client.listOrganizations({ pageSize: 2 });
    expect(first.organizations).toHaveLength(2);
    expect(first.nextPageToken).not.toBe("");
    const last = await client.listOrganizations({
      pageSize: 2,
      pageToken: first.nextPageToken,
    });
    expect(last.organizations).toHaveLength(0);
    expect(last.nextPageToken).toBe("");
  });

  test("rejects a malformed page token", async () => {
    const client = createClient(OrganizationService, createMockTransport());
    const error = await client
      .listOrganizations({ pageToken: "unknown" })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.InvalidArgument);
  });
});

describe("mock timed billing suspension", () => {
  const organizationId = MOCK_IDS.acme;
  const sandboxId = MOCK_IDS.runningSandbox;
  const dayMs = 24 * 60 * 60 * 1000;
  const startTime = 1_750_000_000_000;

  afterEach(() => {
    rs.useRealTimers();
  });

  const setup = () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(startTime);
    const transport = createMockTransport({
      billing: { [organizationId]: MockBillingState.AllowedLinked },
    });
    return {
      billing: createClient(BillingService, transport),
      sandboxes: createClient(SandboxService, transport),
    };
  };
  const stateOf = async (sandboxes: ReturnType<typeof setup>["sandboxes"]) =>
    (await sandboxes.getSandbox({ organizationId, sandboxId })).sandbox?.state;

  // The seeded sandbox that is PAUSED independently of billing.
  const pausedStateOf = async (
    sandboxes: ReturnType<typeof setup>["sandboxes"],
  ) =>
    (
      await sandboxes.getSandbox({
        organizationId,
        sandboxId: MOCK_IDS.pausedSandbox,
      })
    ).sandbox?.state;

  test("keeps sandboxes running until the suspension deadline", async () => {
    const { billing, sandboxes } = setup();
    await billing.unlinkBillingAccount({ organizationId });

    rs.setSystemTime(startTime + 3 * dayMs - 1);
    expect(
      (await billing.getBillingStatus({ organizationId })).billing?.phase,
    ).toBe(BillingPhase.BLOCKED);
    expect(await stateOf(sandboxes)).toBe(SandboxState.RUNNING);
  });

  test("pauses running sandboxes once the deadline passes", async () => {
    const { billing, sandboxes } = setup();
    await billing.unlinkBillingAccount({ organizationId });

    rs.setSystemTime(startTime + 3 * dayMs + 60_000);
    expect(
      (await billing.getBillingStatus({ organizationId })).billing?.phase,
    ).toBe(BillingPhase.SUSPENDED);
    expect(await stateOf(sandboxes)).toBe(SandboxState.PAUSED);
    const listed = await sandboxes.listSandboxes({ organizationId });
    expect(listed.sandboxes.find((s) => s.sandboxId === sandboxId)?.state).toBe(
      SandboxState.PAUSED,
    );
  });

  test("pauses on a sandbox read alone and resumes only billing-paused sandboxes on payment", async () => {
    const { billing, sandboxes } = setup();
    // The seeded paused sandbox is not billing-paused: it must stay PAUSED
    // before suspension and after payment resumes billing-paused sandboxes.
    expect(await pausedStateOf(sandboxes)).toBe(SandboxState.PAUSED);
    await billing.unlinkBillingAccount({ organizationId });
    rs.setSystemTime(startTime + 3 * dayMs + 60_000);
    // No billing read first: the sandbox read triggers the transition.
    expect(await stateOf(sandboxes)).toBe(SandboxState.PAUSED);
    // Repeated reads stay paused (idempotent).
    expect(await stateOf(sandboxes)).toBe(SandboxState.PAUSED);

    const linkable = await billing.listLinkableBillingAccounts({
      organizationId,
    });
    const account = linkable.billingAccounts[0];
    if (!account) throw new Error("no linkable billing account");
    await billing.linkBillingAccount({
      organizationId,
      billingAccountId: account.billingAccountId,
    });
    expect(await stateOf(sandboxes)).toBe(SandboxState.RUNNING);
    expect(await pausedStateOf(sandboxes)).toBe(SandboxState.PAUSED);
  });

  test("keeps a seeded suspension paused", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(startTime);
    const transport = createMockTransport({
      billing: { [organizationId]: MockBillingState.Suspended },
    });
    const sandboxes = createClient(SandboxService, transport);
    expect(await stateOf(sandboxes)).toBe(SandboxState.PAUSED);
  });

  describe("an overridden linked billing account", () => {
    const overridden = (
      overrides: Partial<MockBillingAccount>,
      billing: Record<string, MockBillingState> = {
        [organizationId]: MockBillingState.AllowedLinked,
      },
    ) => {
      rs.useFakeTimers({ toFake: ["Date"] });
      rs.setSystemTime(startTime);
      const transport = createMockTransport({
        billing,
        linkableBillingAccounts: [
          { ...MOCK_BILLING_ACCOUNTS[0]!, ...overrides },
        ],
      });
      return {
        billing: createClient(BillingService, transport),
        sandboxes: createClient(SandboxService, transport),
      };
    };
    const seconds = (ms: number) => BigInt(ms / 1000);

    test("keeps one blocked start and deadline across reads, then suspends", async () => {
      const { billing, sandboxes } = overridden({ balanceUsdMicros: 0n });

      const first = (await billing.getBillingStatus({ organizationId }))
        .billing;
      expect(first?.phase).toBe(BillingPhase.BLOCKED);
      expect(first?.blockedSince?.seconds).toBe(seconds(startTime));
      expect(first?.suspendTime?.seconds).toBe(seconds(startTime + 3 * dayMs));

      rs.setSystemTime(startTime + 2 * dayMs);
      const later = (await billing.getBillingStatus({ organizationId }))
        .billing;
      expect(later?.phase).toBe(BillingPhase.BLOCKED);
      expect(later?.blockedSince?.seconds).toBe(first?.blockedSince?.seconds);
      expect(later?.suspendTime?.seconds).toBe(first?.suspendTime?.seconds);
      expect(await stateOf(sandboxes)).toBe(SandboxState.RUNNING);

      rs.setSystemTime(startTime + 3 * dayMs + 60_000);
      const suspended = (await billing.getBillingStatus({ organizationId }))
        .billing;
      expect(suspended?.phase).toBe(BillingPhase.SUSPENDED);
      expect(suspended?.blockedSince?.seconds).toBe(
        first?.blockedSince?.seconds,
      );
      expect(await stateOf(sandboxes)).toBe(SandboxState.PAUSED);
    });

    test("treats an inactive subscription like a zero balance", async () => {
      const { billing } = overridden({ subscriptionActive: false });
      rs.setSystemTime(startTime + 3 * dayMs + 60_000);
      expect(
        (await billing.getBillingStatus({ organizationId })).billing?.phase,
      ).toBe(BillingPhase.SUSPENDED);
    });

    test("keeps a positive balance allowed", async () => {
      const { billing, sandboxes } = overridden({ balanceUsdMicros: 5n });
      rs.setSystemTime(startTime + 10 * dayMs);
      const status = (await billing.getBillingStatus({ organizationId }))
        .billing;
      expect(status?.phase).toBe(BillingPhase.ALLOWED);
      expect(status?.blockedSince).toBeUndefined();
      expect(await stateOf(sandboxes)).toBe(SandboxState.RUNNING);
    });

    test("preserves an explicitly seeded block start", async () => {
      const { billing, sandboxes } = overridden(
        { balanceUsdMicros: 0n },
        { [organizationId]: MockBillingState.Suspended },
      );
      // The Suspended seed carries its own block start, four days before the
      // transport was created; it must not be re-anchored.
      const status = (await billing.getBillingStatus({ organizationId }))
        .billing;
      expect(status?.blockedSince?.seconds).toBe(
        seconds(startTime - 4 * dayMs),
      );
      expect(await stateOf(sandboxes)).toBe(SandboxState.PAUSED);
    });
  });
});

describe("mock updateMemberRole", () => {
  const organizationId = MOCK_IDS.acme;
  const ada = "user-member-ada";

  const rolesOf = async (client: ReturnType<typeof memberClient>) => {
    const { members } = await client.listMembers({ organizationId });
    return members.map((m) => [m.userId, m.role]);
  };
  const memberClient = (transport = createMockTransport()) =>
    createClient(MemberService, transport);

  test("rejects an omitted role before the member lookup", async () => {
    const client = memberClient();
    const before = await rolesOf(client);
    const error = await client
      .updateMemberRole({ organizationId, userId: ada })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.InvalidArgument);
    expect(await rolesOf(client)).toEqual(before);
  });

  for (const [name, role] of [
    ["an unspecified role", Role.UNSPECIFIED],
    ["an unknown numeric role", 99 as Role],
    ["the owner role", Role.OWNER],
  ] as const) {
    test(`rejects ${name} and changes nothing`, async () => {
      const client = memberClient();
      const before = await rolesOf(client);
      const error = await client
        .updateMemberRole({ organizationId, userId: ada, role })
        .catch((e: unknown) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect((error as ConnectError).code).toBe(Code.InvalidArgument);
      expect(await rolesOf(client)).toEqual(before);
    });
  }

  test("validates the role before it looks the member up", async () => {
    const error = await memberClient()
      .updateMemberRole({
        organizationId,
        userId: "user-unknown",
        role: Role.OWNER,
      })
      .catch((e: unknown) => e);
    expect((error as ConnectError).code).toBe(Code.InvalidArgument);
  });

  test("still changes a member between admin and member", async () => {
    const client = memberClient();
    const promoted = await client.updateMemberRole({
      organizationId,
      userId: ada,
      role: Role.ADMIN,
    });
    expect(promoted.member?.role).toBe(Role.ADMIN);
    const afterPromotion = await client.listMembers({ organizationId });
    expect(afterPromotion.members.find((m) => m.userId === ada)?.role).toBe(
      Role.ADMIN,
    );
    const demoted = await client.updateMemberRole({
      organizationId,
      userId: ada,
      role: Role.MEMBER,
    });
    expect(demoted.member?.role).toBe(Role.MEMBER);
    const { members } = await client.listMembers({ organizationId });
    expect(members.find((m) => m.userId === ada)?.role).toBe(Role.MEMBER);
  });

  test("a valid role for the current owner is PermissionDenied", async () => {
    const client = memberClient();
    const before = await rolesOf(client);
    const error = await client
      .updateMemberRole({
        organizationId,
        userId: MOCK_USER,
        role: Role.MEMBER,
      })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.PermissionDenied);
    expect(await rolesOf(client)).toEqual(before);
  });
});

describe("mock member pagination", () => {
  const organizationId = MOCK_IDS.acme;
  const admin = "user-admin-jun";
  const member = "user-member-ada";

  test("lists members in seeded order and ends after an empty page", async () => {
    const client = createClient(MemberService, createMockTransport());
    const first = await client.listMembers({ organizationId });
    expect(first.members.map((row) => row.userId)).toEqual([
      MOCK_USER,
      admin,
      member,
    ]);
    expect(first.nextPageToken).toBe("");
    expect(first.members[0]).toMatchObject({
      organizationId,
      userId: MOCK_USER,
      role: Role.OWNER,
      displayName: "Mina Kim",
      joinTime: expect.any(Object),
    });
    expect(first.members[0]).not.toHaveProperty("membershipId");

    let pageToken = "";
    for (const row of first.members) {
      const page = await client.listMembers({
        organizationId,
        pageSize: 1,
        pageToken,
      });
      expect(page.members).toEqual([row]);
      expect(page.nextPageToken).not.toBe("");
      pageToken = page.nextPageToken;
    }
    const end = await client.listMembers({
      organizationId,
      pageSize: 1,
      pageToken,
    });
    expect(end.members).toEqual([]);
    expect(end.nextPageToken).toBe("");
  });

  test("defaults to 50 rows and caps a larger request at 200", async () => {
    const client = createClient(
      MemberService,
      createMockTransport({ extraMembers: 198 }),
    );
    const defaults = await client.listMembers({ organizationId });
    expect(defaults.members).toHaveLength(50);
    expect(defaults.nextPageToken).not.toBe("");

    const first = await client.listMembers({ organizationId, pageSize: 500 });
    expect(first.members).toHaveLength(200);
    expect(first.nextPageToken).not.toBe("");
    const last = await client.listMembers({
      organizationId,
      pageSize: 500,
      pageToken: first.nextPageToken,
    });
    expect(last.members.map((row) => row.userId)).toEqual(["user-extra-198"]);
    expect(last.nextPageToken).toBe("");
  });

  test("continues after the cursor membership is removed", async () => {
    const client = createClient(MemberService, createMockTransport());
    const first = await client.listMembers({ organizationId, pageSize: 2 });
    expect(first.members.map((row) => row.userId)).toEqual([MOCK_USER, admin]);
    expect(first.nextPageToken).not.toBe("");

    await client.removeMember({ organizationId, userId: admin });
    const roster = await client.listMembers({ organizationId });
    expect(roster.members.map((row) => row.userId)).not.toContain(admin);
    const next = await client.listMembers({
      organizationId,
      pageSize: 2,
      pageToken: first.nextPageToken,
    });
    expect(next.members.map((row) => row.userId)).toEqual([member]);
    expect(next.nextPageToken).toBe("");
  });

  test("places a returning user after their former membership cursor", async () => {
    const transportFor = createMockTransportFactory();
    const client = createClient(MemberService, transportFor(admin));
    const owner = createClient(MemberService, transportFor());
    const first = await client.listMembers({ organizationId, pageSize: 2 });
    expect(first.members.at(-1)?.userId).toBe(admin);
    expect(first.nextPageToken).not.toBe("");
    const { invitationSecret } = await owner.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });

    await client.removeMember({ organizationId, userId: admin });
    const { member: rejoined } = await client.acceptInvitation({
      invitationSecret,
    });
    const next = await client.listMembers({
      organizationId,
      pageSize: 2,
      pageToken: first.nextPageToken,
    });
    expect(next.members.map((row) => row.userId)).toEqual([member, admin]);
    expect(next.members.at(-1)).toEqual(rejoined);
    expect(rejoined?.role).toBe(Role.MEMBER);
  });

  test("authorizes the organization before validating pagination", async () => {
    const client = createClient(MemberService, createMockTransport());
    for (const invalid of [{ pageSize: -1 }, { pageToken: "not-a-token" }]) {
      await expect(
        client.listMembers({ organizationId, ...invalid }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
      await expect(
        client.listMembers({ organizationId: MOCK_IDS.contoso, ...invalid }),
      ).rejects.toMatchObject({ code: Code.NotFound });
    }
    await expect(
      client.listMembers({
        organizationId: uuidV7(),
        pageToken: "not-a-token",
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });
});

describe("mock organization and membership timestamps", () => {
  afterEach(() => {
    rs.useRealTimers();
  });

  test("starts the billing block at creation even when the clock advances", async () => {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const billing = createClient(BillingService, transport);

    let clock = Date.UTC(2026, 10, 20);
    const dateNow = rs.spyOn(Date, "now").mockImplementation(() => clock++);
    try {
      const { organization } = await organizations.createOrganization({
        name: "Fabrikam",
      });
      const { billing: status } = await billing.getBillingStatus({
        organizationId: organization!.organizationId,
      });
      expect(status?.blockedSince).toEqual(organization!.createTime);
    } finally {
      dateNow.mockRestore();
    }
  });

  test("records mutation times and keeps historical seed timestamps", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    const start = Date.UTC(2026, 10, 20);
    rs.setSystemTime(start);
    const transport = createMockTransport({
      extraMembers: 1,
      billing: { [MOCK_IDS.acme]: MockBillingState.BlockedLinked },
    });
    const organizations = createClient(OrganizationService, transport);
    const members = createClient(MemberService, transport);
    const billing = createClient(BillingService, transport);

    const createdAt = start + 12_345;
    rs.setSystemTime(createdAt);
    const { organization } = await organizations.createOrganization({
      name: "Fabrikam",
    });
    const createTime = timestampFromMs(createdAt);
    expect(organization?.createTime).toEqual(createTime);

    rs.setSystemTime(createdAt + 1000);
    const organizationId = organization!.organizationId;
    const readback = await organizations.getOrganization({ organizationId });
    expect(readback.organization).toEqual(organization);
    const { organizations: listed } = await organizations.listOrganizations({});
    expect(listed.find((row) => row.organizationId === organizationId)).toEqual(
      organization,
    );
    const { billing: status } = await billing.getBillingStatus({
      organizationId,
    });
    expect(status).toMatchObject({
      reason: BillingReason.ACCOUNT_REQUIRED,
      blockedSince: createTime,
    });
    const created = await members.listMembers({ organizationId });
    expect(created.members).toMatchObject([
      { userId: MOCK_USER, role: Role.OWNER, joinTime: createTime },
    ]);

    const acceptedAt = start + 60 * 60 * 1000;
    rs.setSystemTime(acceptedAt);
    const { member } = await members.acceptInvitation({
      invitationSecret: MOCK_INVITATION_SECRET,
    });
    expect(member).toMatchObject({
      userId: MOCK_USER,
      role: Role.MEMBER,
      joinTime: timestampFromMs(acceptedAt),
    });
    const contoso = await members.listMembers({
      organizationId: MOCK_IDS.contoso,
    });
    expect(contoso.members.find((row) => row.userId === MOCK_USER)).toEqual(
      member,
    );

    const acme = await members.listMembers({ organizationId: MOCK_IDS.acme });
    const northwind = await members.listMembers({
      organizationId: MOCK_IDS.northwind,
    });
    expect(acme.members.at(-1)?.userId).toBe("user-extra-001");
    const seeded = [
      ...acme.members,
      ...northwind.members,
      ...contoso.members.filter((row) => row.userId !== MOCK_USER),
    ];
    for (const row of seeded) {
      expect(row.joinTime).toEqual(timestampFromMs(Date.UTC(2026, 9, 21)));
    }
    for (const organizationId of [
      MOCK_IDS.acme,
      MOCK_IDS.northwind,
      MOCK_IDS.contoso,
    ]) {
      const { organization: seededOrganization } =
        await organizations.getOrganization({ organizationId });
      expect(seededOrganization?.createTime).toEqual(
        timestampFromMs(Date.UTC(2026, 8, 21)),
      );
    }
    const acmeBilling = await billing.getBillingStatus({
      organizationId: MOCK_IDS.acme,
    });
    expect(acmeBilling.billing?.blockedSince).toEqual(
      timestampFromMs(Date.UTC(2026, 10, 19)),
    );
    const northwindBilling = await billing.getBillingStatus({
      organizationId: MOCK_IDS.northwind,
    });
    expect(northwindBilling.billing?.blockedSince).toEqual(
      timestampFromMs(Date.UTC(2026, 10, 16)),
    );
  });
});

describe("mock removeMember", () => {
  const organizationId = MOCK_IDS.acme;
  const admin = "user-admin-jun";
  const member = "user-member-ada";
  const unknown = "user-unknown";

  const memberClient = (userId: string) =>
    createClient(MemberService, createMockTransport({ userId }));

  for (const [role, caller] of [
    ["owner", MOCK_USER],
    ["admin", admin],
  ] as const) {
    test(`rejects an unknown target for an ${role} without changing members`, async () => {
      const client = memberClient(caller);
      const before = await client.listMembers({ organizationId });

      await expect(
        client.removeMember({ organizationId, userId: unknown }),
      ).rejects.toMatchObject({
        code: Code.NotFound,
        rawMessage: "member not found",
      });
      expect(await client.listMembers({ organizationId })).toEqual(before);
    });

    test(`rejects an empty target for an ${role} without changing members`, async () => {
      const client = memberClient(caller);
      const before = await client.listMembers({ organizationId });

      await expect(
        client.removeMember({ organizationId, userId: "" }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "invalid user_id: is required",
      });
      expect(await client.listMembers({ organizationId })).toEqual(before);
    });
  }

  test("checks member permissions before validating or looking up the target", async () => {
    const client = memberClient(member);
    for (const userId of [unknown, ""]) {
      await expect(
        client.removeMember({ organizationId, userId }),
      ).rejects.toMatchObject({ code: Code.PermissionDenied });
    }
  });

  test("removes an existing member", async () => {
    const client = memberClient(MOCK_USER);
    const { members } = await client.listMembers({ organizationId });
    expect(members.map((entry) => entry.userId)).toContain(member);

    await client.removeMember({ organizationId, userId: member });

    expect((await client.listMembers({ organizationId })).members).toEqual(
      members.filter((entry) => entry.userId !== member),
    );
  });

  test("allows a member to leave the organization", async () => {
    const client = memberClient(member);

    await client.removeMember({ organizationId, userId: member });

    await expect(client.listMembers({ organizationId })).rejects.toMatchObject({
      code: Code.NotFound,
    });
  });

  test("blocks the owner from leaving", async () => {
    await expect(
      memberClient(MOCK_USER).removeMember({
        organizationId,
        userId: MOCK_USER,
      }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
  });

  test("blocks an admin from removing the owner", async () => {
    await expect(
      memberClient(admin).removeMember({ organizationId, userId: MOCK_USER }),
    ).rejects.toMatchObject({
      code: Code.PermissionDenied,
      rawMessage: "the owner cannot be removed",
    });
  });
});

describe("mock enrollment token expiry", () => {
  const organizationId = MOCK_IDS.acme;
  const T0 = Date.UTC(2026, 0, 1, 12, 0, 0);

  afterEach(() => {
    rs.useRealTimers();
  });

  const createShortToken = async (
    client: ReturnType<typeof createClient<typeof DeviceService>>,
    seconds: number,
  ) => {
    const { token } = await client.createEnrollmentToken({
      organizationId,
      ttl: { seconds: BigInt(seconds) },
    });
    return token!.enrollmentTokenId;
  };
  const stateOf = async (
    client: ReturnType<typeof createClient<typeof DeviceService>>,
    id: string,
  ) => {
    const { tokens } = await client.listEnrollmentTokens({ organizationId });
    return tokens.find((t) => t.enrollmentTokenId === id)?.state;
  };

  test("lists a one-nanosecond token as pending until the clock advances", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(T0 + 750);
    const client = createClient(DeviceService, createMockTransport());

    const { token } = await client.createEnrollmentToken({
      organizationId,
      ttl: { nanos: 1 },
    });

    expect(token?.expireTime).toMatchObject({
      seconds: BigInt(T0 / 1000),
      nanos: 750_000_001,
    });
    expect(await stateOf(client, token!.enrollmentTokenId)).toBe(
      EnrollmentTokenState.PENDING,
    );
    rs.setSystemTime(T0 + 751);
    expect(await stateOf(client, token!.enrollmentTokenId)).toBe(
      EnrollmentTokenState.EXPIRED,
    );
  });

  test("uses one creation time when the clock advances during a request", async () => {
    let clock = T0;
    const dateNow = rs.spyOn(Date, "now").mockImplementation(() => clock++);
    try {
      const client = createClient(DeviceService, createMockTransport());

      const { token } = await client.createEnrollmentToken({
        organizationId,
        ttl: { seconds: 1n, nanos: 500_000_000 },
      });

      const { createTime, expireTime } = token!;
      const elapsedNanos =
        (expireTime!.seconds - createTime!.seconds) * 1_000_000_000n +
        BigInt(expireTime!.nanos - createTime!.nanos);
      expect(elapsedNanos).toBe(1_500_000_000n);
    } finally {
      dateNow.mockRestore();
    }
  });

  test("checks the caller's role and billing before validating the TTL", async () => {
    const billing = { [organizationId]: MockBillingState.BlockedUnlinked };
    const member = createClient(
      DeviceService,
      createMockTransport({ userId: "user-member-ada", billing }),
    );
    const owner = createClient(DeviceService, createMockTransport({ billing }));
    const request = { organizationId, ttl: { seconds: 0n } };
    const before = await owner.listEnrollmentTokens({ organizationId });

    await expect(member.createEnrollmentToken(request)).rejects.toMatchObject({
      code: Code.PermissionDenied,
    });
    await expect(owner.createEnrollmentToken(request)).rejects.toMatchObject({
      code: Code.ResourceExhausted,
    });
    expect(await owner.listEnrollmentTokens({ organizationId })).toEqual(
      before,
    );
  });

  test("an unused token is PENDING before expiry and EXPIRED at and after it", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(T0);
    const client = createClient(DeviceService, createMockTransport());
    const id = await createShortToken(client, 1);

    expect(await stateOf(client, id)).toBe(EnrollmentTokenState.PENDING);
    rs.setSystemTime(T0 + 999);
    expect(await stateOf(client, id)).toBe(EnrollmentTokenState.PENDING);
    rs.setSystemTime(T0 + 1000);
    expect(await stateOf(client, id)).toBe(EnrollmentTokenState.EXPIRED);
    rs.setSystemTime(T0 + 2000);
    expect(await stateOf(client, id)).toBe(EnrollmentTokenState.EXPIRED);
  });

  test("the list returns a copy and keeps the stored record and the order", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(T0);
    const client = createClient(DeviceService, createMockTransport());
    const first = await createShortToken(client, 1);
    const second = await createShortToken(client, 3600);
    const idsOf = async () =>
      (await client.listEnrollmentTokens({ organizationId })).tokens.map(
        (t) => t.enrollmentTokenId,
      );
    const before = await idsOf();
    // The control plane lists in ascending ID order, so new tokens come last.
    expect(before.slice(-2)).toEqual([first, second]);

    rs.setSystemTime(T0 + 2000);
    expect(await idsOf()).toEqual(before);
    expect(await stateOf(client, first)).toBe(EnrollmentTokenState.EXPIRED);
    expect(await stateOf(client, second)).toBe(EnrollmentTokenState.PENDING);

    // The stored record is still pending, so the clock moving back shows it.
    rs.setSystemTime(T0);
    expect(await stateOf(client, first)).toBe(EnrollmentTokenState.PENDING);
  });

  test("a used and a revoked token keep their state after expiry", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(T0);
    const client = createClient(DeviceService, createMockTransport());
    const revoked = await createShortToken(client, 1);
    await client.revokeEnrollmentToken({
      organizationId,
      enrollmentTokenId: revoked,
    });
    const used = (
      await client.listEnrollmentTokens({ organizationId })
    ).tokens.find((t) => t.state === EnrollmentTokenState.USED);
    expect(used).toBeDefined();

    rs.setSystemTime(T0 + 3 * 24 * 3600 * 1000);
    expect(await stateOf(client, revoked)).toBe(EnrollmentTokenState.REVOKED);
    expect(await stateOf(client, used!.enrollmentTokenId)).toBe(
      EnrollmentTokenState.USED,
    );
  });
});

describe("mock revokeEnrollmentToken", () => {
  const organizationId = MOCK_IDS.acme;

  test("revokes a pending token and a repeated revoke returns it again", async () => {
    const client = createClient(DeviceService, createMockTransport());
    const { token } = await client.createEnrollmentToken({
      organizationId,
      ttl: { seconds: 3600n },
    });
    const enrollmentTokenId = token!.enrollmentTokenId;
    expect(token?.state).toBe(EnrollmentTokenState.PENDING);

    const first = await client.revokeEnrollmentToken({
      organizationId,
      enrollmentTokenId,
    });
    expect(first.token?.state).toBe(EnrollmentTokenState.REVOKED);
    expect(first.token?.enrollmentTokenId).toBe(enrollmentTokenId);

    const second = await client.revokeEnrollmentToken({
      organizationId,
      enrollmentTokenId,
    });
    expect(second.token?.state).toBe(EnrollmentTokenState.REVOKED);
    expect(second.token?.enrollmentTokenId).toBe(enrollmentTokenId);

    const { tokens } = await client.listEnrollmentTokens({ organizationId });
    expect(
      tokens.filter((t) => t.enrollmentTokenId === enrollmentTokenId),
    ).toHaveLength(1);
    expect(
      tokens.find((t) => t.enrollmentTokenId === enrollmentTokenId)?.state,
    ).toBe(EnrollmentTokenState.REVOKED);
  });

  test("a used token still fails with FailedPrecondition and stays used", async () => {
    const client = createClient(DeviceService, createMockTransport());
    const { tokens } = await client.listEnrollmentTokens({ organizationId });
    const used = tokens.find((t) => t.state === EnrollmentTokenState.USED);
    expect(used).toBeDefined();

    const error = await client
      .revokeEnrollmentToken({
        organizationId,
        enrollmentTokenId: used!.enrollmentTokenId,
      })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.FailedPrecondition);

    const after = await client.listEnrollmentTokens({ organizationId });
    expect(
      after.tokens.find((t) => t.enrollmentTokenId === used!.enrollmentTokenId)
        ?.state,
    ).toBe(EnrollmentTokenState.USED);
  });

  test("an unknown token is NotFound", async () => {
    const client = createClient(DeviceService, createMockTransport());
    const error = await client
      .revokeEnrollmentToken({
        organizationId,
        enrollmentTokenId: uuidV7(),
      })
      .catch((e: unknown) => e);
    expect((error as ConnectError).code).toBe(Code.NotFound);
  });
});

describe("mock enrollment token list paging", () => {
  const organizationId = MOCK_IDS.acme;

  /** The client of a mock whose organization has `count` more tokens than the seeded one. */
  async function withTokens(count: number) {
    const client = createClient(DeviceService, createMockTransport());
    const ids: string[] = [];
    for (let i = 0; i < count; i++) {
      const { token } = await client.createEnrollmentToken({
        organizationId,
        ttl: { seconds: 3600n },
      });
      ids.push(token!.enrollmentTokenId);
    }
    return { client, ids };
  }

  test("returns the first 50 rows by default and a token after a full page", async () => {
    const { client } = await withTokens(60);
    const first = await client.listEnrollmentTokens({ organizationId });
    expect(first.tokens).toHaveLength(50);
    expect(first.nextPageToken).not.toBe("");
    const second = await client.listEnrollmentTokens({
      organizationId,
      pageToken: first.nextPageToken,
    });
    // One seeded and 60 created tokens.
    expect(second.tokens).toHaveLength(11);
    expect(second.nextPageToken).toBe("");
  });

  test("walks every page once, in creation order, and lists a new token last", async () => {
    const { client, ids } = await withTokens(5);
    const walked = await walkFixturePages(6, 2, async (request) => {
      const page = await client.listEnrollmentTokens({
        organizationId,
        ...request,
      });
      return {
        rows: page.tokens.map((t) => t.enrollmentTokenId),
        nextPageToken: page.nextPageToken,
      };
    });
    expect(walked).toHaveLength(6);
    expect(new Set(walked).size).toBe(6);
    expect(walked.slice(1)).toEqual(ids);
  });

  test("caps a page at 200 rows", async () => {
    const { client } = await withTokens(205);
    const page = await client.listEnrollmentTokens({
      organizationId,
      pageSize: 1000,
    });
    expect(page.tokens).toHaveLength(200);
    expect(page.nextPageToken).not.toBe("");
  });

  test("returns an empty last page after a page that fills exactly", async () => {
    const { client } = await withTokens(1);
    const first = await client.listEnrollmentTokens({
      organizationId,
      pageSize: 2,
    });
    expect(first.tokens).toHaveLength(2);
    expect(first.nextPageToken).not.toBe("");
    const last = await client.listEnrollmentTokens({
      organizationId,
      pageSize: 2,
      pageToken: first.nextPageToken,
    });
    expect(last.tokens).toHaveLength(0);
    expect(last.nextPageToken).toBe("");
  });

  test("rejects a malformed page token", async () => {
    const client = createClient(DeviceService, createMockTransport());
    const error = await client
      .listEnrollmentTokens({ organizationId, pageToken: "unknown" })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.InvalidArgument);
  });
});

describe("mock API key revocation", () => {
  const organizationId = MOCK_IDS.acme;

  afterEach(() => {
    rs.useRealTimers();
  });

  test("keeps the first revocation time in a retry and a later list", async () => {
    const client = createClient(ApiKeyService, createMockTransport());
    const { apiKey } = await client.createApiKey({
      organizationId,
      name: "revocation test",
    });
    expect(apiKey?.state).toBe(ApiKeyState.ACTIVE);
    const apiKeyId = apiKey!.apiKeyId;
    const firstTime = Date.UTC(2026, 0, 1);
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(firstTime);

    const first = await client.revokeApiKey({ organizationId, apiKeyId });
    expect(first.apiKey).toMatchObject({
      state: ApiKeyState.REVOKED,
      revokeTime: timestampFromMs(firstTime),
    });

    rs.setSystemTime(firstTime + 1_000);
    const retry = await client.revokeApiKey({ organizationId, apiKeyId });
    expect(retry.apiKey).toMatchObject({
      state: ApiKeyState.REVOKED,
      revokeTime: timestampFromMs(firstTime),
    });
    const { apiKeys } = await client.listApiKeys({ organizationId });
    expect(
      apiKeys.find((key) => key.apiKeyId === apiKeyId)?.revokeTime,
    ).toEqual(timestampFromMs(firstTime));
  });

  test("returns NotFound when an owner revokes an unknown key", async () => {
    const owner = createClient(ApiKeyService, createMockTransport());
    await expect(
      owner.revokeApiKey({ organizationId, apiKeyId: uuidV7() }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });

  test("rejects a member revoking a seeded key", async () => {
    const owner = createClient(ApiKeyService, createMockTransport());
    const member = createClient(
      ApiKeyService,
      createMockTransport({ userId: "user-member-ada" }),
    );
    const { apiKeys } = await owner.listApiKeys({ organizationId });
    await expect(
      member.revokeApiKey({ organizationId, apiKeyId: apiKeys[0]!.apiKeyId }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
  });
});

describe("mock API key list paging", () => {
  const organizationId = MOCK_IDS.acme;

  async function withKeys(count: number) {
    const client = createClient(ApiKeyService, createMockTransport());
    const ids: string[] = [];
    for (let i = 0; i < count; i++) {
      const { apiKey } = await client.createApiKey({
        organizationId,
        name: `key-${i}`,
      });
      ids.push(apiKey!.apiKeyId);
    }
    return { client, ids };
  }

  test("returns the first 50 rows by default and a token after a full page", async () => {
    const { client } = await withKeys(60);
    const first = await client.listApiKeys({ organizationId });
    expect(first.apiKeys).toHaveLength(50);
    expect(first.nextPageToken).not.toBe("");
    const second = await client.listApiKeys({
      organizationId,
      pageToken: first.nextPageToken,
    });
    // One seeded and 60 created keys.
    expect(second.apiKeys).toHaveLength(11);
    expect(second.nextPageToken).toBe("");
  });

  test("walks every page once, in creation order, and lists a new key last", async () => {
    const { client, ids } = await withKeys(5);
    const walked = await walkFixturePages(6, 2, async (request) => {
      const page = await client.listApiKeys({
        organizationId,
        ...request,
      });
      return {
        rows: page.apiKeys.map((k) => k.apiKeyId),
        nextPageToken: page.nextPageToken,
      };
    });
    expect(walked).toHaveLength(6);
    expect(new Set(walked).size).toBe(6);
    expect(walked.slice(1)).toEqual(ids);
  });

  test("caps a page at 200 rows", async () => {
    const { client } = await withKeys(205);
    const page = await client.listApiKeys({ organizationId, pageSize: 1000 });
    expect(page.apiKeys).toHaveLength(200);
    expect(page.nextPageToken).not.toBe("");
  });

  test("rejects a malformed page token", async () => {
    const client = createClient(ApiKeyService, createMockTransport());
    const error = await client
      .listApiKeys({ organizationId, pageToken: "unknown" })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.InvalidArgument);
  });
});

describe("mock seeded extra list rows", () => {
  const organizationId = MOCK_IDS.acme;

  test("adds unused enrollment tokens after the seeded one and pages them", async () => {
    const client = createClient(
      DeviceService,
      createMockTransport({ extraEnrollmentTokens: 201 }),
    );
    const first = await client.listEnrollmentTokens({
      organizationId,
      pageSize: 200,
    });
    expect(first.tokens).toHaveLength(200);
    expect(first.tokens[0]!.state).toBe(EnrollmentTokenState.USED);
    expect(first.nextPageToken).not.toBe("");
    const second = await client.listEnrollmentTokens({
      organizationId,
      pageSize: 200,
      pageToken: first.nextPageToken,
    });
    // One seeded and 201 added tokens.
    expect(second.tokens).toHaveLength(2);
    expect(second.nextPageToken).toBe("");
    expect(
      new Set([...first.tokens, ...second.tokens].map((t) => t.tokenPrefix))
        .size,
    ).toBe(202);
    expect(
      second.tokens.every((t) => t.state === EnrollmentTokenState.PENDING),
    ).toBe(true);
    // A token that a request creates is listed after the added ones.
    const { token } = await client.createEnrollmentToken({
      organizationId,
      ttl: { seconds: 3600n },
    });
    const last = await client.listEnrollmentTokens({
      organizationId,
      pageSize: 200,
      pageToken: first.nextPageToken,
    });
    expect(last.tokens.at(-1)!.enrollmentTokenId).toBe(
      token!.enrollmentTokenId,
    );
  });

  test("adds active API keys after the seeded one and pages them", async () => {
    const client = createClient(
      ApiKeyService,
      createMockTransport({ extraApiKeys: 201 }),
    );
    const first = await client.listApiKeys({ organizationId, pageSize: 200 });
    expect(first.apiKeys).toHaveLength(200);
    expect(first.apiKeys[0]!.name).toBe("ci-runner");
    expect(first.apiKeys[1]!.name).toBe("key-0");
    const second = await client.listApiKeys({
      organizationId,
      pageSize: 200,
      pageToken: first.nextPageToken,
    });
    // One seeded and 201 added keys.
    expect(second.apiKeys.map((k) => k.name)).toEqual(["key-199", "key-200"]);
    expect(second.nextPageToken).toBe("");
  });

  test("seeds no extra rows by default", async () => {
    const mock = createMockTransport();
    const tokens = await createClient(DeviceService, mock).listEnrollmentTokens(
      { organizationId },
    );
    const keys = await createClient(ApiKeyService, mock).listApiKeys({
      organizationId,
    });
    expect(tokens.tokens).toHaveLength(1);
    expect(keys.apiKeys).toHaveLength(1);
  });
});

describe("mock sandboxes on an offline device", () => {
  afterEach(() => {
    rs.useRealTimers();
  });

  const organizationId = MOCK_IDS.acme;
  const buildBoxSandboxIds = [
    MOCK_IDS.runningSandbox,
    MOCK_IDS.pausedSandbox,
  ].sort();
  const offlineTransport = () =>
    createMockTransport({
      devicePlacement: { [MOCK_IDS.buildBox]: { state: DeviceState.OFFLINE } },
    });

  test("GetSandbox shows live sandboxes as UNREACHABLE with the underlying state", async () => {
    const transport = offlineTransport();
    const devices = createClient(DeviceService, transport);
    const sandboxes = createClient(SandboxService, transport);

    expect(
      (await devices.getDevice({ organizationId, deviceId: MOCK_IDS.buildBox }))
        .device?.state,
    ).toBe(DeviceState.OFFLINE);
    const expected = [
      [MOCK_IDS.runningSandbox, SandboxState.RUNNING],
      [MOCK_IDS.pausedSandbox, SandboxState.PAUSED],
    ] as const;
    for (const [sandboxId, lastKnownState] of expected) {
      const { sandbox } = await sandboxes.getSandbox({
        organizationId,
        sandboxId,
      });
      expect(sandbox).toMatchObject({
        state: SandboxState.UNREACHABLE,
        lastKnownState,
      });
    }
  });

  test("ListSandboxes filters by the shown state", async () => {
    const sandboxes = createClient(SandboxService, offlineTransport());
    const ids = async (state: SandboxState, deviceId?: string) =>
      (
        await sandboxes.listSandboxes({ organizationId, state, deviceId })
      ).sandboxes
        .map((s) => s.sandboxId)
        .sort();

    const unreachable = await sandboxes.listSandboxes({
      organizationId,
      state: SandboxState.UNREACHABLE,
      deviceId: MOCK_IDS.buildBox,
    });
    expect(unreachable.sandboxes.map((s) => s.sandboxId).sort()).toEqual(
      buildBoxSandboxIds,
    );
    expect(
      unreachable.sandboxes
        .map((s) => [s.sandboxId, s.lastKnownState])
        .sort(([a], [b]) => String(a).localeCompare(String(b))),
    ).toEqual(
      [
        [MOCK_IDS.runningSandbox, SandboxState.RUNNING],
        [MOCK_IDS.pausedSandbox, SandboxState.PAUSED],
      ].sort(([a], [b]) => String(a).localeCompare(String(b))),
    );
    expect(await ids(SandboxState.RUNNING, MOCK_IDS.buildBox)).toEqual([]);
    expect(await ids(SandboxState.PAUSED, MOCK_IDS.buildBox)).toEqual([]);
    // The seeded unreachable row on another device is unchanged.
    expect(await ids(SandboxState.UNREACHABLE)).toEqual(
      [...buildBoxSandboxIds, MOCK_IDS.unreachableSandbox].sort(),
    );
  });

  test("a DELETED sandbox keeps its end reason and end time and has no last known state", async () => {
    rs.useFakeTimers();
    rs.setSystemTime(Date.UTC(2026, 0, 1));
    const offline = createClient(SandboxService, offlineTransport());
    const online = createClient(SandboxService, createMockTransport());
    const request = { organizationId, sandboxId: MOCK_IDS.deletedSandbox };

    const { sandbox } = await offline.getSandbox(request);
    expect(sandbox).toMatchObject({
      state: SandboxState.DELETED,
      endReason: SandboxEndReason.IDLE_TTL_EXPIRED,
    });
    expect(sandbox?.endTime).toBeDefined();
    expect(sandbox?.lastKnownState).toBeUndefined();
    expect(sandbox).toEqual((await online.getSandbox(request)).sandbox);
    const listed = await offline.listSandboxes({
      organizationId,
      state: SandboxState.DELETED,
    });
    expect(listed.sandboxes.map((s) => s.sandboxId)).toEqual([
      MOCK_IDS.deletedSandbox,
    ]);
  });

  test("the default transport and the seeded unreachable sandbox are unchanged", async () => {
    const sandboxes = createClient(SandboxService, createMockTransport());
    const byId = async (sandboxId: string) =>
      (await sandboxes.getSandbox({ organizationId, sandboxId })).sandbox;

    const running = await byId(MOCK_IDS.runningSandbox);
    expect(running?.state).toBe(SandboxState.RUNNING);
    expect(running?.lastKnownState).toBeUndefined();
    const paused = await byId(MOCK_IDS.pausedSandbox);
    expect(paused?.state).toBe(SandboxState.PAUSED);
    expect(paused?.lastKnownState).toBeUndefined();
    expect(await byId(MOCK_IDS.unreachableSandbox)).toMatchObject({
      state: SandboxState.UNREACHABLE,
      lastKnownState: SandboxState.RUNNING,
    });
  });
});

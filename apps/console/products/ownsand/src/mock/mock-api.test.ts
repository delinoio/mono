// SPDX-License-Identifier: Apache-2.0
import { type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import {
  Arch,
  BaseImage,
  ErrorDetailSchema,
  GuestOs,
  HostOs,
  NetworkMode,
  PlacementFailureReason,
  Role,
} from "@delino/ownsand-protos/v1/common_pb";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import {
  PlacementSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { uuidV7 } from "../../../../src/shared/uuid.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
  MockBillingState,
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

describe("mock device limit updates", () => {
  const request = {
    organizationId: MOCK_IDS.acme,
    deviceId: MOCK_IDS.buildBox,
  };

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
});

describe("mock createSandbox capacity", () => {
  const organizationId = MOCK_IDS.acme;
  // build-box-1 allows 16 vCPUs, 65536 MiB and 500 GiB per sandbox, holds 10
  // of 24 effective vCPUs, 20480 MiB and 80 GiB.
  const request = (resources: {
    vcpuCount?: number;
    memoryMib?: bigint;
    diskGib?: bigint;
  }) => ({
    organizationId,
    idempotencyKey: uuidV7(),
    source: {
      source: { case: "baseImage" as const, value: BaseImage.LINUX },
    },
    resources: { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n, ...resources },
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
    placement: { deviceId: MOCK_IDS.buildBox },
  });
  const reasonsOf = (error: unknown) =>
    ConnectError.from(error)
      .findDetails(ErrorDetailSchema)
      .map((detail) => detail.placementFailureReason);

  test.each([
    [{ vcpuCount: 15 }, "vCPU"],
    [{ memoryMib: 45057n }, "memory"],
    [{ diskGib: 421n }, "disk"],
  ])("refuses a request without free capacity: %o", async (resources, name) => {
    const client = createClient(SandboxService, createMockTransport());
    const before = await client.listSandboxes({ organizationId });
    const req = request(resources);
    const error = await client.createSandbox(req).catch((e: unknown) => e);
    expect(error).toMatchObject({
      code: Code.Unavailable,
      rawMessage: `no device can run the sandbox: running sandboxes hold the ${name} capacity`,
    });
    expect(reasonsOf(error)).toEqual([
      PlacementFailureReason.NO_DEVICE_AVAILABLE,
    ]);
    const after = await client.listSandboxes({ organizationId });
    expect(after.sandboxes).toHaveLength(before.sandboxes.length);
    // The refusal reserves no key.
    await client.createSandbox({
      ...request({}),
      idempotencyKey: req.idempotencyKey,
    });
  });

  test("fills the free capacity exactly", async () => {
    const client = createClient(SandboxService, createMockTransport());
    await client.createSandbox(
      request({ vcpuCount: 14, memoryMib: 45056n, diskGib: 420n }),
    );
  });

  test.each([{ vcpuCount: 17 }, { memoryMib: 65537n }, { diskGib: 501n }])(
    "rejects a request above the device limit without a reason: %o",
    async (resources) => {
      const client = createClient(SandboxService, createMockTransport());
      const error = await client
        .createSandbox(request(resources))
        .catch((e: unknown) => e);
      expect(error).toMatchObject({ code: Code.FailedPrecondition });
      expect(reasonsOf(error)).toEqual([]);
    },
  );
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
});

describe("mock billing", () => {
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
});

describe("mock organization list paging", () => {
  async function withExtras(count: number) {
    const client = createClient(OrganizationService, createMockTransport());
    for (let i = 0; i < count; i++) {
      await client.createOrganization({ name: `Extra ${i}` });
    }
    return client;
  }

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
});

describe("mock updateMemberRole", () => {
  const organizationId = MOCK_IDS.acme;

  const rolesOf = async (client: ReturnType<typeof memberClient>) => {
    const { members } = await client.listMembers({ organizationId });
    return members.map((m) => [m.userId, m.role]);
  };
  const memberClient = (transport = createMockTransport()) =>
    createClient(MemberService, transport);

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

describe("mock removeMember", () => {
  const organizationId = MOCK_IDS.acme;
  const admin = "user-admin-jun";
  const member = "user-member-ada";
  const unknown = "user-unknown";

  const memberClient = (userId: string) =>
    createClient(MemberService, createMockTransport({ userId }));

  test("checks member permissions before validating or looking up the target", async () => {
    const client = memberClient(member);
    for (const userId of [unknown, ""]) {
      await expect(
        client.removeMember({ organizationId, userId }),
      ).rejects.toMatchObject({ code: Code.PermissionDenied });
    }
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
});

describe("mock API key revocation", () => {
  const organizationId = MOCK_IDS.acme;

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
});

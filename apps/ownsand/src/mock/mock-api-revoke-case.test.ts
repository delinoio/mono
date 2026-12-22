// SPDX-License-Identifier: Apache-2.0
import { Code, createClient, type Transport } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  ApiKeyState,
  EnrollmentTokenState,
  InvitationState,
  Role,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import {
  createMockTransport,
  createMockTransportFactory,
  MOCK_IDS,
} from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;
// The owner of Northwind is not a member of Acme, so a revoke from there can
// only reach Northwind records.
const NORTHWIND_OWNER = "user-owner-lee";
const UNKNOWN_ID = "0193a000-0000-7000-8000-00000000ffff";

// The mock stores lower-case IDs; the upper-case spelling names the same ID.
const upper = (id: string): string => id.toUpperCase();

describe("mock revocation UUID case variants", () => {
  test("revokes an invitation by its upper-case ID", async () => {
    const client = createClient(MemberService, createMockTransport());
    const { invitation } = await client.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    const invitationId = invitation!.invitationId;
    // The invitation list shows pending invitations only.
    const listedIds = async () =>
      (await client.listInvitations({ organizationId })).invitations.map(
        (i) => i.invitationId,
      );
    expect(await listedIds()).toContain(invitationId);
    const revoked = await client.revokeInvitation({
      organizationId,
      invitationId: upper(invitationId),
    });
    expect(revoked.invitation?.invitationId).toBe(invitationId);
    expect(revoked.invitation?.state).toBe(InvitationState.REVOKED);
    expect(await listedIds()).not.toContain(invitationId);
  });

  test("an invitation revokes in lower case and mixed case alike", async () => {
    const client = createClient(MemberService, createMockTransport());
    const make = async () =>
      (await client.createInvitation({ organizationId, role: Role.MEMBER }))
        .invitation!.invitationId;
    const first = await make();
    const second = await make();
    const lower = await client.revokeInvitation({
      organizationId,
      invitationId: first,
    });
    const mixed = await client.revokeInvitation({
      organizationId: upper(organizationId),
      invitationId: `${upper(second.slice(0, 18))}${second.slice(18)}`,
    });
    expect(lower.invitation?.state).toBe(InvitationState.REVOKED);
    expect(mixed.invitation?.state).toBe(InvitationState.REVOKED);
    expect(mixed.invitation?.invitationId).toBe(second);
  });

  test("an unknown invitation is still not found in either case", async () => {
    const client = createClient(MemberService, createMockTransport());
    for (const invitationId of [UNKNOWN_ID, upper(UNKNOWN_ID)]) {
      await expect(
        client.revokeInvitation({ organizationId, invitationId }),
      ).rejects.toMatchObject({ code: Code.NotFound });
    }
  });

  test("a member still cannot revoke an invitation in upper case", async () => {
    const transportFor = createMockTransportFactory();
    const owner = createClient(MemberService, transportFor());
    const member = createClient(MemberService, transportFor("user-member-ada"));
    const { invitation } = await owner.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    await expect(
      member.revokeInvitation({
        organizationId,
        invitationId: upper(invitation!.invitationId),
      }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
  });

  test("an invitation of one organization is not found in another", async () => {
    const transportFor = createMockTransportFactory();
    const client = createClient(MemberService, transportFor());
    const otherOwner = createClient(
      MemberService,
      transportFor(NORTHWIND_OWNER),
    );
    const { invitation } = await client.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    await expect(
      otherOwner.revokeInvitation({
        organizationId: MOCK_IDS.northwind,
        invitationId: upper(invitation!.invitationId),
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });

  test("revokes an enrollment token by its upper-case ID", async () => {
    const client = createClient(DeviceService, createMockTransport());
    const { token } = await client.createEnrollmentToken({
      organizationId,
      ttl: { seconds: 3600n },
    });
    const enrollmentTokenId = token!.enrollmentTokenId;
    const revoked = await client.revokeEnrollmentToken({
      organizationId,
      enrollmentTokenId: upper(enrollmentTokenId),
    });
    expect(revoked.token?.enrollmentTokenId).toBe(enrollmentTokenId);
    expect(revoked.token?.state).toBe(EnrollmentTokenState.REVOKED);
    const { tokens } = await client.listEnrollmentTokens({ organizationId });
    expect(
      tokens.find((t) => t.enrollmentTokenId === enrollmentTokenId)?.state,
    ).toBe(EnrollmentTokenState.REVOKED);
  });

  test("an unknown enrollment token is still not found", async () => {
    const client = createClient(DeviceService, createMockTransport());
    await expect(
      client.revokeEnrollmentToken({
        organizationId,
        enrollmentTokenId: upper(UNKNOWN_ID),
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });

  test("a member still cannot revoke an enrollment token in upper case", async () => {
    const transportFor = createMockTransportFactory();
    const owner = createClient(DeviceService, transportFor());
    const member = createClient(DeviceService, transportFor("user-member-ada"));
    const { token } = await owner.createEnrollmentToken({
      organizationId,
      ttl: { seconds: 3600n },
    });
    await expect(
      member.revokeEnrollmentToken({
        organizationId,
        enrollmentTokenId: upper(token!.enrollmentTokenId),
      }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
  });

  test("an enrollment token of one organization is not found in another", async () => {
    const transportFor = createMockTransportFactory();
    const client = createClient(DeviceService, transportFor());
    const otherOwner = createClient(
      DeviceService,
      transportFor(NORTHWIND_OWNER),
    );
    const { token } = await client.createEnrollmentToken({
      organizationId,
      ttl: { seconds: 3600n },
    });
    await expect(
      otherOwner.revokeEnrollmentToken({
        organizationId: MOCK_IDS.northwind,
        enrollmentTokenId: upper(token!.enrollmentTokenId),
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });

  test("revokes an API key by its upper-case ID", async () => {
    const client = createClient(ApiKeyService, createMockTransport());
    const { apiKey } = await client.createApiKey({
      organizationId,
      name: "case test",
    });
    const apiKeyId = apiKey!.apiKeyId;
    const revoked = await client.revokeApiKey({
      organizationId,
      apiKeyId: upper(apiKeyId),
    });
    expect(revoked.apiKey?.apiKeyId).toBe(apiKeyId);
    expect(revoked.apiKey?.state).toBe(ApiKeyState.REVOKED);
    const { apiKeys } = await client.listApiKeys({ organizationId });
    expect(apiKeys.find((k) => k.apiKeyId === apiKeyId)?.state).toBe(
      ApiKeyState.REVOKED,
    );
  });

  test("an unknown API key is still not found", async () => {
    const client = createClient(ApiKeyService, createMockTransport());
    await expect(
      client.revokeApiKey({ organizationId, apiKeyId: upper(UNKNOWN_ID) }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });

  test("a member still cannot revoke an API key in upper case", async () => {
    const transportFor = createMockTransportFactory();
    const owner = createClient(ApiKeyService, transportFor());
    const member = createClient(ApiKeyService, transportFor("user-member-ada"));
    const { apiKey } = await owner.createApiKey({
      organizationId,
      name: "case test",
    });
    await expect(
      member.revokeApiKey({
        organizationId,
        apiKeyId: upper(apiKey!.apiKeyId),
      }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
  });

  test("an API key of one organization is not found in another", async () => {
    const transportFor = createMockTransportFactory();
    const client = createClient(ApiKeyService, transportFor());
    const otherOwner = createClient(
      ApiKeyService,
      transportFor(NORTHWIND_OWNER),
    );
    const { apiKey } = await client.createApiKey({
      organizationId,
      name: "case test",
    });
    await expect(
      otherOwner.revokeApiKey({
        organizationId: MOCK_IDS.northwind,
        apiKeyId: upper(apiKey!.apiKeyId),
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });
});

const MALFORMED_IDS = [
  "",
  "not-a-uuid",
  // A UUID of another version is not a canonical UUID v7.
  "0193a000-0000-4000-8000-000000000001",
];

describe("mock revocation of malformed IDs", () => {
  const revocations = [
    {
      field: "invitation_id",
      revoke: (transport: Transport, id: string) =>
        createClient(MemberService, transport).revokeInvitation({
          organizationId,
          invitationId: id,
        }),
      list: (transport: Transport) =>
        createClient(MemberService, transport).listInvitations({
          organizationId,
        }),
      create: (transport: Transport) =>
        createClient(MemberService, transport).createInvitation({
          organizationId,
          role: Role.MEMBER,
        }),
    },
    {
      field: "enrollment_token_id",
      revoke: (transport: Transport, id: string) =>
        createClient(DeviceService, transport).revokeEnrollmentToken({
          organizationId,
          enrollmentTokenId: id,
        }),
      list: (transport: Transport) =>
        createClient(DeviceService, transport).listEnrollmentTokens({
          organizationId,
        }),
      create: (transport: Transport) =>
        createClient(DeviceService, transport).createEnrollmentToken({
          organizationId,
          ttl: { seconds: 3600n },
        }),
    },
    {
      field: "api_key_id",
      revoke: (transport: Transport, id: string) =>
        createClient(ApiKeyService, transport).revokeApiKey({
          organizationId,
          apiKeyId: id,
        }),
      list: (transport: Transport) =>
        createClient(ApiKeyService, transport).listApiKeys({ organizationId }),
      create: (transport: Transport) =>
        createClient(ApiKeyService, transport).createApiKey({
          organizationId,
          name: "malformed test",
        }),
    },
  ];

  test.each(revocations)(
    "rejects a malformed $field and changes nothing",
    async ({ field, revoke, list, create }) => {
      const transport = createMockTransport();
      await create(transport);
      const before = await list(transport);
      for (const id of MALFORMED_IDS) {
        await expect(revoke(transport, id)).rejects.toMatchObject({
          code: Code.InvalidArgument,
          rawMessage: expect.stringContaining(`invalid ${field}:`),
        });
      }
      expect(await list(transport)).toEqual(before);
    },
  );

  test.each(revocations)(
    "checks the role before the $field",
    async ({ revoke }) => {
      const member = createMockTransportFactory()("user-member-ada");
      await expect(revoke(member, "not-a-uuid")).rejects.toMatchObject({
        code: Code.PermissionDenied,
      });
    },
  );
});

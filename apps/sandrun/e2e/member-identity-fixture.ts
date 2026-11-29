// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import type { Role } from "@delino/sandrun-protos/v1/common_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

export const MEMBER_IDENTITY_FIXTURE = "sandrun-e2e-member-identity";
export const FIRST_MEMBER = "mock-user-lin";
export const SECOND_MEMBER = "mock-user-nora";
export const UNNAMED_MEMBER = "mock-user-ada";
export const SHARED_NAME = "Alex Kim";

declare global {
  interface Window {
    sandrunMemberIdentity?: Omit<
      ReturnType<typeof memberIdentityFixture>,
      "transport"
    >;
  }
}

export function memberIdentityFixture(
  base: Transport,
  holdContinuation: boolean,
) {
  const client = createClient(MemberService, base);
  const organizations = createClient(OrganizationService, base);
  const transfers: { organizationId: string; userId: string }[] = [];
  const updates: { organizationId: string; userId: string; role: Role }[] = [];
  const removals: { organizationId: string; userId: string }[] = [];
  const reads: string[] = [];
  let releaseContinuation!: () => void;
  const continuation = new Promise<void>((resolve) => {
    releaseContinuation = resolve;
  });
  const joinTime = timestampFromMs(Date.UTC(2026, 0, 1));
  const fixture = createRouterTransport((router) => {
    router.service(MemberService, {
      async listMembers(request) {
        if (request.organizationId !== MOCK_IDS.acme) {
          return client.listMembers(request);
        }
        reads.push(request.pageToken);
        if (request.pageToken && holdContinuation) await continuation;
        const result = await client.listMembers({ ...request, pageToken: "" });
        const members = result.members.map((member) => {
          if (
            member.userId === FIRST_MEMBER ||
            member.userId === SECOND_MEMBER
          ) {
            return { ...member, displayName: SHARED_NAME, joinTime };
          }
          if (member.userId === UNNAMED_MEMBER)
            return { ...member, displayName: "" };
          return member;
        });
        if (!holdContinuation) return { members };
        return request.pageToken
          ? {
              members: members.filter(({ userId }) => userId === SECOND_MEMBER),
            }
          : {
              members: members.filter(({ userId }) => userId !== SECOND_MEMBER),
              nextPageToken: "next",
            };
      },
      updateMemberRole(request) {
        const { organizationId, userId, role } = request;
        updates.push({ organizationId, userId, role });
        return client.updateMemberRole(request);
      },
      removeMember(request) {
        const { organizationId, userId } = request;
        removals.push({ organizationId, userId });
        return client.removeMember(request);
      },
    });
    router.service(OrganizationService, {
      transferOwnership(request) {
        const { organizationId, userId } = request;
        transfers.push({ organizationId, userId });
        return organizations.transferOwnership(request);
      },
    });
  });
  const methods = new Set([
    MemberService.method.listMembers.name,
    MemberService.method.updateMemberRole.name,
    MemberService.method.removeMember.name,
    OrganizationService.method.transferOwnership.name,
  ]);
  const transport: Transport = {
    ...base,
    unary: (method, ...args) =>
      (methods.has(method.name) ? fixture : base).unary(method, ...args),
  };
  return {
    transport,
    releaseContinuation,
    updates,
    removals,
    transfers,
    reads,
  };
}

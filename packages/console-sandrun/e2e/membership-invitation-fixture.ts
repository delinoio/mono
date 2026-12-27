// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { InvitationState, Role } from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

export const MEMBERSHIP_INVITATION_FIXTURE =
  "sandrun-e2e-membership-invitation";
export const MEMBERSHIP_INVITATION_ID = "0193b000-0000-7000-8000-000000000092";
export const MEMBERSHIP_INVITATION_SECRET = "sri_ada_mock_acme_invitation";

export function membershipInvitation(): NonNullable<
  MockTransportOptions["invitationFixtures"]
>[number] {
  const now = Date.now();
  return {
    organizationId: MOCK_IDS.acme,
    invitationId: MEMBERSHIP_INVITATION_ID,
    secret: MEMBERSHIP_INVITATION_SECRET,
    secretPrefix: MEMBERSHIP_INVITATION_SECRET.slice(0, 8),
    createdByUserId: "mock-user-ada",
    createTime: timestampFromMs(now),
    expireTime: timestampFromMs(now + 7 * 86_400_000),
    role: Role.MEMBER,
    state: InvitationState.PENDING,
  };
}

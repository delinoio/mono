// SPDX-License-Identifier: Apache-2.0
import { ConnectError, createClient } from "@connectrpc/connect";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { createMockTransportFactory, MOCK_IDS } from "../src/mock/mock-api.ts";

async function checkCreatorRevocation(transition: "demotion" | "removal") {
  const transportFor = createMockTransportFactory();
  const userId = "user-admin-jun";
  const owner = createClient(MemberService, transportFor());
  const creator = createClient(MemberService, transportFor(userId));
  const invitee = createClient(MemberService, transportFor("fixture-invitee"));
  const organizationId = MOCK_IDS.acme;
  const invitationRequest = { organizationId, role: Role.MEMBER };
  const affected = await creator.createInvitation(invitationRequest);
  const control = await owner.createInvitation(invitationRequest);
  const list = async () =>
    (await owner.listInvitations({ organizationId })).invitations.map(
      ({ invitationId }) => invitationId,
    );
  const before = await list();

  if (transition === "demotion") {
    await owner.updateMemberRole({ organizationId, userId, role: Role.MEMBER });
  } else {
    await owner.removeMember({ organizationId, userId });
  }

  const after = await list();
  const accept = (invitationSecret: string) =>
    invitee.acceptInvitation({ invitationSecret }).then(
      ({ member }) => ({ code: null, role: member?.role ?? null }),
      (error: unknown) => {
        if (!(error instanceof ConnectError)) throw error;
        return { code: error.code, role: null };
      },
    );
  return {
    before,
    after,
    affectedId: affected.invitation!.invitationId,
    controlId: control.invitation!.invitationId,
    affected: await accept(affected.invitationSecret),
    control: await accept(control.invitationSecret),
  };
}

declare global {
  interface Window {
    checkCreatorRevocation: typeof checkCreatorRevocation;
  }
}

window.checkCreatorRevocation = checkCreatorRevocation;

// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { createClient } from "@connectrpc/connect";
import {
  EnrollmentTokenState,
  InvitationState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";

import { createMockTransport, MOCK_IDS } from "./mock-api.ts";
import { revokeCollisionTransport } from "./revoke-collision-fixture.ts";

describe.each([
  "same",
  "cross-role",
  "unique",
  "duplicate",
  "inactive",
] as const)("revoke collision fixture with the %s variant", (variant) => {
  test("returns only unexpired pending rows", async () => {
    const { transport } = revokeCollisionTransport(createMockTransport(), {
      variant,
    });
    const request = { organizationId: MOCK_IDS.acme };
    const { tokens } = await createClient(
      DeviceService,
      transport,
    ).listEnrollmentTokens(request);
    const { invitations } = await createClient(
      MemberService,
      transport,
    ).listInvitations(request);
    const cutoff = Date.now();

    const pending = [
      tokens.filter((row) => row.state === EnrollmentTokenState.PENDING),
      invitations.filter((row) => row.state === InvitationState.PENDING),
    ];
    for (const rows of pending) {
      expect(rows).toHaveLength(variant === "inactive" ? 1 : 2);
      for (const row of rows) {
        const expireMs = timestampMs(row.expireTime!);
        expect(expireMs).toBeGreaterThan(timestampMs(row.createTime!));
        expect(expireMs).toBeGreaterThan(cutoff);
      }
    }
  });
});

// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  CreateInvitationRequestSchema,
  CreateInvitationResponseSchema,
  GetBillingAccountResponseSchema,
  InvitationState,
  ListInvitationsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";

const billingAccountId = "0193a1b2-0000-7000-8000-000000000001";
const invitationId = "0193a1b2-0000-7000-8000-000000000002";

describe("internationalized billing invitation addresses", () => {
  for (const address of ["a@例子.测试", "用户@例子.测试"]) {
    test(`preserves ${address} in CreateInvitation`, async ({
      app,
      browser,
      screen,
    }) => {
      const sent: string[] = [];
      await seedFixtureSession(browser, app.baseUrl);
      await captureFixtureRequestBytes(browser, app.baseUrl, [
        "CreateInvitation",
      ]);
      await browser.route(`${API_ORIGIN}/**`, async (route) => {
        const headers = {
          "access-control-allow-origin": "*",
          "access-control-allow-methods": "POST",
          "access-control-allow-headers": "*",
        };
        if (route.request.method === "OPTIONS") {
          await route.fulfill({ status: 204, headers });
          return;
        }
        const method = new URL(route.request.url).pathname.split("/").pop();
        let body: Uint8Array<ArrayBufferLike> = new Uint8Array();
        if (method === "GetBillingAccount") {
          body = toBinary(
            GetBillingAccountResponseSchema,
            create(GetBillingAccountResponseSchema, {
              billingAccount: {
                billingAccountId,
                name: "Example account",
                callerRole: BillingAccountRole.OWNER,
              },
            }),
          );
        } else if (method === "ListInvitations") {
          body = toBinary(
            ListInvitationsResponseSchema,
            create(ListInvitationsResponseSchema, { invitations: [] }),
          );
        } else if (method === "CreateInvitation") {
          const request = fromBinary(
            CreateInvitationRequestSchema,
            fixtureRequestBytes(route.request),
          );
          sent.push(request.email);
          body = toBinary(
            CreateInvitationResponseSchema,
            create(CreateInvitationResponseSchema, {
              invitation: {
                billingAccountId,
                invitationId,
                email: request.email,
                role: BillingAccountRole.VIEWER,
                state: InvitationState.PENDING,
              },
            }),
          );
        }
        await route.fulfill({
          contentType: "application/proto",
          headers,
          body,
        });
      });

      await app.open(`/billing/${billingAccountId}`);
      await screen.getByRole("link", "Members").click();
      await screen.getByRole("button", "Invite by email").click();
      const dialog = screen.getByRole("dialog", "Invite by email");
      const email = dialog.getByRole("textbox", "Email");
      await email.fill(address);
      await dialog.getByRole("button", "Send invitation").click();
      await expect(dialog).toBeHidden();
      expect(sent).toEqual([address]);
    });
  }
});

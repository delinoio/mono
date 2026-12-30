// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  CreateInvitationRequestSchema,
  CreateInvitationResponseSchema,
  GetBillingAccountResponseSchema,
  InvitationState,
  ListInvitationsRequestSchema,
  ListInvitationsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "./dialog-exit.ts";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";
import {
  trackFixtureRequests,
  waitForHandledRequest,
  waitForIdleRequests,
} from "./request-settlement.ts";

const billingAccountId = "0193a1b2-0000-7000-8000-000000000001";
const invitee = "pending@example.test";
const invitation = {
  billingAccountId,
  invitationId: "0193a1b2-0000-7000-8000-000000000002",
  email: invitee,
  role: BillingAccountRole.VIEWER,
  state: InvitationState.PENDING,
};
const sentMessage = `Invitation sent to ${invitee}.`;

describe("sending a billing invitation", () => {
  for (const scenario of [
    { name: "replaces a pending first read", holdFirst: true, reject: false },
    {
      name: "reports success while the list refreshes",
      holdFirst: false,
      reject: false,
    },
    {
      name: "refreshes without closing a newer opening",
      holdFirst: false,
      reject: false,
      reopen: true,
    },
    {
      name: "keeps the form open on rejection",
      holdFirst: false,
      reject: true,
    },
  ]) {
    test(scenario.name, async ({ app, browser, screen }) => {
      await seedFixtureSession(browser, app.baseUrl);
      await captureFixtureRequestBytes(browser, app.baseUrl, [
        "ListInvitations",
        "CreateInvitation",
      ]);
      await trackFixtureRequests(browser, app.baseUrl);
      let releaseStaleResponse!: () => void;
      const staleResponse = new Promise<void>((resolve) => {
        releaseStaleResponse = resolve;
      });
      let markStaleResponseHandled!: () => void;
      const staleResponseHandled = new Promise<void>((resolve) => {
        markStaleResponseHandled = resolve;
      });
      let releaseRefresh!: () => void;
      const refresh = new Promise<void>((resolve) => {
        releaseRefresh = resolve;
      });
      let releaseCreate!: () => void;
      const createResponse = new Promise<void>((resolve) => {
        releaseCreate = resolve;
      });
      let writes = 0;
      const listRequests: {
        body: string;
        afterCreate: boolean;
      }[] = [];
      let sent = false;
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
          listRequests.push({
            body: Buffer.from(fixtureRequestBytes(route.request)).toString(
              "hex",
            ),
            afterCreate: sent,
          });
          body = toBinary(
            ListInvitationsResponseSchema,
            create(ListInvitationsResponseSchema, {
              invitations: sent ? [invitation] : [],
            }),
          );
          if (sent) await refresh;
          if (scenario.holdFirst && listRequests.length === 1) {
            await staleResponse;
            try {
              await route.fulfill({
                contentType: "application/proto",
                headers,
                body,
              });
            } finally {
              markStaleResponseHandled();
            }
            return;
          }
        } else if (method === "CreateInvitation") {
          writes++;
          if (scenario.reopen) await createResponse;
          const request = fromBinary(
            CreateInvitationRequestSchema,
            fixtureRequestBytes(route.request),
          );
          expect(request.billingAccountId).toBe(billingAccountId);
          expect(request.email).toBe(invitee);
          expect(request.role).toBe(BillingAccountRole.VIEWER);
          if (scenario.reject) {
            await route.fulfill({
              status: 409,
              headers,
              json: {
                code: "already_exists",
                message: "Invitation already pending",
              },
            });
            return;
          }
          sent = true;
          body = toBinary(
            CreateInvitationResponseSchema,
            create(CreateInvitationResponseSchema, { invitation }),
          );
        }
        await route.fulfill({
          contentType: "application/proto",
          headers,
          body,
        });
      });

      try {
        await app.open(`/billing/${billingAccountId}`);
        await screen.getByRole("link", "Members").click();
        const initialRequest = {
          // Exact serialized bytes (hex): a UTF-8 text view would map
          // different wire values to the same string.
          body: Buffer.from(
            toBinary(
              ListInvitationsRequestSchema,
              create(ListInvitationsRequestSchema, {
                billingAccountId,
                pageSize: 200,
              }),
            ),
          ).toString("hex"),
          afterCreate: false,
        };
        if (scenario.holdFirst) {
          await expect(
            screen.getByRole("status", "Loading invitations"),
          ).toBeVisible();
          await expect.poll(() => listRequests.length).toBe(1);
        } else {
          await expect(
            screen.getByText("No pending invitations"),
          ).toBeVisible();
        }
        expect(listRequests).toEqual([initialRequest]);

        const invite = screen.getByRole("button", "Invite by email");
        await invite.click();
        const dialog = screen.getByRole("dialog", "Invite by email");
        const email = dialog.getByRole("textbox", "Email");
        await email.fill(invitee);
        await dialog.getByRole("button", "Send invitation").click();
        if (scenario.reject) {
          await expect(
            dialog.getByText("Invitation already pending"),
          ).toBeVisible();
          await expect(email).toHaveValue(invitee);
          await expect(screen.getByRole("listitem", sentMessage)).toBeHidden();
          // A failed send can leave a saved invitation, so it rereads the list.
          await expect
            .poll(() => listRequests)
            .toEqual([initialRequest, initialRequest]);
          return;
        }

        if (scenario.reopen) {
          await expect.poll(() => writes).toBe(1);
          await browser.keyboard.press("Escape");
          await expect(dialog).toBeHidden();
          await waitForDialogExit(browser);
          await invite.click();
          await email.fill("new-draft@example.test");
          releaseCreate();
        } else {
          await expect(dialog).toBeHidden();
          await expect(screen.getByRole("listitem", sentMessage)).toBeVisible();
          await app.screenshot("invitation-success-before-refresh");
        }

        const row = screen
          .getByRole("list", "Pending invitations")
          .getByText(invitee);
        await expect.poll(() => listRequests.length).toBe(2);
        expect(listRequests).toEqual([
          initialRequest,
          { ...initialRequest, afterCreate: true },
        ]);
        releaseRefresh();
        await expect(row).toBeVisible();
        if (scenario.reopen) {
          await expect(dialog).toBeVisible();
          await expect(email).toHaveValue("new-draft@example.test");
          await expect(screen.getByRole("listitem", sentMessage)).toBeHidden();
          return;
        }
        if (scenario.holdFirst) {
          releaseStaleResponse();
          await staleResponseHandled;
          // The route only knows that it answered. Check the row after the app
          // has finished with the first read, so a late overwrite shows.
          await waitForHandledRequest(browser, "ListInvitations");
          await waitForIdleRequests(browser);
          await expect(row).toBeVisible();
          await app.screenshot("invitation-after-stale-first-response");
        }

        await invite.click();
        await expect(email).toHaveValue("");
      } finally {
        releaseStaleResponse();
        releaseRefresh();
        releaseCreate();
      }
    });
  }

  test("names each pending invitation revoke action by recipient", async ({
    app,
    browser,
    screen,
  }) => {
    const recipients = [
      "first.pending@example.test",
      "second.pending@example.test",
    ];
    const invitations = recipients.map((email, index) => ({
      ...invitation,
      invitationId: `0193a1b2-0000-7000-8000-00000000000${index + 3}`,
      email,
    }));
    await seedFixtureSession(browser, app.baseUrl);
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
      const body =
        method === "GetBillingAccount"
          ? toBinary(
              GetBillingAccountResponseSchema,
              create(GetBillingAccountResponseSchema, {
                billingAccount: {
                  billingAccountId,
                  name: "Example account",
                  callerRole: BillingAccountRole.OWNER,
                },
              }),
            )
          : method === "ListInvitations"
            ? toBinary(
                ListInvitationsResponseSchema,
                create(ListInvitationsResponseSchema, { invitations }),
              )
            : new Uint8Array();
      await route.fulfill({
        contentType: "application/proto",
        headers,
        body,
      });
    });

    await app.open(`/billing/${billingAccountId}`);
    await screen.getByRole("link", "Members").click();
    const list = screen.getByRole("list", "Pending invitations");
    for (const recipient of recipients) {
      await expect(
        list.getByRole("button", `Revoke ${recipient}`, { exact: true }),
      ).toBeVisible();
    }
    await expect(list.getByRole("button", /^Revoke /)).toHaveCount(2);
  });
});

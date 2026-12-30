// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
  InvitationState,
  ListBillingAccountsResponseSchema,
  ListInvitationsRequestSchema,
  ListInvitationsResponseSchema,
  RevokeInvitationRequestSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { describe, test, type WebRoute } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";

const account = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
  name: "Example account",
  callerRole: BillingAccountRole.OWNER,
};
const { billingAccountId } = account;
const staleEmail = "stale@example.com";
const pendingEmail = "pending@example.com";
const staleInvitationId = "0193a1b2-0000-7000-8000-000000000002";
// Requests are compared as exact serialized bytes (hex), because a UTF-8 text
// view maps different wire values to the same string.
const firstPageRequest = Buffer.from(
  toBinary(
    ListInvitationsRequestSchema,
    create(ListInvitationsRequestSchema, { billingAccountId, pageSize: 200 }),
  ),
).toString("hex");
const nextPageToken = "next";
const continuationRequest = Buffer.from(
  toBinary(
    ListInvitationsRequestSchema,
    create(ListInvitationsRequestSchema, {
      billingAccountId,
      pageSize: 200,
      pageToken: nextPageToken,
    }),
  ),
).toString("hex");
const revokeRequest = Buffer.from(
  toBinary(
    RevokeInvitationRequestSchema,
    create(RevokeInvitationRequestSchema, {
      billingAccountId,
      invitationId: staleInvitationId,
    }),
  ),
).toString("hex");

function requestBytesHex(request: WebRoute["request"]): string {
  return Buffer.from(fixtureRequestBytes(request)).toString("hex");
}

describe("recovering from a stale billing invitation revoke", () => {
  for (const { failRefresh, paginated } of [
    { failRefresh: false, paginated: false },
    { failRefresh: true, paginated: false },
    { failRefresh: false, paginated: true },
    { failRefresh: true, paginated: true },
  ]) {
    test(`refreshes after ${paginated ? "interrupting a continuation" : "loading one page"}${failRefresh ? " and retries a failure" : ""}`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
      await captureFixtureRequestBytes(browser, app.baseUrl, [
        "ListInvitations",
        "RevokeInvitation",
      ]);
      const invitationRequests: string[] = [];
      const revokeRequests: string[] = [];
      let revokedElsewhere = false;
      let refreshAttempts = 0;
      let releaseContinuation!: () => void;
      const continuation = new Promise<void>((resolve) => {
        releaseContinuation = resolve;
      });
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
        let body: Uint8Array = new Uint8Array();
        if (method === "GetBillingAccount") {
          body = toBinary(
            GetBillingAccountResponseSchema,
            create(GetBillingAccountResponseSchema, {
              billingAccount: account,
            }),
          );
        } else if (method === "ListBillingAccounts") {
          body = toBinary(
            ListBillingAccountsResponseSchema,
            create(ListBillingAccountsResponseSchema, {
              billingAccounts: [account],
            }),
          );
        } else if (method === "ListInvitations") {
          const requestHex = requestBytesHex(route.request);
          invitationRequests.push(requestHex);
          const isContinuation = requestHex === continuationRequest;
          if (isContinuation) {
            await continuation;
            await route.fulfill({
              contentType: "application/proto",
              headers,
              body,
            });
            return;
          }
          if (revokedElsewhere && ++refreshAttempts === 1 && failRefresh) {
            await route.fulfill({
              status: 429,
              contentType: "application/json",
              headers,
              body: '{"code":"resource_exhausted"}',
            });
            return;
          }
          const pending = {
            billingAccountId,
            state: InvitationState.PENDING,
            role: BillingAccountRole.VIEWER,
          };
          const invitations = [
            {
              ...pending,
              invitationId: "0193a1b2-0000-7000-8000-000000000003",
              email: pendingEmail,
            },
          ];
          if (!revokedElsewhere) {
            invitations.push({
              ...pending,
              invitationId: staleInvitationId,
              email: staleEmail,
            });
          }
          body = toBinary(
            ListInvitationsResponseSchema,
            create(ListInvitationsResponseSchema, {
              invitations,
              nextPageToken:
                paginated && !revokedElsewhere ? nextPageToken : "",
            }),
          );
        } else if (method === "RevokeInvitation") {
          if (!revokedElsewhere) throw new Error("Expected a stale invitation");
          revokeRequests.push(requestBytesHex(route.request));
          await route.fulfill({
            status: 400,
            contentType: "application/json",
            headers,
            body: '{"code":"failed_precondition","message":"the invitation is not pending"}',
          });
          return;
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
        const list = screen.getByRole("list", "Pending invitations");
        const staleRow = list
          .getByRole("listitem")
          .filter({ hasText: staleEmail });
        const pendingRow = list
          .getByRole("listitem")
          .filter({ hasText: pendingEmail });
        await expect(staleRow).toBeVisible();
        await expect(pendingRow).toBeVisible();
        const initialRequests = paginated
          ? [firstPageRequest, continuationRequest]
          : [firstPageRequest];
        await expect.poll(() => invitationRequests).toEqual(initialRequests);

        revokedElsewhere = true;
        await staleRow.getByRole("button", `Revoke ${staleEmail}`).click();
        // The UI SDK copies a toast into a hidden live region
        // ([data-ui-sdk-announcer]) 100 ms after it shows it, and the e2e
        // engine counts that copy as on screen. Query the toast inside the
        // notification region, so the check does not also match the copy when
        // it runs later than 100 ms.
        await expect(
          screen
            .getByRole("region", "Notifications")
            .getByText("the invitation is not pending"),
        ).toBeVisible();
        await expect
          .poll(() => invitationRequests.slice(0, initialRequests.length + 1))
          .toEqual([...initialRequests, firstPageRequest]);
        releaseContinuation();

        if (failRefresh) {
          const notice = screen
            .getByRole("alert")
            .filter({ hasText: "Too many requests" });
          await expect(notice).toBeVisible();
          await expect(staleRow).toBeVisible();
          await expect(pendingRow).toBeVisible();
          expect(invitationRequests).toEqual([
            ...initialRequests,
            firstPageRequest,
          ]);
          await app.screenshot("invitation-refresh-failed");

          await notice.getByRole("button", "Try again").click();
          await expect(notice).toBeHidden();
        }
        await expect(staleRow).toBeHidden();
        await expect(
          pendingRow.getByRole("button", `Revoke ${pendingEmail}`),
        ).toBeVisible();
        await expect(list.getByRole("button", /^Revoke /)).toHaveCount(1);
        await expect(screen.getByText("Invitation revoked.")).toBeHidden();
        expect(revokeRequests).toEqual([revokeRequest]);
        expect(invitationRequests).toEqual([
          ...initialRequests,
          ...Array(failRefresh ? 2 : 1).fill(firstPageRequest),
        ]);
        await app.screenshot(
          failRefresh
            ? "invitation-refresh-retried"
            : "stale-invitation-removed",
        );
      } finally {
        releaseContinuation();
      }
    });
  }
});

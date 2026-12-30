// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
  ListMembersResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  BillingStatus,
  BillingStatusReason,
  ListLinkedOrganizationsResponseSchema,
  ListUsageSummaryResponseSchema,
  Meter,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_NAME = "Acme Robotics";
const UNKNOWN_ENUM = 99;

async function interceptBillingReads(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  const responses = new Map([
    [
      "GetBillingAccount",
      toBinary(
        GetBillingAccountResponseSchema,
        create(GetBillingAccountResponseSchema, {
          billingAccount: {
            billingAccountId: ACCOUNT_ID,
            name: ACCOUNT_NAME,
            callerRole: UNKNOWN_ENUM as BillingAccountRole,
          },
        }),
      ),
    ],
    [
      "ListMembers",
      toBinary(
        ListMembersResponseSchema,
        create(ListMembersResponseSchema, {
          members: [
            {
              userId: "future-role",
              displayName: "River",
              role: UNKNOWN_ENUM as BillingAccountRole,
            },
            {
              userId: "known-role",
              displayName: "Quinn",
              role: BillingAccountRole.ADMIN,
            },
          ],
        }),
      ),
    ],
    [
      "ListUsageSummary",
      toBinary(
        ListUsageSummaryResponseSchema,
        create(ListUsageSummaryResponseSchema, {
          rows: [UNKNOWN_ENUM as Meter, Meter.OWNSAND_RELAY_EGRESS].map(
            (meter) => ({
              meter,
              service: ServiceId.OWNSAND,
              organizationId: "example",
              quantity: 42n,
            }),
          ),
        }),
      ),
    ],
    [
      "ListLinkedOrganizations",
      toBinary(
        ListLinkedOrganizationsResponseSchema,
        create(ListLinkedOrganizationsResponseSchema, {
          linkedOrganizations: [
            {
              organizationId: "future-status",
              status: {
                status: UNKNOWN_ENUM as BillingStatus,
                reason: BillingStatusReason.NON_POSITIVE_BALANCE,
              },
            },
            {
              organizationId: "known-status",
              organizationName: "Sample team",
              organizationSlug: "sample-team",
              service: ServiceId.SANDRUN,
              status: { status: BillingStatus.ALLOWED },
            },
          ],
        }),
      ),
    ],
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
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body:
        responses.get(
          new URL(route.request.url).pathname.split("/").at(-1) ?? "",
        ) ?? new Uint8Array(),
    });
  });
}

describe("billing enum labels", () => {
  for (const [language, text] of Object.entries({
    en: {
      yourRole: "Your role: Unknown",
      members: "Members",
      unknownRole: "Unknown",
      admin: "Admin",
      invoices: "Invoices",
      invitations: "Invitations",
      usage: "Usage",
      unknownMeter: "Unknown meter",
      knownMeter: "Relay egress",
      organizations: "Organizations",
      unknownStatus: "Unknown: No credit left",
      active: "Active",
    },
    ko: {
      yourRole: "내 역할: 알 수 없음",
      members: "멤버",
      unknownRole: "알 수 없음",
      admin: "관리자",
      invoices: "청구서",
      invitations: "초대",
      usage: "사용량",
      unknownMeter: "알 수 없는 사용량 측정 항목",
      knownMeter: "릴레이 아웃바운드 트래픽",
      organizations: "조직",
      unknownStatus: "알 수 없음: 남은 크레딧 없음",
      active: "활성",
    },
  })) {
    test(`shows localized fallback and known labels in ${language}`, async ({
      app,
      browser,
      screen,
    }) => {
      await interceptBillingReads(browser, app.baseUrl);
      await browser.addInitScript(
        ({ origin, language }) => {
          if (location.origin === origin) {
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang: language, generation: 1 }),
            );
          }
        },
        { origin: app.baseUrl, language },
      );

      await app.open(`/billing/${ACCOUNT_ID}`);
      await expect(screen.getByRole("heading", ACCOUNT_NAME)).toBeVisible();
      await expect(
        screen.getByText(text.yourRole, { exact: true }),
      ).toBeVisible();
      await expect(screen.getByRole("link", text.invoices)).toHaveCount(0);

      await screen.getByRole("link", text.members).click();
      await expect(
        screen.getByText(text.unknownRole, { exact: true }),
      ).toBeVisible();
      await expect(screen.getByText(text.admin, { exact: true })).toBeVisible();
      await expect(screen.getByRole("heading", text.invitations)).toHaveCount(
        0,
      );
      await app.screenshot(`billing-enum-roles-${language}`);

      await screen.getByRole("link", text.usage).click();
      await expect(screen.getByRole("cell", text.unknownMeter)).toBeVisible();
      await expect(screen.getByRole("cell", text.knownMeter)).toBeVisible();
      await app.screenshot(`billing-enum-meters-${language}`);

      await screen.getByRole("link", text.organizations).click();
      await expect(
        screen.getByText(text.unknownStatus, { exact: true }),
      ).toHaveAttribute("data-variant", "danger-subtle");
      await expect(
        screen.getByText(text.active, { exact: true }),
      ).toHaveAttribute("data-variant", "success");
      await expect(
        screen.getByText("sample-team", { exact: true }),
      ).toBeVisible();
      await app.screenshot(`billing-enum-statuses-${language}`);
    });
  }
});

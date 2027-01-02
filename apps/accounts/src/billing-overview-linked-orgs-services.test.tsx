// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import {
  BillingStatus,
  BillingStatusReason,
  OrganizationBillingStatusSchema,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { openTab } from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * Shared product billing creates one link per service for the same
 * organization, all with the same status. The Overview preview and the
 * Organizations page must each name the service of every link, so a user can
 * tell which service a status belongs to.
 */

const TITLE = "Linked organizations";

const sharedLinks = [
  { service: ServiceId.SANDRUN, name: "SandRun" },
  { service: ServiceId.SANDFLOW, name: "SandFlow" },
  { service: ServiceId.GATEWAY, name: "Gateway Cloud" },
] as const;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("shared product links", () => {
  test("each Overview and Organizations row names its service", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    const organizationId = "directory-demo-team";
    account.linked = sharedLinks.map(({ service }, index) => ({
      service,
      organizationId,
      organizationName: "Demo Team",
      organizationSlug: "demo-team",
      linkTime: timestampFromMs(Date.UTC(2026, 11, 29, 0, 0, index)),
      status: create(OrganizationBillingStatusSchema, {
        service,
        organizationId,
        billingAccountId: account.id,
        status: BillingStatus.BLOCKED,
        reason: BillingStatusReason.NONE,
        sequence: 1n,
      }),
    }));

    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    const preview = await screen.findByRole("region", { name: TITLE });
    const previewRows = within(preview).getAllByRole("listitem");
    expect(previewRows).toHaveLength(sharedLinks.length);
    for (const [index, link] of sharedLinks.entries()) {
      const row = previewRows[index]!;
      expect(within(row).getByText("Demo Team")).toBeTruthy();
      expect(within(row).getByText(link.name)).toBeTruthy();
      expect(within(row).getByText("Blocked")).toBeTruthy();
    }

    await openTab("Organizations");
    const list = await screen.findByRole("list", { name: TITLE });
    const organizationRows = within(list).getAllByRole("listitem");
    expect(organizationRows).toHaveLength(sharedLinks.length);
    for (const [index, link] of sharedLinks.entries()) {
      const row = organizationRows[index]!;
      expect(within(row).getByText("Demo Team")).toBeTruthy();
      expect(within(row).getByText(link.name)).toBeTruthy();
      expect(within(row).getByText("Blocked")).toBeTruthy();
    }
  });
});

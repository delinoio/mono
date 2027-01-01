// SPDX-License-Identifier: Apache-2.0
// A usage row shows the name of the linked organization with the same service
// and exact organization ID, so a service-local ID shared across services and
// organization IDs that differ only by letter case keep their own names.
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Meter,
  ServiceId,
  type UsageSummaryRow,
} from "@delino/accounts-protos/v1/usage_pb";
import { click, openTab, renderAccount } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  type FakeApi,
  VIEWER,
} from "./testing/fake-api.ts";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

function linkedOrganization(
  service: ServiceId,
  organizationId: string,
  organizationName: string,
  order: number,
) {
  return {
    service,
    organizationId,
    organizationName,
    organizationSlug: "",
    linkTime: timestampFromMs(Date.UTC(2026, 11, 1, 0, 0, order)),
  };
}

function usageRow(
  service: ServiceId,
  organizationId: string,
  meter: Meter,
): UsageSummaryRow {
  return {
    $typeName: "delino.accounts.v1.UsageSummaryRow",
    service,
    organizationId,
    meter,
    quantity: 1n,
    amountUsdMicros: 1_000_000n,
  };
}

/** Pins the clock to January 2027 and serves the fixtures in December 2026. */
function previousMonthApi() {
  rs.useFakeTimers({
    now: new Date("2027-01-01T12:00:00Z"),
    toFake: ["Date"],
  });
  return createFakeApi({ usageMonth: { year: 2026, month: 12 } });
}

/** Opens Usage, moves to the previous month and returns the populated rows. */
async function openPreviousMonthUsage(api: FakeApi) {
  await renderAccount(VIEWER, { api });
  await openTab("Usage");
  await click(screen.getByRole("button", { name: "Previous month" }));
  const table = await screen.findByRole("table");
  return within(table).getAllByRole("row").slice(1);
}

describe("usage organization names", () => {
  test("resolves each service's organization name when services share an organization ID", async () => {
    const api = previousMonthApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.linked = [
      linkedOrganization(ServiceId.SANDRUN, "old-unit", "Atlas", 0),
      linkedOrganization(ServiceId.SANDFLOW, "old-unit", "Broker", 1),
    ];
    account.usage = [
      usageRow(ServiceId.SANDRUN, "old-unit", Meter.SANDRUN_CI_JOB),
      usageRow(ServiceId.SANDFLOW, "old-unit", Meter.SANDFLOW_STEP),
    ];

    const rows = await openPreviousMonthUsage(api);
    expect(rows).toHaveLength(2);
    const sandrunRow = rows.find((row) => row.textContent?.includes("SandRun"));
    const sandflowRow = rows.find((row) =>
      row.textContent?.includes("SandFlow"),
    );
    expect(sandrunRow?.textContent).toContain("old-unit");
    expect(sandflowRow?.textContent).toContain("old-unit");
    expect(within(sandrunRow!).getByText("Atlas")).toBeTruthy();
    expect(within(sandrunRow!).queryByText("Broker")).toBeNull();
    expect(within(sandflowRow!).getByText("Broker")).toBeTruthy();
    expect(within(sandflowRow!).queryByText("Atlas")).toBeNull();
  });

  test("resolves each organization name when organization IDs differ only by letter case", async () => {
    const api = previousMonthApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.linked = [
      linkedOrganization(ServiceId.SANDRUN, "old-unit", "Atlas", 0),
      linkedOrganization(ServiceId.SANDRUN, "OLD-UNIT", "Beacon", 1),
    ];
    account.usage = [
      usageRow(ServiceId.SANDRUN, "old-unit", Meter.SANDRUN_CI_JOB),
      usageRow(ServiceId.SANDRUN, "OLD-UNIT", Meter.SANDRUN_CI_JOB),
    ];

    const rows = await openPreviousMonthUsage(api);
    expect(rows).toHaveLength(2);
    const lowerRow = rows.find((row) => row.textContent?.includes("Atlas"));
    const upperRow = rows.find((row) => row.textContent?.includes("Beacon"));
    expect(lowerRow?.textContent).toContain("old-unit");
    expect(lowerRow?.textContent).not.toContain("OLD-UNIT");
    expect(upperRow?.textContent).toContain("OLD-UNIT");
    expect(upperRow?.textContent).not.toContain("old-unit");
  });
});

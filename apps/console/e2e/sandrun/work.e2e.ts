// SPDX-License-Identifier: Apache-2.0

import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect, type TestFixtures } from "e2e";
import {
  AUDIT_DELEGATED_FIXTURE,
  AUDIT_SERVICE_CLIENT_ID,
} from "../../products/sandrun/e2e/audit-delegated-fixture.ts";
import {
  AUDIT_LONG_LIST_FIXTURE,
  auditLongListTargetId,
} from "../../products/sandrun/e2e/audit-long-list-fixture.ts";
import { AuditAction } from "@delino/sandrun-protos/v1/audit_pb";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";
import {
  REQUEST_CANCELLATION_FIXTURE,
  REQUEST_CANCELLATION_LONG_LIST_FIXTURE,
} from "../../products/sandrun/e2e/request-cancellation-fixture.ts";
import {
  NEWER_ENDED_REQUEST_SOURCE,
  REQUEST_HISTORY_ORDER_FIXTURE,
} from "../../products/sandrun/e2e/request-history-order-fixture.ts";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";
import {
  editProfile,
  ownSessionDelete,
  runnerDelete,
  type WorkListMode,
  WORK_DIALOG_PERMISSION_FIXTURE,
  workDialogOpenings,
} from "../../products/sandrun/e2e/work-dialog-permission-fixture.ts";

describe("requests", () => {
  test("reflects explicit states in Show ended requests", async ({
    app,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/requests");

    const state = screen.getByRole("combobox", "State");
    const showEnded = screen.getByRole("checkbox", "Show ended requests");
    const requests = screen.getByRole("table", "Requests");
    const running = requests.getByRole("cell", "Running", { exact: true });
    const ended = requests.getByRole("cell", "Ended", { exact: true });

    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(running).toBeVisible();
    await expect(ended).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "Ended", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(ended).toBeVisible();
    await expect(running).toBeHidden();
    await app.screenshot("requests-filter-ended");

    await state.tap();
    await screen.getByRole("option", "Running", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(running).toBeVisible();
    await expect(ended).toBeHidden();
    await app.screenshot("requests-filter-running");

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await showEnded.tap();
    await expect(ended).toBeVisible();

    await state.tap();
    await screen.getByRole("option", "Running", { exact: true }).tap();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(ended).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(running).toBeVisible();
    await expect(ended).toBeVisible();
    await app.screenshot("requests-filter-all-states");
  });
});

describe("runners", () => {
  test("reflects explicit states in Show ended runners", async ({
    app,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/runners");

    const state = screen.getByRole("combobox", "State");
    const showEnded = screen.getByRole("checkbox", "Show ended runners");
    const runners = screen.getByRole("table", "Runners");
    const busy = runners.getByRole("cell", "Busy", { exact: true });
    const warm = runners.getByRole("cell", "Warm", { exact: true });
    const deleted = runners.getByRole("cell", "Deleted", { exact: true });

    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(busy).toBeVisible();
    await expect(warm).toBeVisible();
    await expect(deleted).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "Deleted", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(deleted).toBeVisible();
    await expect(busy).toBeHidden();
    await expect(warm).toBeHidden();
    await app.screenshot("runners-filter-deleted");

    await state.tap();
    await screen.getByRole("option", "Busy", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(busy).toBeVisible();
    await expect(warm).toBeHidden();
    await expect(deleted).toBeHidden();
    await app.screenshot("runners-filter-busy");

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await showEnded.tap();
    await expect(warm).toBeVisible();
    await expect(deleted).toBeVisible();

    await state.tap();
    await screen.getByRole("option", "Busy", { exact: true }).tap();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(busy).toBeVisible();
    await expect(warm).toBeHidden();
    await expect(deleted).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(busy).toBeVisible();
    await expect(warm).toBeVisible();
    await expect(deleted).toBeVisible();
    await app.screenshot("runners-filter-all-states");
  });

  test("attributes runner deletion to the user in Simplified Chinese", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/runners");
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "简体中文").tap();

    const runners = screen.getByRole("table", "运行器", { exact: true });
    const warm = runners.getByRole("row").filter({ hasText: "0193b000…00f2" });
    await warm
      .getByRole("button", `删除运行器 ${MOCK_IDS.warmRunner}`, { exact: true })
      .tap();
    const dialog = screen.getByRole("alertdialog", "删除此运行器？");
    await dialog.getByRole("button", "删除运行器").tap();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("checkbox", "显示已结束的运行器").tap();
    await expect(
      warm.getByRole("cell", "由用户删除", { exact: true }),
    ).toBeVisible();
    await app.screenshot("runner-deleted-by-user-zh-hans");
  });

  test("shows the new and existing outcomes after deleting a warm runner", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/runners");

    const runners = screen.getByRole("table", "Runners");
    const warm = runners.getByRole("row").filter({ hasText: "0193b000…00f2" });
    const completed = runners
      .getByRole("row")
      .filter({ hasText: "0193b000…00f3" });
    await screen.getByRole("checkbox", "Show ended runners").tap();
    await expect(warm.getByRole("cell", "Warm")).toBeVisible();
    await expect(completed.getByRole("cell", "Work done")).toBeVisible();

    await warm
      .getByRole("button", `Delete runner ${MOCK_IDS.warmRunner}`)
      .tap();
    const dialog = screen.getByRole("alertdialog", "Delete this runner?");
    await dialog.getByRole("button", "Delete runner").tap();

    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await expect(warm.getByRole("cell", "Deleted by user")).toBeVisible();
    await expect(completed.getByRole("cell", "Work done")).toBeVisible();
    await screen.getByRole("link", "Audit events").tap();
    await expect(screen.getByRole("cell", "Runner deleted")).toBeVisible();
    const deletions = await browser.evaluate(
      () =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Audit events"] tbody td',
          ),
        ).filter((cell) => cell.textContent === "Runner deleted").length,
    );
    expect(deletions).toBe(1);
  });
});

describe("audit", () => {
  function auditRows(browser: WebFixtures["browser"]) {
    return browser.evaluate(() =>
      Array.from(
        document.querySelectorAll('table[aria-label="Audit events"] tbody tr'),
        (row) => ({
          action: row.querySelector("td:nth-child(2)")?.textContent ?? null,
          targetId:
            row.querySelector("td:nth-child(4) code")?.textContent ?? null,
        }),
      ),
    );
  }

  const seededRows = [
    { action: "Dev session created", targetId: MOCK_IDS.queuedDev },
    { action: "Dev session created", targetId: MOCK_IDS.devSessionOther },
    { action: "OwnSand link set", targetId: MOCK_IDS.ownsandAcmeLink },
  ];

  test("loads each older audit event once when a new event arrives", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.audit-pagination", "enabled");
      return null;
    });
    await app.open("/orgs/acme/sandrun");
    await screen.getByRole("link", "Audit events").tap();

    const audit = screen.getByRole("table", "Audit events");
    const showMore = screen.getByRole("button", "Show more");
    await expect(audit.getByRole("row")).toHaveCount(2);
    await showMore.tap();
    await expect(audit.getByRole("row")).toHaveCount(3);
    expect(await auditRows(browser)).toEqual(seededRows.slice(0, 2));
    expect(
      await browser.evaluate(() => window.sandrunAuditPaginationHead ?? null),
    ).toEqual({
      action: AuditAction.REQUEST_CANCELED,
      targetId: MOCK_IDS.queuedJob,
    });
    await showMore.tap();
    await expect(audit.getByRole("row")).toHaveCount(4);
    // The full last page returns a token, so one more request reads the empty
    // terminal page, adds no row and then hides "Show more".
    await expect(showMore).toBeVisible();
    await showMore.tap();
    await expect(showMore).toBeHidden();
    await expect(audit.getByRole("row")).toHaveCount(4);
    await app.screenshot("audit-paginated-order");
    expect(await auditRows(browser)).toEqual(seededRows);
  });

  test("shows the newest event first", async ({ app, browser, screen }) => {
    await app.open("/orgs/acme/sandrun/audit");

    await expect(screen.getByRole("table", "Audit events")).toBeVisible();
    await app.screenshot("audit-single-page-order");
    expect(await auditRows(browser)).toEqual(seededRows);
  });

  test("reads and copies a full target ID on a narrow screen", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 700 });
    await app.open("/orgs/acme/sandrun/audit");
    const events = screen.getByRole("list", "Audit events");
    await expect(events).toContainText(MOCK_IDS.queuedDev);
    // Headless Chromium can deny system clipboard access. Capture the values
    // at the browser clipboard API to check the Copy action.
    await browser.evaluate(() => {
      const copied: string[] = [];
      Object.assign(window, { auditCopied: copied });
      Object.defineProperty(navigator.clipboard, "writeText", {
        configurable: true,
        value: async (value: string) => {
          copied.push(value);
        },
      });
      return null;
    });
    const copied = () => browser.evaluate(() => window.auditCopied ?? []);
    const focused = () =>
      browser.evaluate(
        () => document.activeElement?.getAttribute("aria-label") ?? null,
      );

    const label = `Copy Dev session ${MOCK_IDS.queuedDev}`;
    for (let step = 0; step < 20 && (await focused()) !== label; step += 1) {
      await browser.keyboard.press("Tab");
    }
    expect(await focused()).toBe(label);
    await browser.keyboard.press("Enter");
    await expect.poll(copied).toEqual([MOCK_IDS.queuedDev]);

    await screen
      .getByRole("button", `Copy Dev session ${MOCK_IDS.devSessionOther}`)
      .tap();
    await expect
      .poll(copied)
      .toEqual([MOCK_IDS.queuedDev, MOCK_IDS.devSessionOther]);
    expect(
      await browser.evaluate(
        () =>
          document.documentElement.scrollWidth <=
          document.documentElement.clientWidth,
      ),
    ).toBe(true);
    await app.screenshot("audit-full-target-ids-narrow");
  });

  for (const layout of [
    {
      name: "wide",
      width: 1280,
      rows: 'table[aria-label="Audit events"] tbody tr',
    },
    { name: "narrow", width: 375, rows: 'ul[aria-label="Audit events"] > li' },
  ]) {
    test(`names the service of a delegated event on a ${layout.name} screen`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate((key: string) => {
        sessionStorage.setItem(key, "enabled");
        return null;
      }, AUDIT_DELEGATED_FIXTURE);
      await browser.setViewport({ width: layout.width, height: 800 });
      await app.open("/orgs/acme/sandrun/audit");

      await expect(
        screen.getByText(AUDIT_SERVICE_CLIENT_ID, { exact: true }),
      ).toBeVisible();
      // Only the delegated event names a service. The event with an API key
      // keeps its own suffix, and the direct events show the user alone.
      const actors = await browser.evaluate((selector: string) => {
        return Array.from(document.querySelectorAll(selector), (row) => ({
          service: row.textContent?.includes("via service") ?? false,
          key: row.textContent?.includes("with API key") ?? false,
          serviceText:
            Array.from(row.querySelectorAll("span.muted"), (span) => {
              return span.textContent?.trim();
            }).find((text) => text?.startsWith("via service")) ?? null,
        }));
      }, layout.rows);
      expect(actors.filter((row) => row.service)).toHaveLength(1);
      expect(actors.filter((row) => row.key)).toHaveLength(1);
      expect(actors.find((row) => row.service)?.serviceText).toBe(
        `via service ${AUDIT_SERVICE_CLIENT_ID}`,
      );
      expect(
        await browser.evaluate(
          () =>
            document.documentElement.scrollWidth <=
            document.documentElement.clientWidth,
        ),
      ).toBe(true);
      await app.screenshot(`audit-delegated-service-${layout.name}`);
    });
  }

  const auditCopyLabel = (index: number) =>
    `Copy Dev session ${auditLongListTargetId(index)}`;

  async function openLongAudit(
    app: WebFixtures["app"],
    browser: WebFixtures["browser"],
    width: number,
  ) {
    await app.open("/");
    await browser.evaluate((key: string) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, AUDIT_LONG_LIST_FIXTURE);
    await browser.setViewport({ width, height: 780 });
    await app.open("/orgs/acme/sandrun/audit");
    await browser.evaluate(() => {
      const copied: string[] = [];
      Object.assign(window, { auditCopied: copied });
      Object.defineProperty(navigator.clipboard, "writeText", {
        configurable: true,
        value: async (value: string) => {
          copied.push(value);
        },
      });
      return null;
    });
  }

  function focusedAuditControl(browser: WebFixtures["browser"]) {
    return browser.evaluate(() => {
      const active = document.activeElement;
      if (!(active instanceof HTMLElement)) return null;
      const rect = active.getBoundingClientRect();
      const region = active.closest(".table-wrap");
      const regionRect = region?.getBoundingClientRect() ?? null;
      return {
        label: active.getAttribute("aria-label"),
        top: rect.top,
        bottom: rect.bottom,
        left: rect.left,
        right: rect.right,
        viewportWidth: window.innerWidth,
        viewportHeight: window.innerHeight,
        regionLeft: regionRect?.left ?? null,
        regionRight: regionRect?.right ?? null,
      };
    });
  }

  async function expectFocusedAuditControl(
    browser: WebFixtures["browser"],
    label: string,
  ) {
    await expect
      .poll(async () => (await focusedAuditControl(browser))?.label ?? null)
      .toBe(label);
    const bounds = await focusedAuditControl(browser);
    expect(bounds).not.toBeNull();
    expect(bounds!.top).toBeGreaterThanOrEqual(0);
    expect(bounds!.bottom).toBeLessThanOrEqual(bounds!.viewportHeight);
    expect(bounds!.left).toBeGreaterThanOrEqual(0);
    expect(bounds!.right).toBeLessThanOrEqual(bounds!.viewportWidth);
    if (bounds!.regionLeft !== null && bounds!.regionRight !== null) {
      expect(bounds!.left).toBeGreaterThanOrEqual(bounds!.regionLeft - 1);
      expect(bounds!.right).toBeLessThanOrEqual(bounds!.regionRight + 1);
    }
  }

  test("keeps the focused audit control across the card breakpoint", async ({
    app,
    browser,
    screen,
  }) => {
    for (const [fromWidth, toWidth] of [
      [761, 760],
      [760, 761],
    ] as const) {
      await openLongAudit(app, browser, fromWidth);
      const label34 = auditCopyLabel(33);
      const copy34 = screen.getByRole("button", label34);
      await copy34.focus();
      await expect(copy34).toBeFocused();
      await expectFocusedAuditControl(browser, label34);

      await browser.setViewport({ width: toWidth, height: 780 });
      if (toWidth <= 760) {
        await expect(screen.getByRole("table", "Audit events")).toHaveCount(0);
      } else {
        await expect(screen.getByRole("list", "Audit events")).toHaveCount(0);
      }
      await expectFocusedAuditControl(browser, label34);

      await browser.keyboard.press("Enter");
      await expect
        .poll(() => browser.evaluate(() => window.auditCopied ?? []))
        .toEqual([auditLongListTargetId(33)]);
      await browser.keyboard.press("Tab");
      await expectFocusedAuditControl(browser, auditCopyLabel(34));
    }
  });

  test("keeps the focused audit control when resizing within one layout", async ({
    app,
    browser,
    screen,
  }) => {
    for (const [fromWidth, toWidth] of [
      [761, 770],
      [760, 755],
    ] as const) {
      await openLongAudit(app, browser, fromWidth);
      const label34 = auditCopyLabel(33);
      const copy34 = screen.getByRole("button", label34);
      await copy34.focus();
      await expect(copy34).toBeFocused();

      await browser.setViewport({ width: toWidth, height: 780 });
      await expectFocusedAuditControl(browser, label34);
      await browser.keyboard.press("Enter");
      await expect
        .poll(() => browser.evaluate(() => window.auditCopied ?? []))
        .toEqual([auditLongListTargetId(33)]);
    }
  });
});

describe("keyboard scrolling in tables", () => {
  const workTables = [
    {
      path: "/requests",
      tableName: "Requests",
      state: "Ended",
      action: /^Cancel request /,
      empty: "No requests match",
    },
    {
      path: "/runners",
      tableName: "Runners",
      state: "Deleted",
      action: /^Delete runner /,
      empty: "No runners match",
    },
    {
      path: "/dev-sessions",
      tableName: "Dev sessions",
      state: "Canceled",
      action: "Delete",
      empty: "No dev sessions",
    },
  ];

  async function tabToTableRegion(
    {
      browser,
      screen,
    }: Pick<WebFixtures, "browser"> & Pick<TestFixtures, "screen">,
    regionName: string,
  ) {
    const region = screen.getByRole("region", regionName, { exact: true });
    // Tab from the page to the region without focusing it programmatically.
    for (let stop = 0; stop < 40; stop += 1) {
      await browser.keyboard.press("Tab");
      const label = await browser.evaluate(
        () => document.activeElement?.getAttribute("aria-label") ?? null,
      );
      if (label === regionName) break;
    }
    await expect(region).toBeFocused();
  }

  for (const scenario of [
    { path: "", tableName: "Waiting requests", lastColumn: "Waiting" },
    { path: "", tableName: "Devices", lastColumn: "SandRun runners" },
    { path: "/audit", tableName: "Audit events", lastColumn: "Affected user" },
    ...workTables.map((table) => ({ ...table, lastColumn: "Actions" })),
  ]) {
    const { path, tableName, lastColumn } = scenario;
    // The waiting queue needs the narrower content area beside the
    // desktop sidebar to overflow. The sidebar appears above 900 px.
    const width = tableName === "Waiting requests" ? 901 : 761;
    test(`scrolls the ${tableName} table with the arrow keys at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.setViewport({ width, height: 844 });
      await app.open(`/orgs/acme/sandrun${path}`);

      const table = screen.getByRole("table", tableName, { exact: true });
      if ("state" in scenario) {
        if (path === "/dev-sessions") {
          await table.getByRole("button", "Delete", { exact: true }).tap();
          const dialog = screen.getByRole(
            "alertdialog",
            "Delete this dev session?",
          );
          await dialog.getByRole("button", "Delete dev session").tap();
          await expect(dialog).toBeHidden();
          await expect(screen.getByText(scenario.empty)).toBeVisible();
          await waitForDialogExit(browser);
          await screen.getByRole("checkbox", "Show ended dev sessions").tap();
        } else {
          await screen.getByRole("combobox", "State").tap();
          await screen
            .getByRole("option", scenario.state, { exact: true })
            .tap();
        }
        await expect(
          table.getByRole("cell", scenario.state, { exact: true }),
        ).toBeVisible();
        await expect(table.getByRole("button")).toHaveCount(0);
      }

      const regionName = `${tableName} table`;
      const region = screen.getByRole("region", regionName, { exact: true });
      await expect(region).toHaveAttribute("tabindex", "0");
      await expect(
        region
          .getByRole("table", tableName, { exact: true })
          .getByRole("columnheader", lastColumn),
      ).toBeVisible();

      await tabToTableRegion({ browser, screen }, regionName);
      const focusedLabel = () =>
        browser.evaluate(
          () => document.activeElement?.getAttribute("aria-label") ?? null,
        );

      const metrics = await browser.evaluate(() => {
        const region = document.activeElement!;
        const style = getComputedStyle(region);
        return {
          overflow: region.scrollWidth - region.clientWidth,
          ring: `${style.outlineStyle} ${style.outlineWidth}`,
          scrollLeft: region.scrollLeft,
        };
      });
      expect(metrics.overflow).toBeGreaterThan(0);
      expect(metrics.ring).toBe("solid 2px");
      expect(metrics.scrollLeft).toBe(0);

      const scrollLeft = () =>
        browser.evaluate(() => document.activeElement?.scrollLeft ?? 0);
      // Wait for the first native scroll animation to finish before reversing it.
      await browser.evaluate(() => {
        const region = document.activeElement!;
        region.addEventListener(
          "scrollend",
          () => region.setAttribute("data-test-scroll-ended", ""),
          { once: true },
        );
        return null;
      });
      await browser.keyboard.press("ArrowRight");
      await expect(region).toHaveAttribute("data-test-scroll-ended", "");
      expect(await scrollLeft()).toBeGreaterThan(10);
      await browser.keyboard.press("ArrowLeft");
      await expect.poll(scrollLeft).toBe(0);
      await expect(region).toBeFocused();

      await browser.keyboard.press("Tab");
      expect(await focusedLabel()).not.toBe(regionName);
      await browser.keyboard.press("Shift+Tab");
      await expect(region).toBeFocused();
      await browser.keyboard.press("Shift+Tab");
      expect(await focusedLabel()).not.toBe(regionName);
    });
  }

  for (const { path, tableName, action, empty } of workTables) {
    test(`tabs through ${tableName} IDs to its first row action`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.setViewport({ width: 761, height: 844 });
      await app.open(`/orgs/acme/sandrun${path}`);

      const regionName = `${tableName} table`;
      const region = screen.getByRole("region", regionName, { exact: true });
      const firstAction = region.getByRole("button", action).first();
      await expect(firstAction).toBeVisible();
      await tabToTableRegion({ browser, screen }, regionName);
      const summaries = browser.locator(
        `table[aria-label="${tableName}"] tbody details.short-id > summary`,
      );
      const idCount = await browser.evaluate(
        ({ tableName }) => {
          const table = document.querySelector(
            `table[aria-label="${tableName}"]`,
          );
          const firstAction = table?.querySelector("tbody button");
          if (!firstAction) throw new Error("Expected the first row action");
          return [
            ...(table?.querySelectorAll("tbody details.short-id > summary") ??
              []),
          ].filter((summary) =>
            Boolean(
              summary.compareDocumentPosition(firstAction) &
              Node.DOCUMENT_POSITION_FOLLOWING,
            ),
          ).length;
        },
        { tableName },
      );
      expect(idCount).toBeGreaterThan(0);
      for (let index = 0; index < idCount; index += 1) {
        const summary = summaries.nth(index);
        const id = await summary.getAttribute("aria-label");
        expect(id).toBeTruthy();
        await browser.keyboard.press("Tab");
        await expect(summary).toBeFocused();
        await browser.keyboard.press("Enter");
        await expect(screen.getByText(id!, { exact: true })).toBeVisible();
      }
      await browser.keyboard.press("Tab");
      await expect(firstAction).toBeFocused();
    });

    test(`omits the ${tableName} region from the empty view`, async ({
      app,
      screen,
    }) => {
      await app.open(`/orgs/globex/sandrun${path}`);

      await expect(screen.getByText(empty, { exact: true })).toBeVisible();
      await expect(
        screen.getByRole("region", `${tableName} table`, { exact: true }),
      ).toHaveCount(0);
    });
  }

  test("reveals a full request ID on a mobile card with touch", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.setViewport({ width: 375, height: 844 });
    await app.open("/orgs/acme/sandrun/requests");

    const id = MOCK_IDS.queuedJob;
    const shortId = `${id.slice(0, 8)}…${id.slice(-4)}`;
    await screen.getByText(shortId, { exact: true }).tap();
    await expect(screen.getByText(id, { exact: true })).toBeVisible();
  });

  test("omits the table regions on empty overview and audit pages", async ({
    app,
    screen,
  }) => {
    await app.open("/orgs/globex/sandrun");

    await expect(screen.getByRole("status", "Queue updates")).toContainText(
      "Live",
    );
    await expect(screen.getByText("No request is waiting")).toBeVisible();
    await expect(screen.getByRole("status", "Loading the queue")).toBeHidden();
    await expect(
      screen.getByRole("status", "Loading the runners"),
    ).toBeHidden();
    await expect(
      screen.getByRole("link", "Manage devices in OwnSand"),
    ).toHaveAttribute("href", "/orgs/globex/ownsand/devices");
    await expect(
      screen.getByRole("region", "Waiting requests table"),
    ).toBeHidden();
    await expect(screen.getByRole("region", "Devices table")).toBeHidden();

    await app.open("/orgs/globex/sandrun/audit");
    await expect(screen.getByText("No audit events")).toBeVisible();
    await expect(screen.getByRole("region", "Audit events table")).toBeHidden();
  });
});

describe("requests", () => {
  test("shows both remaining requests after Show more", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.request-pagination", "enabled");
      return null;
    });
    await app.open("/orgs/northwind/sandrun/requests");

    const table = screen.getByRole("table", "Requests");
    const showMore = screen.getByRole("button", "Show more");
    await expect(table.getByText("request-50", { exact: true })).toBeVisible();
    await expect(table.getByText("request-51", { exact: true })).toBeHidden();
    await showMore.tap();

    await expect(table.getByText("request-51", { exact: true })).toBeVisible();
    await expect(table.getByText("request-52", { exact: true })).toBeVisible();
    await expect(showMore).toBeHidden();
  });

  test("shows the terminal state of a repeated request in its original row", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.request-pagination", "terminal-overlap");
      return null;
    });
    await app.open("/orgs/globex/sandrun/requests");

    const table = screen.getByRole("table", "Requests");
    const showMore = screen.getByRole("button", "Show more");
    const queued = table.getByRole("row").filter({
      has: screen.getByText("request-49", { exact: true }),
    });
    const terminal = table.getByRole("row").filter({
      has: screen.getByText("request-25", { exact: true }),
    });
    const sources = () =>
      browser.evaluate(() =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Requests"] tbody td:nth-child(4)',
          ),
          (cell) => cell.textContent,
        ),
      );
    const firstPage = Array.from({ length: 50 }, (_, i) => `request-${i + 1}`);

    await expect(
      terminal.getByRole("button", /^Cancel request /),
    ).toBeVisible();
    await screen.getByRole("checkbox", "Show ended requests").tap();
    await showMore.tap();

    await expect(
      terminal.getByRole("cell", "Expired", { exact: true }),
    ).toBeVisible();
    await expect(
      terminal.getByRole("cell", "Maximum queue wait reached"),
    ).toBeVisible();
    await expect(
      terminal.getByRole("cell", "2 min", { exact: true }),
    ).toBeVisible();
    await expect(terminal.getByRole("button", /^Cancel request /)).toBeHidden();
    await expect(queued.getByRole("button", /^Cancel request /)).toBeVisible();
    expect(await sources()).toEqual(firstPage);

    await showMore.tap();
    await expect(table.getByText("request-51", { exact: true })).toBeVisible();
    await expect(showMore).toBeHidden();
    await expect(queued.getByRole("button", /^Cancel request /)).toBeVisible();
    await expect(
      terminal.getByRole("cell", "Expired", { exact: true }),
    ).toBeVisible();
    await expect(terminal.getByRole("button", /^Cancel request /)).toBeHidden();
    expect(await sources()).toEqual([...firstPage, "request-51"]);
  });

  test("shows only requests that match the selected kind and state", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/requests");

    const requests = screen.getByRole("table", "Requests");
    const requestIds = () =>
      browser.evaluate(() =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Requests"] tbody td:first-child code[title]',
          ),
          (code) => code.getAttribute("title"),
        ),
      );
    await expect(requests).toContainText("windows-dev");
    await expect(requests).toContainText("build (ubuntu)");
    await expect
      .poll(requestIds)
      .toEqual([MOCK_IDS.runningJob, MOCK_IDS.queuedJob, MOCK_IDS.queuedDev]);

    await screen.getByRole("combobox", "Kind").tap();
    await screen.getByRole("option", "GitHub job").tap();
    await expect
      .poll(requestIds)
      .toEqual([MOCK_IDS.runningJob, MOCK_IDS.queuedJob]);

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "Queued").tap();
    await expect.poll(requestIds).toEqual([MOCK_IDS.queuedJob]);
  });

  test("shows active requests in queue order before ended requests", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1280, height: 900 });
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, REQUEST_HISTORY_ORDER_FIXTURE);
    await app.open("/orgs/acme/sandrun/requests");

    await expect(
      screen.getByText(
        "The list shows GitHub Actions jobs and dev sessions, plus historical requests from retired workload kinds. Active requests are sorted by priority, highest first, then by queue time, oldest first. When shown, ended requests follow, most recently ended first. A request that changes while more pages load, including one that ends, keeps its loaded position until the list reloads.",
        { exact: true },
      ),
    ).toBeVisible();

    const table = screen.getByRole("table", "Requests");
    const endedRequest = screen.getByText("acme-robotics/site · deploy", {
      exact: true,
    });
    const newerEndedRequest = screen.getByText(NEWER_ENDED_REQUEST_SOURCE, {
      exact: true,
    });
    const sources = () =>
      browser.evaluate(() =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Requests"] tbody td:nth-child(4)',
          ),
          (cell) => cell.textContent,
        ),
      );
    const activeSources = [
      "acme-robotics/firmware · build (ubuntu)",
      "acme-robotics/firmware · test (ubuntu)",
      "mock-user-owner",
    ];
    await expect(table).toContainText("build (ubuntu)");
    await expect(endedRequest).toBeHidden();
    await expect(newerEndedRequest).toBeHidden();
    expect(await sources()).toEqual(activeSources);
    await app.screenshot("requests-active-order");
    await screen.getByRole("checkbox", "Show ended requests").tap();
    await expect(table).toContainText("deploy");
    const queuedJob = table
      .getByRole("row")
      .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
    await expect(
      queuedJob.getByRole("button", /^Cancel request /),
    ).toBeVisible();
    await expect(endedRequest).toBeVisible();
    await expect(newerEndedRequest).toBeVisible();
    const runningJob = table.getByRole("row").filter({
      hasText: "acme-robotics/firmware · build (ubuntu)",
    });
    const endedJob = table.getByRole("row").filter({ has: endedRequest });
    await expect(
      runningJob.getByRole("cell", "1 min", { exact: true }),
    ).toBeVisible();
    await expect(
      endedJob.getByRole("cell", "3 min", { exact: true }),
    ).toBeVisible();
    expect(await sources()).toEqual([
      ...activeSources,
      NEWER_ENDED_REQUEST_SOURCE,
      "acme-robotics/site · deploy",
    ]);
    await app.screenshot("requests-active-and-ended-order");
    await screen.getByRole("checkbox", "Show ended requests").tap();
    await expect(table).toContainText("build (ubuntu)");
    await expect(endedRequest).toBeHidden();
    await expect(newerEndedRequest).toBeHidden();
    expect(await sources()).toEqual(activeSources);
  });
});

describe("work management dialogs and organization role refresh", () => {
  function focusTab() {
    // Age cached data before triggering the normal tab-focus refresh.
    const now = Date.now;
    Date.now = () => now() + 10_001;
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "hidden",
    });
    window.dispatchEvent(new Event("visibilitychange"));
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
    window.dispatchEvent(new Event("visibilitychange"));
    return null;
  }

  async function openWorkDialog(
    { app, browser, screen }: WebFixtures & Pick<TestFixtures, "screen">,
    opening: (typeof workDialogOpenings)[number],
  ) {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, WORK_DIALOG_PERMISSION_FIXTURE);
    const path = `/orgs/acme/sandrun/${opening.page}`;
    await app.open(path);

    const row = screen
      .getByRole(opening.rowRole)
      .filter({ hasText: opening.row });
    const opener = (
      opening.opener === "Create runner profile" ? screen : row
    ).getByRole("button", opening.opener, { exact: true });
    const dialog = screen.getByRole(opening.role, opening.title);
    await opener.tap();
    await expect(dialog).toBeVisible();

    const refreshRole = async (role: Role) => {
      const readCount = await browser.evaluate((next) => {
        const fixture = window.sandrunWorkDialogPermissionFixture!;
        const count = fixture.organizationReads.length;
        fixture.setRole(next);
        return count;
      }, role);
      await browser.evaluate(focusTab);
      await expect
        .poll(() =>
          browser.evaluate(
            (previous) =>
              window.sandrunWorkDialogPermissionFixture!.organizationReads.slice(
                previous,
              ),
            readCount,
          ),
        )
        .toEqual([role]);
    };
    const mutations = () =>
      browser.evaluate(() =>
        window.sandrunWorkDialogPermissionFixture!.mutations.map(
          ({ method }) => method,
        ),
      );
    return { path, row, opener, dialog, refreshRole, mutations };
  }

  for (const opening of workDialogOpenings) {
    test(`dismisses ${opening.title} on downgrade and requires a new opening`, async ({
      app,
      browser,
      screen,
    }) => {
      const { path, row, opener, dialog, refreshRole, mutations } =
        await openWorkDialog({ app, browser, screen }, opening);
      const name = dialog.getByLabel("Name", { exact: true });
      if (opening.draftDefault !== undefined) await name.fill("unsent-draft");

      await refreshRole(Role.MEMBER);
      await expect(dialog).toHaveCount(0);
      await expect(opener).toHaveCount(0);
      await expect(row).toBeVisible();
      await expect(browser).toHaveURL(path);
      expect(await mutations()).toEqual([]);
      await app.screenshot(
        `work-dialog-member-${opening.page}-${opening.opener.toLowerCase().replaceAll(" ", "-")}`,
      );

      await refreshRole(Role.ADMIN);
      await expect(opener).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await waitForDialogExit(browser);
      await opener.tap();
      await expect(dialog).toBeVisible();
      if (opening.draftDefault !== undefined) {
        await expect(name).toHaveValue(opening.draftDefault);
      }
      expect(await mutations()).toEqual([]);
    });
  }

  async function refreshWorkList(
    browser: WebFixtures["browser"],
    mode: WorkListMode,
  ) {
    const before = await browser.evaluate((next) => {
      const fixture = window.sandrunWorkDialogPermissionFixture!;
      fixture.setWorkListMode(next);
      return fixture.workListReads.length;
    }, mode);
    await browser.evaluate(focusTab);
    await expect
      .poll(() =>
        browser.evaluate(
          (count) =>
            window.sandrunWorkDialogPermissionFixture!.workListReads.slice(
              count,
            ),
          before,
        ),
      )
      .toContain(mode);
  }

  for (const { opening, method, modes } of [
    {
      opening: runnerDelete,
      method: "DeleteRunner",
      modes: ["ended", "missing", "deleting"],
    },
    {
      opening: ownSessionDelete,
      method: "DeleteDevSession",
      modes: ["ended", "missing"],
    },
  ] as const) {
    for (const mode of modes) {
      test(`withdraws the ${opening.page} deletion confirmation when the row is ${mode}`, async ({
        app,
        browser,
        screen,
      }) => {
        const { dialog, row, opener, mutations } = await openWorkDialog(
          { app, browser, screen },
          opening,
        );
        await app.screenshot(`${opening.page}-delete-before-${mode}`);
        // Keep the original button to attempt submission after its dialog closes.
        await browser.evaluate((name) => {
          const button = Array.from(
            document.querySelectorAll<HTMLButtonElement>(
              '[role="alertdialog"] button',
            ),
          ).find((element) => element.textContent?.trim() === name);
          if (!button) throw new Error("Missing delete confirmation button");
          document.addEventListener(
            "attempt-stale-delete",
            () => button.click(),
            { once: true },
          );
          return null;
        }, opening.action);
        await refreshWorkList(browser, mode);

        await expect(dialog).toHaveCount(0);
        await expect(opener).toHaveCount(0);
        if (mode === "missing") {
          await expect(row).toHaveCount(0);
        } else {
          await expect(row).toBeVisible();
        }
        await browser.evaluate(() =>
          document.dispatchEvent(new Event("attempt-stale-delete")),
        );
        expect(await mutations()).toEqual([]);
        await app.screenshot(`${opening.page}-delete-after-${mode}`);
      });
    }

    for (const mode of ["active", "unavailable"] as const) {
      const outcome =
        mode === "active"
          ? "a refresh that keeps the row active"
          : "a transient refresh failure";
      test(`keeps the ${opening.page} deletion confirmation after ${outcome}`, async ({
        app,
        browser,
        screen,
      }) => {
        const { dialog, mutations } = await openWorkDialog(
          { app, browser, screen },
          opening,
        );
        await refreshWorkList(browser, mode);
        if (mode === "unavailable") {
          await expect(
            screen.getByText(/The last refresh failed/),
          ).toBeVisible();
          await browser.evaluate(() => {
            window.sandrunWorkDialogPermissionFixture!.setWorkListMode(
              "active",
            );
            return null;
          });
        }
        await expect(dialog).toBeVisible();
        await app.screenshot(`${opening.page}-delete-after-${mode}`);
        await dialog.getByRole("button", opening.action).tap();
        await expect.poll(mutations).toEqual([method]);
      });
    }
  }

  test("keeps a profile draft across a refresh that preserves permission", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, refreshRole, mutations } = await openWorkDialog(
      { app, browser, screen },
      editProfile,
    );
    const name = dialog.getByLabel("Name", { exact: true });
    await name.fill("linux-build-updated");

    await refreshRole(Role.ADMIN);
    await expect(dialog).toBeVisible();
    await expect(name).toHaveValue("linux-build-updated");
    await app.screenshot("work-dialog-admin-profile-draft");
    await dialog.getByRole("button", editProfile.action).tap();
    await expect.poll(mutations).toEqual(["UpdateRunnerProfile"]);
  });

  test("keeps the caller's dev session confirmation on downgrade", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, refreshRole, mutations } = await openWorkDialog(
      { app, browser, screen },
      ownSessionDelete,
    );

    await refreshRole(Role.MEMBER);
    await expect(dialog).toBeVisible();
    await app.screenshot("work-dialog-member-own-dev-session");
    await dialog.getByRole("button", ownSessionDelete.action).tap();
    await expect.poll(mutations).toEqual(["DeleteDevSession"]);
  });
});

describe("request cancellation", () => {
  async function openRequests({
    app,
    browser,
    screen,
  }: WebFixtures & Pick<TestFixtures, "screen">) {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, REQUEST_CANCELLATION_FIXTURE);
    await app.open("/orgs/acme/sandrun/requests");
    const table = screen.getByRole("table", "Requests");
    const job = table
      .getByRole("row")
      .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
    const dev = table.getByRole("row").filter({ hasText: "windows-dev" });
    const cancel = job.getByRole(
      "button",
      `Cancel request ${MOCK_IDS.queuedJob}`,
    );
    const dialog = screen.getByRole("alertdialog", "Cancel this request?");
    const confirm = dialog.getByRole("button", "Cancel request");
    const notice = screen.getByText("The request is no longer queued.");
    const cancellations = () =>
      browser.evaluate(
        () => window.sandrunRequestCancellationFixture!.state.cancellations,
      );
    const refreshCalls = () =>
      browser.evaluate(
        () => window.sandrunRequestCancellationFixture!.state.refreshCalls,
      );

    await cancel.tap();
    await confirm.tap();
    await expect.poll(cancellations).toEqual([MOCK_IDS.queuedJob]);
    return {
      job,
      dev,
      cancel,
      dialog,
      confirm,
      notice,
      cancellations,
      refreshCalls,
    };
  }

  for (const viewport of [
    { width: 1280, height: 800, cards: false },
    { width: 390, height: 844, cards: true },
  ] as const) {
    test(`shows a cancellation rejection at the final row on a ${viewport.width}px viewport`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({
        width: viewport.width,
        height: viewport.height,
      });
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "enabled");
        return null;
      }, REQUEST_CANCELLATION_LONG_LIST_FIXTURE);
      await app.open("/orgs/acme/sandrun/requests");
      const list = viewport.cards
        ? screen.getByRole("list", "Requests")
        : screen.getByRole("table", "Requests");
      const finalJob = list
        .getByRole(viewport.cards ? "listitem" : "row")
        .filter({ hasText: "acme-robotics/firmware · job 30" });
      await expect(finalJob).toBeVisible();
      await finalJob.getByRole("button", /^Cancel request /).tap();
      const dialog = screen.getByRole("alertdialog", "Cancel this request?");
      await expect(dialog).toBeVisible();
      await dialog.getByRole("button", "Cancel request").tap();
      await expect
        .poll(() =>
          browser.evaluate(
            () =>
              window.sandrunRequestCancellationLongListFixture!.state
                .cancellations.length,
          ),
        )
        .toBe(1);
      await browser.evaluate(() => {
        const fixture = window.sandrunRequestCancellationLongListFixture!;
        fixture.completeCancellation();
        fixture.completeRefresh();
        return null;
      });
      const notice = screen.getByText("The request is no longer queued.");
      await expect(notice).toBeVisible();
      await expect(notice).toBeInViewport();
      await expect(dialog).toHaveCount(0);
      await expect(finalJob).toHaveCount(0);
      await expect(list.getByRole("button", /^Cancel request /)).toHaveCount(
        29,
      );
      await expect
        .poll(() =>
          browser.evaluate(() => {
            const active = document.activeElement;
            const box =
              active instanceof HTMLElement
                ? active.getBoundingClientRect()
                : undefined;
            return {
              role: active?.getAttribute("role") ?? null,
              text: active?.textContent ?? null,
              inViewport:
                box !== undefined &&
                box.top >= 0 &&
                box.bottom <= window.innerHeight &&
                box.height > 0,
            };
          }),
        )
        .toEqual({
          role: "alert",
          text: "The request is no longer queued.",
          inViewport: true,
        });
      await app.screenshot(`request-cancellation-long-list-${viewport.width}`);
    });
  }

  for (const viewport of [
    { width: 1280, height: 800, cards: false },
    { width: 390, height: 844, cards: true },
  ] as const) {
    test(`keeps the rejection focused when a refresh empties the ${viewport.width}px list`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({
        width: viewport.width,
        height: viewport.height,
      });
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "enabled");
        return null;
      }, REQUEST_CANCELLATION_FIXTURE);
      await app.open("/orgs/acme/sandrun/requests");
      await screen.getByRole("combobox", "Kind").tap();
      await screen.getByRole("option", "GitHub job").tap();
      await screen.getByRole("combobox", "State").tap();
      await screen.getByRole("option", "Queued").tap();
      const list = viewport.cards
        ? screen.getByRole("list", "Requests")
        : screen.getByRole("table", "Requests");
      await expect(list.getByRole("button", /^Cancel request /)).toHaveCount(1);
      const job = list
        .getByRole(viewport.cards ? "listitem" : "row")
        .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
      await expect(job).toBeVisible();
      await job.getByRole("button", /^Cancel request /).tap();
      const dialog = screen.getByRole("alertdialog", "Cancel this request?");
      await expect(dialog).toBeVisible();
      await dialog.getByRole("button", "Cancel request").tap();
      await expect
        .poll(() =>
          browser.evaluate(
            () =>
              window.sandrunRequestCancellationFixture!.state.cancellations
                .length,
          ),
        )
        .toBe(1);
      await browser.evaluate(() => {
        window.sandrunRequestCancellationFixture!.completeCancellation("ended");
        return null;
      });
      const notice = screen.getByText("The request is no longer queued.");
      await expect(notice).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await waitForDialogExit(browser);
      await browser.evaluate(() => {
        window.sandrunRequestCancellationFixture!.completeRefresh();
        return null;
      });
      await expect(screen.getByText("No requests match")).toBeVisible();
      await expect(notice).toBeVisible();
      await expect(notice).toBeInViewport();
      await expect
        .poll(() =>
          browser.evaluate(() => {
            const active = document.activeElement;
            const box =
              active instanceof HTMLElement
                ? active.getBoundingClientRect()
                : undefined;
            return {
              role: active?.getAttribute("role") ?? null,
              text: active?.textContent ?? null,
              inViewport:
                box !== undefined &&
                box.top >= 0 &&
                box.bottom <= window.innerHeight &&
                box.height > 0,
            };
          }),
        )
        .toEqual({
          role: "alert",
          text: "The request is no longer queued.",
          inViewport: true,
        });
      await app.screenshot(
        `request-cancellation-single-row-empty-${viewport.width}`,
      );
    });
  }

  test("returns focus to the matching card action after crossing the card layout breakpoint", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, REQUEST_CANCELLATION_FIXTURE);
    await app.open("/orgs/acme/sandrun/requests");
    const table = screen.getByRole("table", "Requests");
    const job = table
      .getByRole("row")
      .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
    await job.getByRole("button", /^Cancel request /).tap();
    const dialog = screen.getByRole("alertdialog", "Cancel this request?");
    await expect(dialog).toBeVisible();

    await browser.setViewport({ width: 360, height: 844 });
    const list = screen.getByRole("list", "Requests");
    const jobCard = list
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
    const cardCancel = jobCard.getByRole("button", /^Cancel request /);
    await expect(cardCancel).toBeVisible();
    await expect(dialog).toBeVisible();

    await browser.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(cardCancel).toBeFocused();
  });

  test("retires Cancel when the request leaves the queue during confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, cancel, dialog, notice, cancellations, refreshCalls } =
      await openRequests({ app, browser, screen });
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeCancellation("running");
      return null;
    });
    await expect.poll(refreshCalls).toBe(1);
    await expect(dialog).toHaveCount(0);
    await expect(notice).toBeVisible();
    await expect(
      job.getByRole("cell", "Queued", { exact: true }),
    ).toBeVisible();
    await expect(cancel).toHaveCount(0);
    await app.screenshot("request-cancellation-rejected-during-refresh");

    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeRefresh();
      return null;
    });
    await expect(
      job.getByRole("cell", "Running", { exact: true }),
    ).toBeVisible();
    await expect(cancel).toHaveCount(0);
    expect(await cancellations()).toEqual([MOCK_IDS.queuedJob]);
    await app.screenshot("request-cancellation-refreshed-to-running");
  });

  test("keeps a reopened confirmation disabled while the first cancellation is in flight", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, cancel, dialog, confirm, cancellations } = await openRequests({
      app,
      browser,
      screen,
    });
    await expect(confirm).toBeDisabled();

    await dialog.getByRole("button", "Cancel", { exact: true }).tap();
    await expect(dialog).toHaveCount(0);
    await waitForDialogExit(browser);
    await cancel.tap();
    await expect(dialog).toBeVisible();
    await expect(confirm).toBeDisabled();
    // Wait for the entrance transition before the visual record.
    await expect
      .poll(() =>
        browser.evaluate(
          () =>
            document
              .querySelector('[role="alertdialog"]')!
              .getAnimations({ subtree: true }).length,
        ),
      )
      .toBe(0);
    await app.screenshot("request-cancellation-reopened-confirmation-disabled");
    expect(await cancellations()).toEqual([MOCK_IDS.queuedJob]);

    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeCancellation(
        "unavailable",
      );
      return null;
    });
    await expect(confirm).toBeEnabled();
    expect(await cancellations()).toEqual([MOCK_IDS.queuedJob]);
    await expect(job).toBeVisible();
  });

  test("keeps a stale cancellation hidden and allows a failed list refresh to be retried", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, cancel, dialog, notice } = await openRequests({
      app,
      browser,
      screen,
    });
    await browser.evaluate(() => {
      const fixture = window.sandrunRequestCancellationFixture!;
      fixture.completeCancellation("ended");
      fixture.completeRefresh(true);
      return null;
    });
    const retry = screen.getByRole("button", "Try again", { exact: true });
    await expect(retry).toBeEnabled();
    await expect(dialog).toHaveCount(0);
    await expect(notice).toBeVisible();
    await expect(job).toBeVisible();
    await expect(cancel).toHaveCount(0);
    await app.screenshot("request-cancellation-list-recovery-available");

    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeRefresh();
      return null;
    });
    await waitForDialogExit(browser);
    await retry.tap();
    await expect(job).toHaveCount(0);
  });

  for (const [outcome, destination] of [
    ["running", "Running"],
    ["ended", "Ended"],
  ] as const) {
    test(`finds the transitioned request with the ${destination} filter`, async ({
      app,
      browser,
      screen,
    }) => {
      const { job, dev, notice } = await openRequests({
        app,
        browser,
        screen,
      });
      await browser.evaluate((outcome) => {
        const fixture = window.sandrunRequestCancellationFixture!;
        fixture.completeCancellation(outcome);
        fixture.completeRefresh();
        return null;
      }, outcome);
      if (outcome === "ended") {
        // The default list hides ended work, but the rejection stays visible.
        await expect(job).toHaveCount(0);
      }
      await expect(notice).toBeVisible();
      await waitForDialogExit(browser);

      if (outcome === "ended") {
        await screen.getByRole("checkbox", "Show ended requests").tap();
        await expect(job).toBeVisible();
        await expect(notice).toBeVisible();
      }
      const stateFilter = screen.getByRole("combobox", "State");
      await stateFilter.tap();
      await screen.getByRole("option", destination, { exact: true }).tap();
      await expect(
        job.getByRole("cell", destination, { exact: true }),
      ).toBeVisible();
      await expect(notice).toBeVisible();
      await expect(job.getByRole("button", /^Cancel request /)).toBeHidden();
      await app.screenshot(`request-cancellation-filter-${outcome}`);

      await stateFilter.tap();
      await screen.getByRole("option", "Failed", { exact: true }).tap();
      await expect(screen.getByText("No requests match")).toBeVisible();
      await expect(notice).toHaveCount(0);
      await app.screenshot(`request-cancellation-failed-after-${outcome}`);

      await stateFilter.tap();
      await screen.getByRole("option", "Queued", { exact: true }).tap();
      await expect(dev).toBeVisible();
      await expect(job).toHaveCount(0);
      await expect(notice).toHaveCount(0);
      await app.screenshot(`request-cancellation-queued-after-${outcome}`);
    });
  }

  test("allows cancellation again after the request returns to the queue", async ({
    app,
    browser,
    screen,
  }) => {
    const {
      job,
      cancel,
      dialog,
      confirm,
      notice,
      cancellations,
      refreshCalls,
    } = await openRequests({ app, browser, screen });
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeCancellation(
        "requeued",
      );
      return null;
    });
    await expect.poll(refreshCalls).toBe(1);
    await expect(dialog).toHaveCount(0);
    await expect(notice).toBeVisible();
    await expect(cancel).toHaveCount(0);
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeRefresh();
      return null;
    });

    await expect(
      screen.getByText(
        "The selected attempt changed. The request is queued again and can be canceled.",
      ),
    ).toBeVisible();
    await expect(notice).toHaveCount(0);
    await expect(cancel).toBeVisible();
    await waitForDialogExit(browser);
    await cancel.tap();
    await confirm.tap();
    await expect(job).toHaveCount(0);
    expect(await cancellations()).toEqual([
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedJob,
    ]);
    // The first confirmation targeted attempt 0; after the requeue to attempt
    // 1 the fresh confirmation must carry the new count.
    expect(
      await browser.evaluate(
        () =>
          window.sandrunRequestCancellationFixture!.state.expectedStartAttempts,
      ),
    ).toEqual([0, 1]);
  });

  test("refreshes the list after a late rejection and preserves the next confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, dev, dialog, confirm, notice, cancellations, refreshCalls } =
      await openRequests({ app, browser, screen });
    await browser.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await waitForDialogExit(browser);
    await dev.getByRole("button", /^Cancel request /).tap();
    await expect(dialog).toBeVisible();
    await browser.evaluate(() => {
      const fixture = window.sandrunRequestCancellationFixture!;
      fixture.completeCancellation("running");
      fixture.completeRefresh();
      return null;
    });
    await expect.poll(refreshCalls).toBe(1);
    await expect(job.getByText("Running", { exact: true })).toBeVisible();
    await expect(notice).toHaveCount(0);
    await expect(confirm).toBeEnabled();
    await app.screenshot(
      "request-cancellation-next-confirmation-after-late-rejection",
    );

    await confirm.tap();
    await expect(dialog).toHaveCount(0);
    await expect(dev).toHaveCount(0);
    expect(await cancellations()).toEqual([
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedDev,
    ]);
  });

  test("retries transient cancellation failures and refreshes after success", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, dialog, confirm, cancellations } = await openRequests({
      app,
      browser,
      screen,
    });
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeCancellation(
        "unavailable",
      );
      return null;
    });
    await expect(
      dialog.getByText(
        "SandRun is not available right now. Try again in a moment.",
      ),
    ).toBeVisible();
    await expect(confirm).toBeEnabled();
    await app.screenshot("request-cancellation-transient-retry");

    await confirm.tap();
    await expect(dialog).toHaveCount(0);
    await expect(job).toHaveCount(0);
    expect(await cancellations()).toEqual([
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedJob,
    ]);
    await app.screenshot("request-cancellation-list-after-success");
  });
});

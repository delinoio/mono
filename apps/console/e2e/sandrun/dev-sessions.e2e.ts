// SPDX-License-Identifier: Apache-2.0

import { describe, test } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";
import { isUuidV7 } from "sandrun-sdk";
import {
  DELETION_RUNNER_ID,
  DELETION_SESSION_LABEL,
  DEV_SESSION_DELETION_FIXTURE,
} from "../../products/sandrun/e2e/dev-session-deletion-fixture.ts";
import {
  DEV_SESSION_REFRESH_CASES,
  DEV_SESSION_READ_MODES,
  DEV_SESSION_REFRESH_FIXTURE,
  type DevSessionRefreshMode,
} from "../../products/sandrun/e2e/dev-session-refresh-fixture.ts";
import {
  MEMBER_REMOVAL_FIXTURE,
  MEMBER_SESSION_LABEL,
  REMOVED_MEMBER_ID,
  REMOVED_MEMBER_KEY_ID,
} from "../../products/sandrun/e2e/member-removal-fixture.ts";
import {
  DELETING_RUNNER_ID,
  OWNSAND_REMOVAL_FIXTURE,
} from "../../products/sandrun/e2e/ownsand-removal-fixture.ts";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";

import { ACME, NORTHWIND } from "./seed-data.ts";

describe("Dev session deletion", () => {
  test("moves the paired runner from the active list to history", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key: string) => {
      sessionStorage.setItem(key, "running");
      return null;
    }, DEV_SESSION_DELETION_FIXTURE);
    await app.open("/orgs/acme/sandrun");

    const runnersLink = screen.getByRole("link", "Runners");
    const runner = screen
      .getByRole("table", "Runners")
      .getByRole("row")
      .filter({ hasText: DELETION_RUNNER_ID });
    await runnersLink.tap();
    await expect(runner.getByRole("cell", "Busy")).toBeVisible();

    await screen.getByRole("link", "Dev sessions").tap();
    const session = screen
      .getByRole("table", "Dev sessions")
      .getByRole("row")
      .filter({ hasText: DELETION_SESSION_LABEL });
    await session.getByRole("button", "Delete").tap();
    const dialog = screen.getByRole("alertdialog", "Delete this dev session?");
    await dialog.getByRole("button", "Delete dev session").tap();
    await expect(dialog).toBeHidden();
    await expect(session).toHaveCount(0);
    await waitForDialogExit(browser);

    await runnersLink.tap();
    await expect(runner).toHaveCount(0);
    await screen.getByRole("checkbox", "Show ended runners").tap();
    await expect(runner.getByRole("cell", "Deleted by user")).toBeVisible();
  });
});

describe("OwnSand removal and work lists", () => {
  useModuleFixture("sandrun");
  const lists = [
    {
      name: "Requests",
      row: "0193b000…00e3",
      active: "Queued",
      ended: "Canceled",
      action: `Cancel request ${MOCK_IDS.queuedDev}`,
      loading: "Loading requests",
      empty: "No requests match",
      history: "Show ended requests",
    },
    {
      name: "Runners",
      row: DELETION_RUNNER_ID,
      active: "Busy",
      ended: "Deleted",
      action: `Delete runner ${DELETION_RUNNER_ID}`,
      loading: "Loading runners",
      empty: "No runners match",
      history: "Show ended runners",
    },
    {
      name: "Dev sessions",
      row: DELETION_SESSION_LABEL,
      active: "Running",
      ended: "Ended",
      action: "Delete",
      loading: "Loading dev sessions",
      empty: "No dev sessions",
      history: "Show ended dev sessions",
    },
  ] as const;

  for (const mode of ["success", "rejected"] as const) {
    test(`refreshes work after OwnSand removal only on success (${mode})`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, value]) => {
          sessionStorage.setItem(key, value);
          return null;
        },
        [OWNSAND_REMOVAL_FIXTURE, mode],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await screen.getByRole("link", "Acme Robotics Owner").tap();

      const switcher = screen.getByRole("combobox", "Organization");
      const requests = screen.getByRole("link", "Requests");
      const reads = () =>
        browser.evaluate(() => window.sandrunOwnSandRemovalFixture!.reads);
      const pendingReads = () =>
        browser.evaluate(() =>
          window.sandrunOwnSandRemovalFixture!.pendingReads(),
        );
      const waitForRead = async (list: string) => {
        await expect
          .poll(async () => (await pendingReads()).map(({ key }) => key))
          .toEqual([list]);
        const [read] = await pendingReads();
        return read!;
      };
      const workRow = (list: (typeof lists)[number]) =>
        screen.getByRole("table", list.name).getByRole("row").filter({
          hasText: list.row,
        });
      const finishRead = (list: string, fail = false) =>
        browser.evaluate(
          ([name, failed]) => {
            window.sandrunOwnSandRemovalFixture!.finishRead(name, failed);
            return null;
          },
          [list, fail] as const,
        );

      await requests.tap();
      await switcher.tap();
      await screen.getByRole("option", "Northwind Labs").tap();
      await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/requests`);
      await expect(screen.getByText("No requests match")).toBeVisible();
      await switcher.tap();
      await screen.getByRole("option", "Acme Robotics").tap();

      for (const list of lists) {
        await screen.getByRole("link", list.name).tap();
        const row = workRow(list);
        await expect(row.getByRole("cell", list.active)).toBeVisible();
        await expect(row.getByRole("button", list.action)).toBeVisible();
        await screen.getByRole("checkbox", list.history).tap();
        await expect(row.getByRole("cell", list.active)).toBeVisible();
        await expect(row.getByRole("button", list.action)).toBeVisible();
      }
      const before = await reads();
      for (const list of lists) {
        const filters = before
          .filter(
            (read) => read.list === list.name && read.organizationId === ACME,
          )
          .map((read) => read.includeEnded);
        expect(filters).toContain(false);
        expect(filters).toContain(true);
      }

      await screen.getByRole("link", "Integrations").tap();
      await screen.getByRole("button", "Remove link", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        "Remove the OwnSand link?",
      );
      await dialog.getByRole("button", "Remove link").tap();

      if (mode === "rejected") {
        await expect(
          dialog.getByText("Fixture rejected link removal."),
        ).toBeVisible();
        await app.screenshot("ownsand-removal-rejected");
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        for (const list of lists) {
          await screen.getByRole("link", list.name).tap();
          await expect(
            workRow(list).getByRole("button", list.action),
          ).toBeVisible();
        }
        expect(await reads()).toEqual(before);
        return;
      }

      await expect(screen.getByText("OwnSand is not linked")).toBeVisible();
      await waitForDialogExit(browser);
      await switcher.tap();
      await screen.getByRole("option", "Northwind Labs").tap();
      await requests.tap();
      await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/requests`);
      await expect(screen.getByText("No requests match")).toBeVisible();
      expect(
        (await reads()).filter((read) => read.organizationId === NORTHWIND),
      ).toEqual(before.filter((read) => read.organizationId === NORTHWIND));
      await switcher.tap();
      await screen.getByRole("option", "Acme Robotics").tap();
      await expect(browser).toHaveURL(`/orgs/${ACME}/requests`);

      for (const list of lists) {
        const listLink = screen.getByRole("link", list.name);
        await listLink.tap();
        const loading = screen.getByRole("status", list.loading);
        await expect(loading).toBeVisible();
        const first = await waitForRead(list.name);
        await screen.getByRole("link", "Integrations").tap();
        await expect.poll(pendingReads).toEqual([]);
        await listLink.tap();
        await expect(loading).toBeVisible();
        const replacement = await waitForRead(list.name);
        expect(replacement.id).not.toBe(first.id);
        await expect(workRow(list)).toHaveCount(0);
        await expect(
          screen.getByRole("button", list.action, { exact: true }),
        ).toHaveCount(0);
        if (list.name === "Requests") {
          await app.screenshot("ownsand-removal-requests-pending");
          await finishRead(list.name, true);
          await expect(
            screen.getByText("Fixture rejected the work read."),
          ).toBeVisible();
          await expect(workRow(list)).toHaveCount(0);
          await expect(
            screen.getByRole("button", list.action, { exact: true }),
          ).toHaveCount(0);
          await app.screenshot("ownsand-removal-requests-error");
          await screen.getByRole("button", "Try again").tap();
          await expect(loading).toBeVisible();
          await waitForRead(list.name);
        }
        await finishRead(list.name);
        await expect(screen.getByText(list.empty)).toBeVisible();
        expect(await pendingReads()).toEqual([]);

        await screen.getByRole("checkbox", list.history).tap();
        const row = workRow(list);
        await expect(row.getByRole("cell", list.ended)).toBeVisible();
        await expect(row.getByRole("button", list.action)).toHaveCount(0);
        if (list.name === "Runners") {
          await expect(row.getByRole("cell", "Clean up")).toBeVisible();
          const deletingRunner = screen
            .getByRole("table", "Runners")
            .getByRole("row")
            .filter({ hasText: DELETING_RUNNER_ID });
          await expect(
            deletingRunner.getByRole("cell", "Deleted", { exact: true }),
          ).toBeVisible();
          await expect(
            deletingRunner.getByRole("cell", "Deleted by user"),
          ).toBeVisible();
        }
        expect(
          (await reads())
            .slice(before.length)
            .some(
              (read) =>
                read.list === list.name &&
                read.organizationId === ACME &&
                read.includeEnded,
            ),
        ).toBe(true);
        await app.screenshot(
          `ownsand-removal-${list.name.toLowerCase().replaceAll(" ", "-")}-history`,
        );
      }
    });
  }
});

describe("Dev Sessions after profile rename", () => {
  test("reloads dev session rows with the renamed profile", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.dev-session-profile-rename", "enabled");
      return null;
    });
    await app.open("/orgs/acme/sandrun");

    await screen.getByRole("link", "Runner profiles").tap();
    const windows = screen
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" });
    await windows.getByRole("button", "Edit windows-dev").tap();
    const edit = screen.getByRole("dialog", "Edit windows-dev");
    await edit.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("windows-dev-renamed");
    // The seeded profile is a legacy Windows profile, which the API rejects
    // unless the save also moves it to a supported guest OS.
    await edit.getByRole("combobox", "Guest OS").tap();
    await screen.getByRole("option", "Linux", { exact: true }).tap();
    await edit.getByLabel("Workspace path").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("/work");
    await edit.getByRole("combobox", "Source").tap();
    await screen
      .getByRole("option", "OwnSand base image of the guest OS", {
        exact: true,
      })
      .tap();
    await edit.getByRole("button", "Save changes").tap();
    await waitForDialogExit(browser);
    await expect(
      screen.getByText("windows-dev-renamed ·", { exact: false }),
    ).toBeVisible();

    await screen.getByRole("link", "Dev sessions").tap();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    const rows = screen.getByRole("table", "Dev sessions").getByRole("row");
    for (const label of ["msvc build", "compiler check"]) {
      const row = rows.filter({ hasText: label });
      await expect(
        row.getByRole("cell", "windows-dev-renamed", { exact: true }),
      ).toBeVisible();
    }
    const other = rows.filter({ hasText: "other profile session" });
    await expect(
      other.getByRole("cell", "linux-build", { exact: true }),
    ).toBeVisible();
    await app.screenshot("dev-sessions-after-profile-rename");
  });
});

describe("Dev Sessions after member removal", () => {
  useModuleFixture("sandrun");
  for (const outcome of ["confirmed", "dismissed", "rejected"] as const) {
    test(`refreshes Dev Sessions after a ${outcome} member removal`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, value]) => {
          sessionStorage.setItem(key, value);
          return null;
        },
        [
          MEMBER_REMOVAL_FIXTURE,
          outcome === "rejected" ? "rejected" : "success",
        ],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await screen.getByRole("link", "Acme Robotics Owner").tap();

      const sessions = screen.getByRole("link", "Dev sessions");
      const switcher = screen.getByRole("combobox", "Organization");
      const showEnded = screen.getByRole("checkbox", "Show ended dev sessions");
      const table = screen.getByRole("table", "Dev sessions");
      const row = table
        .getByRole("row")
        .filter({ hasText: MEMBER_SESSION_LABEL });
      const member = screen
        .getByRole("listitem")
        .filter({ hasText: REMOVED_MEMBER_ID });
      const loading = screen.getByRole("status", "Loading dev sessions");
      const reads = () =>
        browser.evaluate(() => window.sandrunMemberRemovalFixture!.reads);
      const readPending = () =>
        browser.evaluate(
          () => window.sandrunMemberRemovalFixture!.state.readPending,
        );
      const changeOrg = async (name: string) => {
        await switcher.tap();
        await screen.getByRole("option", name).tap();
      };

      await sessions.tap();
      await changeOrg("Northwind Labs");
      await expect(
        screen.getByText("No dev sessions", { exact: true }),
      ).toBeVisible();
      await changeOrg("Acme Robotics");
      await expect(row.getByRole("cell", "Queued")).toBeVisible();
      await expect(row.getByRole("button", "Delete")).toBeVisible();
      await showEnded.tap();
      await expect(table).toContainText("compiler check");
      const primed = await reads();
      expect(
        primed
          .filter((read) => read.organizationId === ACME)
          .map((read) => read.includeEnded),
      ).toContain(false);
      expect(
        primed
          .filter((read) => read.organizationId === ACME)
          .map((read) => read.includeEnded),
      ).toContain(true);
      expect(
        primed
          .filter((read) => read.organizationId === NORTHWIND)
          .map((read) => read.includeEnded),
      ).toContain(false);

      await screen.getByRole("link", "Members").tap();
      await member.getByRole("button", "Remove", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Remove ${REMOVED_MEMBER_ID}?`,
      );
      const confirm = dialog.getByRole("button", "Remove member");
      await confirm.tap();

      if (outcome === "rejected") {
        await expect(
          dialog.getByText("Fixture rejected member removal."),
        ).toBeVisible();
        await expect(confirm).toBeEnabled();
        await app.screenshot("member-removal-rejected");
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await browser.back();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        expect(await reads()).toEqual(primed);
        return;
      }

      await expect
        .poll(() =>
          browser.evaluate(
            () => window.sandrunMemberRemovalFixture!.state.removalPending,
          ),
        )
        .toBe(true);
      if (outcome === "dismissed") {
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await expect(dialog).toBeHidden();
        await browser.back();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        expect(await reads()).toEqual(primed);
      }
      await browser.evaluate(() => {
        window.sandrunMemberRemovalFixture!.finishRemoval();
        return null;
      });
      if (outcome === "confirmed") {
        await expect(dialog).toBeHidden();
        await expect(member).toHaveCount(0);
        await browser.back();
      }

      await expect.poll(readPending).toBe(true);
      await expect(browser).toHaveURL(`/orgs/${ACME}/dev-sessions`);
      await expect(loading).toBeVisible();
      await expect(row).toHaveCount(0);
      await expect(
        screen.getByRole("button", "Delete", { exact: true }),
      ).toHaveCount(0);
      await app.screenshot(`member-removal-${outcome}-pending`);
      const failRead = outcome === "dismissed";
      await browser.evaluate((fail) => {
        window.sandrunMemberRemovalFixture!.finishRead(fail);
        return null;
      }, failRead);
      if (failRead) {
        await expect(
          screen.getByText("Fixture rejected the session read."),
        ).toBeVisible();
        await expect(row).toHaveCount(0);
        await expect(
          screen.getByRole("button", "Delete", { exact: true }),
        ).toHaveCount(0);
        await app.screenshot("member-removal-read-error");
        await screen.getByRole("button", "Try again").tap();
      }
      await expect(table).toContainText("msvc build");
      await expect(row).toHaveCount(0);

      await changeOrg("Northwind Labs");
      await expect(
        screen.getByText("No dev sessions", { exact: true }),
      ).toBeVisible();
      expect(
        (await reads()).filter((read) => read.organizationId === NORTHWIND),
      ).toEqual(primed.filter((read) => read.organizationId === NORTHWIND));
      await changeOrg("Acme Robotics");
      await expect(table).toContainText("msvc build");
      await showEnded.tap();
      await expect(row.getByRole("cell", "Canceled")).toBeVisible();
      await expect(row.getByRole("cell", "Member removed")).toBeVisible();
      await expect(row.getByRole("button", "Delete")).toHaveCount(0);
      expect(
        (await reads())
          .slice(primed.length)
          .some(
            ({ organizationId, includeEnded }) =>
              organizationId === ACME && includeEnded,
          ),
      ).toBe(true);
      await app.screenshot(`member-removal-${outcome}-history`);
      if (outcome === "confirmed") {
        await screen.getByRole("link", "Audit events").tap();
        const audit = screen.getByRole("table", "Audit events");
        const revocations = audit.getByRole("row").filter({
          hasText: "API key revoked",
        });
        await expect(revocations).toHaveCount(1);
        await expect(
          revocations.getByRole("cell", REMOVED_MEMBER_ID, { exact: true }),
        ).toBeVisible();
        expect(
          await browser.evaluate(
            () =>
              Array.from(
                document.querySelectorAll<HTMLTableRowElement>(
                  'table[aria-label="Audit events"] tbody tr',
                ),
              )
                .find((row) => row.cells[1]?.textContent === "API key revoked")
                ?.cells[3]?.querySelector("code")?.textContent ?? null,
          ),
        ).toBe(REMOVED_MEMBER_KEY_ID);
        const removal = audit
          .getByRole("row")
          .filter({ has: screen.getByRole("cell", "Member removed") });
        await expect(
          removal.getByRole("cell", REMOVED_MEMBER_ID, { exact: true }),
        ).toBeVisible();
        const membershipId = await browser.evaluate(
          () =>
            Array.from(
              document.querySelectorAll<HTMLTableRowElement>(
                'table[aria-label="Audit events"] tbody tr',
              ),
            )
              .find((row) => row.cells[1]?.textContent === "Member removed")
              ?.cells[3]?.querySelector("code")?.textContent ?? "",
        );
        expect(isUuidV7(membershipId)).toBe(true);
        await app.screenshot("member-removal-audit");
        await screen.getByRole("link", "API keys").tap();
        await expect(
          screen.getByText("claude-on-laptop · Active"),
        ).toBeVisible();
      }
    });
  }
});

describe("Dev session refresh from work", () => {
  for (const scenario of DEV_SESSION_REFRESH_CASES) {
    for (const mode of ["success", scenario.failureMode] as const) {
      test(`refreshes Dev Sessions after ${scenario.page} (${mode})`, async ({
        app,
        browser,
        screen,
      }) => {
        await app.open("/");
        await browser.evaluate(
          ([key, mode]: [string, DevSessionRefreshMode]) => {
            sessionStorage.setItem(key, mode);
            return null;
          },
          [DEV_SESSION_REFRESH_FIXTURE, mode],
        );
        await app.open("/orgs/acme/sandrun");
        const devSessions = screen.getByRole("link", "Dev sessions");
        const showEnded = screen.getByRole(
          "checkbox",
          "Show ended dev sessions",
        );
        const table = screen.getByRole("table", "Dev sessions");
        const row = table
          .getByRole("row")
          .filter({ hasText: scenario.session });
        const reads = () =>
          browser.evaluate(() => window.sandrunDevSessionReads ?? []);

        await devSessions.tap();
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        await showEnded.tap();
        await expect(table).toContainText("compiler check");
        const primedReads = await reads();
        expect(primedReads).toContain(false);
        expect(primedReads).toContain(true);

        await screen.getByRole("link", scenario.page).tap();
        const workRow = screen
          .getByRole("table", scenario.page)
          .getByRole("row")
          .filter({ hasText: scenario.workRow });
        await workRow.getByRole("button", scenario.action).tap();
        const dialog = screen.getByRole("alertdialog", scenario.dialog);
        await dialog.getByRole("button", scenario.confirm).tap();

        if (mode !== "success") {
          await expect(dialog.getByText(scenario.error)).toBeVisible();
          await expect(
            dialog.getByRole("button", scenario.confirm),
          ).toBeEnabled();
          await app.screenshot(`${scenario.screenshot}-failure`);
          await dialog.getByRole("button", "Cancel", { exact: true }).tap();
          await expect(dialog).toBeHidden();
          await waitForDialogExit(browser);
          await expect(workRow).toBeVisible();
          await devSessions.tap();
          await expect(
            row.getByRole("cell", scenario.activeState),
          ).toBeVisible();
          await expect(row.getByRole("button", "Delete")).toBeVisible();
          expect(await reads()).toEqual(primedReads);
          return;
        }

        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        await expect(workRow).toBeHidden();
        await devSessions.tap();
        await expect(row).toHaveCount(0);
        const defaultRefresh = await reads();
        expect(defaultRefresh.slice(primedReads.length)).toContain(false);
        await app.screenshot(`${scenario.screenshot}-default`);

        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        expect((await reads()).slice(defaultRefresh.length)).toContain(true);
        await app.screenshot(`${scenario.screenshot}-ended`);
      });
    }
  }
});

describe("Dev session actions while the refresh from work is pending or failing", () => {
  for (const scenario of DEV_SESSION_REFRESH_CASES) {
    for (const mode of DEV_SESSION_READ_MODES) {
      test(`hides the ended session in every warmed filter after ${scenario.page} while the read is ${
        mode === "hold-read" ? "pending" : "failing"
      }`, async ({ app, browser, screen }) => {
        await app.open("/");
        await browser.evaluate(
          ([key, mode]: [string, DevSessionRefreshMode]) => {
            sessionStorage.setItem(key, mode);
            return null;
          },
          [DEV_SESSION_REFRESH_FIXTURE, mode],
        );
        await app.open("/orgs/acme/sandrun");
        const devSessions = screen.getByRole("link", "Dev sessions");
        const showEnded = screen.getByRole(
          "checkbox",
          "Show ended dev sessions",
        );
        const owner = screen.getByRole("combobox", "Owner");
        const table = screen.getByRole("table", "Dev sessions");
        const row = table
          .getByRole("row")
          .filter({ hasText: scenario.session });
        // The other seeded dev session of the case list that the work
        // mutation does not touch.
        const other = DEV_SESSION_REFRESH_CASES.find(
          (candidate) => candidate !== scenario,
        )!;
        const otherRow = table
          .getByRole("row")
          .filter({ hasText: other.session });
        const pendingReads = () =>
          browser.evaluate(
            () => window.sandrunDevSessionRefresh!.pendingReads().length,
          );
        const selectOwner = async (name: "Everyone" | "Only mine") => {
          await owner.tap();
          await screen.getByRole("option", name, { exact: true }).tap();
        };

        // Warm Everyone and Only mine, each with and without ended sessions.
        await devSessions.tap();
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await showEnded.tap();
        await expect(table).toContainText("compiler check");
        await selectOwner("Only mine");
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toBeVisible();

        await screen.getByRole("link", scenario.page).tap();
        const workRow = screen
          .getByRole("table", scenario.page)
          .getByRole("row")
          .filter({ hasText: scenario.workRow });
        await workRow.getByRole("button", scenario.action).tap();
        const dialog = screen.getByRole("alertdialog", scenario.dialog);
        await dialog.getByRole("button", scenario.confirm).tap();
        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        await expect(workRow).toBeHidden();

        // Everyone, without ended sessions: the read is pending or failing,
        // and the cache has dropped the ended session but not the other one.
        await devSessions.tap();
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await expect(row).toHaveCount(0);
        await expect(table.getByRole("button", "Delete")).toHaveCount(1);
        if (mode === "hold-read") {
          await expect.poll(pendingReads).toBeGreaterThan(0);
        } else {
          await expect(
            screen.getByRole("button", "Try again", { exact: true }),
          ).toBeVisible();
          await expect(row).toHaveCount(0);
        }
        await app.screenshot(`${scenario.screenshot}-${mode}-everyone-default`);

        // Everyone, with ended sessions: terminal and without Delete, while
        // the other cached rows stay.
        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("cell", scenario.activeState)).toHaveCount(
          0,
        );
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await expect(table).toContainText("compiler check");
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await app.screenshot(`${scenario.screenshot}-${mode}-everyone-ended`);

        // Only mine, with ended sessions.
        await selectOwner("Only mine");
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await app.screenshot(`${scenario.screenshot}-${mode}-mine-ended`);

        // Only mine, without ended sessions.
        await showEnded.tap();
        await expect(row).toHaveCount(0);
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await app.screenshot(`${scenario.screenshot}-${mode}-mine-default`);

        // The replacement reads succeed: the lists show the terminal result.
        await browser.evaluate(() => {
          window.sandrunDevSessionRefresh!.settleReads();
          return null;
        });
        // Opening a list that failed to refresh reads it again.
        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await selectOwner("Everyone");
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await showEnded.tap();
        await expect(row).toHaveCount(0);
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await app.screenshot(`${scenario.screenshot}-${mode}-settled`);
      });
    }
  }
});

describe("Runner deletion that returns a failed runner", () => {
  test("ends the cached dev session while the Dev sessions read is pending", async ({
    app,
    browser,
    screen,
  }) => {
    const scenario = DEV_SESSION_REFRESH_CASES[1];
    await app.open("/");
    await browser.evaluate(
      ([key, mode]: [string, DevSessionRefreshMode]) => {
        sessionStorage.setItem(key, mode);
        return null;
      },
      [DEV_SESSION_REFRESH_FIXTURE, "failed-runner"],
    );
    await app.open("/orgs/acme/sandrun");
    const devSessions = screen.getByRole("link", "Dev sessions");
    const table = screen.getByRole("table", "Dev sessions");
    const row = table.getByRole("row").filter({ hasText: scenario.session });

    await devSessions.tap();
    await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
    await expect(row.getByRole("button", "Delete")).toBeVisible();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    await expect(table).toContainText("compiler check");

    await screen.getByRole("link", scenario.page).tap();
    const workRow = screen
      .getByRole("table", scenario.page)
      .getByRole("row")
      .filter({ hasText: scenario.workRow });
    await workRow.getByRole("button", scenario.action).tap();
    const dialog = screen.getByRole("alertdialog", scenario.dialog);
    await dialog.getByRole("button", scenario.confirm).tap();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    await devSessions.tap();
    await expect
      .poll(() =>
        browser.evaluate(
          () => window.sandrunDevSessionRefresh!.pendingReads().length,
        ),
      )
      .toBeGreaterThan(0);
    // The default list drops the ended session.
    await expect(row).toHaveCount(0);
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
    await expect(row.getByRole("cell", scenario.activeState)).toHaveCount(0);
    await expect(row.getByRole("button", "Delete")).toHaveCount(0);
    await app.screenshot("failed-runner-dev-session-pending-read");
  });
});

describe("Dev session deletion while the refresh is pending or failing", () => {
  const label = DEV_SESSION_REFRESH_CASES[1].session;

  for (const mode of [...DEV_SESSION_READ_MODES, "fail-delete"] as const) {
    test(`shows the Delete result on Dev sessions (${mode})`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, mode]: [string, DevSessionRefreshMode]) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        [DEV_SESSION_REFRESH_FIXTURE, mode],
      );
      await app.open("/orgs/acme/sandrun");
      await screen.getByRole("link", "Dev sessions").tap();
      const showEnded = screen.getByRole("checkbox", "Show ended dev sessions");
      const table = screen.getByRole("table", "Dev sessions");
      const row = table.getByRole("row").filter({ hasText: label });
      await expect(row.getByRole("button", "Delete")).toBeVisible();
      await showEnded.tap();
      await expect(table).toContainText("compiler check");
      await showEnded.tap();

      await row.getByRole("button", "Delete").tap();
      const dialog = screen.getByRole(
        "alertdialog",
        "Delete this dev session?",
      );
      await dialog.getByRole("button", "Delete dev session").tap();

      if (mode === "fail-delete") {
        await expect(
          dialog.getByText("Fixture rejected deletion."),
        ).toBeVisible();
        await app.screenshot("dev-session-delete-rejected");
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await expect(row.getByRole("cell", "Running")).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        return;
      }

      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(row).toHaveCount(0);
      await app.screenshot(`dev-session-delete-${mode}-default`);
      await showEnded.tap();
      await expect(row.getByRole("cell", "Ended")).toBeVisible();
      await expect(row.getByRole("cell", "Session deleted")).toBeVisible();
      await expect(row.getByRole("button", "Delete")).toHaveCount(0);
      await app.screenshot(`dev-session-delete-${mode}-ended`);
    });
  }
});

describe("member names in Audit and Dev Sessions", () => {
  useModuleFixture("sandrun");
  test("keeps fallback labels on a roster error and uses names from the recovered roster", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/audit`);

    const audit = screen.getByRole("table", "Audit events");
    await expect(audit).toContainText("Mina Kim");
    await expect(audit).toContainText("mock-user-nora");

    await screen.getByRole("link", "Members").tap();
    await expect(
      screen.getByText("Some members are not shown yet."),
    ).toBeVisible();
    await screen.getByRole("button", "Try again").tap();
    await expect(screen.getByText("Nora Lee")).toBeVisible();

    await screen.getByRole("link", "Audit events").tap();
    await expect(audit).toContainText("Nora Lee");
    await expect(screen.getByText("mock-user-nora")).toBeHidden();

    await screen.getByRole("link", "Dev sessions").tap();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    await expect(screen.getByRole("table", "Dev sessions")).toContainText(
      "Mina Kim (you)",
    );
    await expect(screen.getByRole("cell", "Nora Lee")).toBeVisible();
  });
});

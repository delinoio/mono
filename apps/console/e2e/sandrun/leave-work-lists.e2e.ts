// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { type Browser, describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect, type TestFixtures } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-sandrun/src/mock/mock-api.ts";
import { waitForDialogExit } from "../../../../packages/console-sandrun/e2e/dialog-exit.ts";
import { LEAVE_WORK_LISTS_FIXTURE } from "../../../../packages/console-sandrun/e2e/leave-work-lists-fixture.ts";
import { MEMBERSHIP_INVITATION_SECRET } from "../../../../packages/console-sandrun/e2e/membership-invitation-fixture.ts";

useModuleFixture("sandrun");

type App = WebFixtures["app"];
type Screen = TestFixtures["screen"];

const ACME_PATH = `/orgs/${MOCK_IDS.acme}`;
const WORK_LIST_METHODS = ["ListRequests", "ListRunners", "ListDevSessions"];

/** The number of Acme work list reads that the fixture has recorded. */
function acmeReads(browser: Browser) {
  return browser.evaluate(
    ([methods, acme]) =>
      Object.fromEntries(
        methods.map((method) => [
          method,
          window.sandrunLeaveWorkLists!.state.reads.filter(
            (read) => read.method === method && read.organizationId === acme,
          ).length,
        ]),
      ),
    [WORK_LIST_METHODS, MOCK_IDS.acme] as const,
  );
}

/**
 * Signs in as the Acme owner, opens the three work lists so that the console
 * caches them, hands the ownership to a member and opens the Leave
 * confirmation. The fixture holds the leave response.
 */
async function openLeave({
  app,
  browser,
  screen,
}: {
  app: App;
  browser: Browser;
  screen: Screen;
}) {
  await app.open("/");
  await browser.evaluate((key) => {
    sessionStorage.setItem(key, "enabled");
    return null;
  }, LEAVE_WORK_LISTS_FIXTURE);
  await screen.getByRole("button", "Sign in with Delino").tap();
  await screen.getByRole("link", "Acme Robotics Owner").tap();

  await screen.getByRole("link", "Requests", { exact: true }).tap();
  await expect(screen.getByRole("table", "Requests")).toBeVisible();
  await screen.getByRole("link", "Runners", { exact: true }).tap();
  await expect(screen.getByRole("table", "Runners")).toBeVisible();
  await screen.getByRole("link", "Dev sessions").tap();
  const sessions = screen.getByRole("table", "Dev sessions");
  await expect(
    sessions.getByRole("row").filter({ hasText: "msvc build" }),
  ).toBeVisible();

  await screen.getByRole("link", "Settings").tap();
  await screen.getByRole("combobox", "New owner").tap();
  await screen
    .getByRole("option", "Ada Park (mock-user-ada)", { exact: true })
    .tap();
  await screen.getByRole("button", "Transfer", { exact: true }).tap();
  await screen
    .getByRole("alertdialog", "Make Ada Park (mock-user-ada) the owner?")
    .getByRole("button", "Transfer ownership")
    .tap();
  await expect(screen.getByRole("heading", "Transfer ownership")).toBeHidden();
  await waitForDialogExit(browser);

  await screen.getByRole("link", "Members").tap();
  await screen.getByRole("button", "Leave organization").tap();
  const dialog = screen.getByRole("alertdialog", "Leave this organization?");
  await dialog.getByRole("button", "Leave organization").tap();
  await expect
    .poll(() =>
      browser.evaluate(() => window.sandrunLeaveWorkLists!.state.leavePending),
    )
    .toBe(true);
  return { dialog };
}

/** Rejoins Acme through the invitation form of the Organizations page. */
async function rejoin({
  browser,
  screen,
}: {
  browser: Browser;
  screen: Screen;
}) {
  await expect(screen.getByRole("link", /Acme Robotics/)).toBeHidden();
  await screen
    .getByLabel("Invitation link or secret")
    .fill(MEMBERSHIP_INVITATION_SECRET);
  await screen.getByRole("button", "Continue").tap();
  await screen.getByRole("button", "Join organization").tap();
  await expect(browser).toHaveURL(ACME_PATH);
}

describe("work lists after leaving an organization", () => {
  test("refetches the work lists after a leave that succeeds on another organization", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog } = await openLeave({ app, browser, screen });
    const before = await acmeReads(browser);

    // Dismiss the confirmation and move to another organization while the
    // leave request is pending.
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("combobox", "Organization").tap();
    await screen.getByRole("option", "Northwind Labs").tap();
    await expect(browser).toHaveURL(
      /\/orgs\/0193b000-0000-7000-8000-000000000002/,
    );

    await browser.evaluate(() => {
      window.sandrunLeaveWorkLists!.finishLeave(false);
      return null;
    });
    // The response did not move the user away from the organization that
    // they opened in the meantime.
    await expect(browser).toHaveURL(
      /\/orgs\/0193b000-0000-7000-8000-000000000002/,
    );
    await screen.getByRole("link", "SandRun", { exact: true }).tap();
    await expect(browser).toHaveURL("/");
    await rejoin({ browser, screen });
    expect(await acmeReads(browser)).toEqual(before);

    await browser.evaluate(() => {
      window.sandrunLeaveWorkLists!.holdReads();
      return null;
    });
    const sessions = screen.getByRole("table", "Dev sessions");
    await screen.getByRole("link", "Dev sessions").tap();
    await expect(
      screen.getByRole("status", "Loading dev sessions"),
    ).toBeVisible();
    await expect(sessions).toHaveCount(0);
    await expect(screen.getByText("msvc build")).toHaveCount(0);
    await app.screenshot("dev-sessions-pending-after-leave");
    await screen.getByRole("link", "Runners", { exact: true }).tap();
    await expect(screen.getByRole("status", "Loading runners")).toBeVisible();
    await screen.getByRole("link", "Requests", { exact: true }).tap();
    await expect(screen.getByRole("status", "Loading requests")).toBeVisible();
    // Every list sends a new read for the rejoined membership.
    for (const method of WORK_LIST_METHODS) {
      await expect
        .poll(async () => (await acmeReads(browser))[method])
        .toBeGreaterThan(before[method]);
    }

    await browser.evaluate(() => {
      window.sandrunLeaveWorkLists!.finishReads();
      return null;
    });
    await screen.getByRole("link", "Dev sessions").tap();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    const canceled = screen
      .getByRole("table", "Dev sessions")
      .getByRole("row")
      .filter({ hasText: "msvc build" });
    await expect(canceled).toContainText("Canceled");
    await expect(canceled).toContainText("Member removed");
    await app.screenshot("dev-sessions-after-leave-on-another-organization");
  });

  test("refetches the work lists after an in-place leave", async ({
    app,
    browser,
    screen,
  }) => {
    await openLeave({ app, browser, screen });
    const before = await acmeReads(browser);

    await browser.evaluate(() => {
      window.sandrunLeaveWorkLists!.finishLeave(false);
      return null;
    });
    await expect(browser).toHaveURL("/");
    await waitForDialogExit(browser);
    await rejoin({ browser, screen });

    await browser.evaluate(() => {
      window.sandrunLeaveWorkLists!.holdReads();
      return null;
    });
    await screen.getByRole("link", "Dev sessions").tap();
    await expect(
      screen.getByRole("status", "Loading dev sessions"),
    ).toBeVisible();
    await expect(screen.getByText("msvc build")).toHaveCount(0);
    await expect
      .poll(async () => (await acmeReads(browser)).ListDevSessions)
      .toBeGreaterThan(before.ListDevSessions);
    await browser.evaluate(() => {
      window.sandrunLeaveWorkLists!.finishReads();
      return null;
    });
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    const canceled = screen
      .getByRole("table", "Dev sessions")
      .getByRole("row")
      .filter({ hasText: "msvc build" });
    await expect(canceled).toContainText("Canceled");
    await expect(canceled).toContainText("Member removed");
    await app.screenshot("dev-sessions-after-in-place-leave");
  });

  test("keeps the cached work lists after a leave that fails", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog } = await openLeave({ app, browser, screen });
    const before = await acmeReads(browser);

    await browser.evaluate(() => {
      window.sandrunLeaveWorkLists!.finishLeave(true);
      return null;
    });
    await expect(dialog.getByRole("alert")).toBeVisible();
    await app.screenshot("leave-failed-keeps-work-lists");
    await dialog.getByRole("button", "Cancel", { exact: true }).tap();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Dev sessions").tap();
    await expect(
      screen
        .getByRole("table", "Dev sessions")
        .getByRole("row")
        .filter({ hasText: "msvc build" }),
    ).toBeVisible();
    await screen.getByRole("link", "Runners", { exact: true }).tap();
    await expect(screen.getByRole("table", "Runners")).toBeVisible();
    await screen.getByRole("link", "Requests", { exact: true }).tap();
    await expect(screen.getByRole("table", "Requests")).toBeVisible();
    expect(await acmeReads(browser)).toEqual(before);
  });
});

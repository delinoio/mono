// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect, type TestFixtures } from "e2e";
import { ownsandDevicesUrl } from "../src/config.ts";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { waitForDialogExit } from "./dialog-exit.ts";

type BrowserFixtures = WebFixtures & Pick<TestFixtures, "screen">;

async function openFixture(
  { app, screen }: Pick<BrowserFixtures, "app" | "screen">,
  page: string,
) {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
  await app.open(`/cached-list-actions-fixture.html?page=${page}`);
}

const request = {
  page: "requests",
  label: "request cancellation",
  rowRole: "row",
  row: "acme-robotics/firmware · test (ubuntu)",
  opener: "Cancel",
  role: "alertdialog",
  title: "Cancel this request?",
  confirm: "Cancel request",
  mutation: "CancelRequest",
} as const;

const actions = [
  request,
  {
    page: "dev-sessions",
    label: "dev session deletion",
    rowRole: "row",
    row: "msvc build",
    opener: "Delete",
    role: "alertdialog",
    title: "Delete this dev session?",
    confirm: "Delete dev session",
    mutation: "DeleteDevSession",
  },
  {
    page: "integrations",
    label: "GitHub unlink",
    rowRole: "listitem",
    row: "acme-robotics · Active",
    opener: "Unlink",
    role: "alertdialog",
    title: "Unlink acme-robotics?",
    confirm: "Unlink",
    mutation: "UnlinkGitHubInstallation",
  },
  {
    page: "integrations",
    label: "GitHub runner group change",
    rowRole: "listitem",
    row: "acme-robotics · Active",
    opener: "Change runner group",
    role: "dialog",
    title: "Change the runner group",
    confirm: "Save",
    mutation: "UpdateGitHubInstallation",
  },
  {
    page: "profiles",
    label: "profile edit",
    rowRole: "listitem",
    row: "linux-build",
    opener: "Edit",
    role: "dialog",
    title: "Edit linux-build",
    confirm: "Save changes",
    mutation: "UpdateRunnerProfile",
  },
  {
    page: "profiles",
    label: "profile deletion",
    rowRole: "listitem",
    row: "linux-build",
    opener: "Delete",
    role: "alertdialog",
    title: "Delete linux-build?",
    confirm: "Delete profile",
    mutation: "DeleteRunnerProfile",
  },
] as const;

function actionLocators(
  screen: BrowserFixtures["screen"],
  action: (typeof actions)[number],
) {
  const row = screen.getByRole(action.rowRole).filter({ hasText: action.row });
  const opener = row.getByRole("button", action.opener, { exact: true });
  const dialog = screen.getByRole(action.role, action.title);
  const confirm = dialog.getByRole("button", action.confirm, { exact: true });
  return { opener, dialog, confirm };
}

describe("cached list actions", () => {
  test("restores the device link only after a successful refresh", async ({
    app,
    browser,
    screen,
  }) => {
    await openFixture({ app, screen }, "overview");
    const pool = screen.getByRole("region", "Device pool");
    const link = pool.getByRole("link", "Manage devices in OwnSand");
    await expect(link).toHaveAttribute(
      "href",
      ownsandDevicesUrl(MOCK_IDS.ownsandAcme),
    );

    await browser.evaluate(
      (code) => window.sandrunCachedListActions.refresh(code),
      Code.Internal,
    );
    await expect(pool.getByRole("alert")).toContainText(
      "The last refresh failed",
    );
    await expect(link).toHaveAttribute(
      "href",
      ownsandDevicesUrl(MOCK_IDS.ownsandAcme),
    );
    await app.screenshot("cached-device-link-transient");

    await browser.evaluate(
      (code) => window.sandrunCachedListActions.refresh(code),
      Code.PermissionDenied,
    );
    await expect(pool.getByRole("alert")).toContainText(
      "Could not load the OwnSand link.",
    );
    await expect(link).toHaveCount(0);
    await app.screenshot("cached-device-link-terminal");

    await browser.evaluate((id) => {
      window.sandrunCachedListActions.recover(id);
      return null;
    }, MOCK_IDS.ownsandNorthwind);
    await pool.getByRole("button", "Try again").tap();
    await expect(link).toHaveAttribute(
      "href",
      ownsandDevicesUrl(MOCK_IDS.ownsandNorthwind),
    );
    await app.screenshot("cached-device-link-recovered");
  });

  for (const action of actions) {
    test(`retires ${action.label} on terminal failure and preserves it on a transient failure`, async ({
      app,
      browser,
      screen,
    }) => {
      await openFixture({ app, screen }, action.page);
      const { opener, dialog, confirm } = actionLocators(screen, action);
      await opener.tap();
      const name = dialog.getByLabel("Name", { exact: true });
      const draft = "linux-build-updated";
      if (action.opener === "Edit") await name.fill(draft);
      const runnerGroup = dialog.getByRole("combobox", "Runner group");
      const customGroup = "sandrun-private · selected";
      if (action.opener === "Change runner group") {
        await runnerGroup.tap();
        await screen.getByRole("option", customGroup).tap();
      }
      await expect(confirm).toBeEnabled();

      await browser.evaluate(
        (code) => window.sandrunCachedListActions.refresh(code),
        Code.Internal,
      );
      await expect(screen.getByText(/The last refresh failed/)).toBeVisible();
      await expect(confirm).toBeEnabled();
      if (action.opener === "Edit") await expect(name).toHaveValue(draft);
      if (action.opener === "Change runner group") {
        await expect(runnerGroup).toHaveText(customGroup);
      }
      await app.screenshot(`cached-${action.mutation}-transient`);

      const attempted = await browser.evaluate(
        ([code, label]: [Code, string]) =>
          window.sandrunCachedListActions.refresh(code, label),
        [Code.PermissionDenied, action.confirm],
      );
      expect(attempted).toBe(true);
      await expect(dialog).toHaveCount(0);
      const recovery = screen.getByRole("alert").filter({
        hasText: "You do not have permission to do this.",
      });
      const retry = recovery.getByRole("button", "Try again");
      await expect(retry).toBeEnabled();
      await expect(opener).toHaveCount(0);
      const mutations = () =>
        browser.evaluate(() => window.sandrunCachedListActions.mutations);
      expect(await mutations()).toEqual([]);
      await waitForDialogExit(browser);
      await app.screenshot(`cached-${action.mutation}-terminal`);

      await browser.evaluate(() => {
        window.sandrunCachedListActions.recover();
        return null;
      });
      await retry.tap();
      await expect(opener).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await opener.tap();
      if (action.opener === "Edit") {
        await expect(name).toHaveValue("linux-build");
        await name.fill(draft);
      }
      if (action.opener === "Change runner group") {
        await expect(runnerGroup).toHaveText("Default (default) · all");
        await runnerGroup.tap();
        await screen.getByRole("option", customGroup).tap();
      }
      await browser.evaluate(
        (code) => window.sandrunCachedListActions.refresh(code),
        Code.Internal,
      );
      await expect(screen.getByText(/The last refresh failed/)).toBeVisible();
      await confirm.tap();
      await expect.poll(mutations).toEqual([action.mutation]);
    });
  }

  test("retires request cancellation when the work cache resets", async ({
    app,
    browser,
    screen,
  }) => {
    await openFixture({ app, screen }, request.page);
    const { opener, dialog } = actionLocators(screen, request);
    await opener.tap();
    await expect(dialog).toBeVisible();
    await browser.evaluate(() => {
      window.sandrunCachedListActions.resetRequests();
      return null;
    });
    await expect(dialog).toHaveCount(0);
    await expect(opener).toHaveCount(0);
    await expect(screen.getByRole("status", "Loading requests")).toBeVisible();
    await waitForDialogExit(browser);
    await app.screenshot("cached-request-cancellation-reset");

    await browser.evaluate(() => {
      window.sandrunCachedListActions.finishReset();
      return null;
    });
    await expect(opener).toBeVisible();
    await expect(dialog).toHaveCount(0);
    expect(
      await browser.evaluate(() => window.sandrunCachedListActions.mutations),
    ).toEqual([]);
  });

  test("requires a new confirmation when the request returns to the queue", async ({
    app,
    browser,
    screen,
  }) => {
    await openFixture({ app, screen }, request.page);
    const { opener, dialog, confirm } = actionLocators(screen, request);
    await opener.tap();
    await expect(dialog).toBeVisible();

    await browser.evaluate(async () => {
      await window.sandrunCachedListActions.advanceRequestAttempt();
      return null;
    });
    await expect(dialog).toHaveCount(0);
    await waitForDialogExit(browser);
    const mutations = () =>
      browser.evaluate(() => window.sandrunCachedListActions.mutations);
    expect(await mutations()).toEqual([]);
    await opener.tap();
    await confirm.tap();
    await expect.poll(mutations).toEqual([request.mutation]);
  });
});

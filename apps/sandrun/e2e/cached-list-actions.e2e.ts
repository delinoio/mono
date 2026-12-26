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
  holdList = false,
) {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
  const params = new URLSearchParams({ page });
  if (holdList) params.set("hold-list", "");
  await app.open(`/cached-list-actions-fixture.html?${params}`);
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

const permissionDenied = {
  code: Code.PermissionDenied,
  message: "You do not have permission to do this.",
} as const;
const terminalFailures = [
  permissionDenied,
  {
    code: Code.Unauthenticated,
    message: "Your session ended. Sign in again.",
  },
  {
    code: Code.NotFound,
    message: "This item was not found, or you no longer have access to it.",
  },
] as const;

const actions = [
  request,
  {
    page: "runners",
    label: "runner deletion",
    rowRole: "row",
    row: "0193b000…00f2",
    opener: "Delete",
    role: "alertdialog",
    title: "Delete this runner?",
    confirm: "Delete runner",
    mutation: "DeleteRunner",
    terminalFailures,
  },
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
    terminalFailures,
  },
  {
    page: "agent-integrations",
    label: "agent integration edit",
    rowRole: "listitem",
    row: "claude-team · Claude Code",
    opener: "Edit",
    role: "dialog",
    title: "Edit claude-team",
    confirm: "Save changes",
    mutation: "UpdateAgentIntegration",
    originalName: "claude-team",
    terminalFailures,
  },
  {
    page: "agent-integrations",
    label: "agent integration deletion",
    rowRole: "listitem",
    row: "claude-team · Claude Code",
    opener: "Delete",
    role: "alertdialog",
    title: "Delete claude-team?",
    confirm: "Delete integration",
    mutation: "DeleteAgentIntegration",
    terminalFailures,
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
    originalName: "linux-build",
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

  const scenarios = actions.flatMap((action) =>
    ("terminalFailures" in action
      ? action.terminalFailures
      : [permissionDenied]
    ).map((failure) => ({ action, failure })),
  );
  for (const { action, failure } of scenarios) {
    const codeName = Code[failure.code];
    test(`retires ${action.label} on ${codeName} and preserves it on a transient failure`, async ({
      app,
      browser,
      screen,
    }) => {
      await openFixture({ app, screen }, action.page);
      const { opener, dialog, confirm } = actionLocators(screen, action);
      await opener.tap();
      const name = dialog.getByLabel("Name", { exact: true });
      const originalName =
        "originalName" in action ? action.originalName : undefined;
      const draft = `${originalName}-updated`;
      if (originalName !== undefined) await name.fill(draft);
      const runnerGroup = dialog.getByRole("combobox", "Runner group");
      const customGroup = "sandrun-private · selected";
      if (action.opener === "Change runner group") {
        await runnerGroup.tap();
        await screen.getByRole("option", customGroup).tap();
      }
      await expect(confirm).toBeEnabled();

      const transientCode =
        "terminalFailures" in action && failure.code === Code.PermissionDenied
          ? Code.Unavailable
          : Code.Internal;
      await browser.evaluate(
        (code) => window.sandrunCachedListActions.refresh(code),
        transientCode,
      );
      await expect(screen.getByText(/The last refresh failed/)).toBeVisible();
      await expect(confirm).toBeEnabled();
      if (originalName !== undefined) await expect(name).toHaveValue(draft);
      if (action.opener === "Change runner group") {
        await expect(runnerGroup).toHaveText(customGroup);
      }
      await app.screenshot(`cached-${action.mutation}-before-${codeName}`);

      const attempted = await browser.evaluate(
        ([code, label]: [Code, string]) =>
          window.sandrunCachedListActions.refresh(code, label),
        [failure.code, action.confirm],
      );
      expect(attempted).toBe(true);
      await expect(dialog).toHaveCount(0);
      const recovery = screen.getByRole("alert").filter({
        hasText: failure.message,
      });
      await expect(recovery).toBeVisible();
      const recoveryAction =
        failure.code === Code.Unauthenticated
          ? screen.getByRole("button", "Sign in with Delino")
          : recovery.getByRole("button", "Try again");
      await expect(recoveryAction).toBeEnabled();
      await expect(opener).toHaveCount(0);
      const mutations = () =>
        browser.evaluate(() => window.sandrunCachedListActions.mutations);
      expect(await mutations()).toEqual([]);
      await waitForDialogExit(browser);
      await app.screenshot(`cached-${action.mutation}-${codeName}`);

      await browser.evaluate(() => {
        window.sandrunCachedListActions.recover();
        return null;
      });
      if (failure.code === Code.Unauthenticated) {
        // Simulate a successful list refresh after the session recovers.
        await browser.evaluate(() => window.sandrunCachedListActions.refresh());
      } else {
        await recoveryAction.tap();
      }
      await expect(opener).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await opener.tap();
      if (originalName !== undefined) {
        await expect(name).toHaveValue(originalName);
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

  const staleIntegrationActions = actions.filter(
    (action) =>
      action.page === "agent-integrations" &&
      (action.opener === "Edit" || action.opener === "Delete"),
  );
  for (const action of staleIntegrationActions) {
    test(`closes ${action.label} when a complete refresh omits the integration and keeps it on a partial page`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
      await app.open(
        "/cached-list-actions-fixture.html?page=agent-integrations&paged",
      );
      const { opener, dialog, confirm } = actionLocators(screen, action);
      const mutations = () =>
        browser.evaluate(() => window.sandrunCachedListActions.mutations);
      const name = dialog.getByLabel("Name", { exact: true });
      async function openAndDraft() {
        await opener.tap();
        if (action.opener === "Edit") await name.fill("claude-team-updated");
        await expect(confirm).toBeEnabled();
      }

      // Control: a partial first page never proves that the integration is gone.
      await openAndDraft();
      await browser.evaluate(() => {
        window.sandrunCachedListActions.cachePartialAgentIntegrations();
        return null;
      });
      await expect(opener).toHaveCount(0);
      await expect(dialog).toBeVisible();
      await expect(confirm).toBeEnabled();
      await app.screenshot(`stale-${action.mutation}-partial-page`);
      await browser.evaluate(() => {
        window.sandrunCachedListActions.releaseAgentIntegrationContinuation();
        return null;
      });
      await expect(opener).toBeVisible();
      await expect(dialog).toBeVisible();

      // A complete refresh that omits the record closes the dialog.
      await browser.evaluate(
        (id) => window.sandrunCachedListActions.omitAgentIntegration(id),
        MOCK_IDS.claudeIntegration,
      );
      await expect(dialog).toHaveCount(0);
      await expect(opener).toHaveCount(0);
      await expect(
        screen.getByRole("listitem").filter({ hasText: "codex-prod" }),
      ).toBeVisible();
      expect(await mutations()).toEqual([]);
      await waitForDialogExit(browser);
      await app.screenshot(`stale-${action.mutation}-complete-refresh`);
    });
  }

  test("opens the agent integration creation form while the list loads", async ({
    app,
    browser,
    screen,
  }) => {
    await openFixture({ app, screen }, "agent-integrations", true);
    await expect(
      screen.getByRole("status", "Loading agent integrations"),
    ).toBeVisible();
    await screen.getByRole("button", "Create agent integration").tap();
    const dialog = screen.getByRole("dialog", "Create an agent integration");
    const name = dialog.getByLabel("Name", { exact: true });
    await name.fill("new integration draft");
    await app.screenshot("agent-creation-during-initial-load");

    await browser.evaluate(() => {
      window.sandrunCachedListActions.releaseList();
      return null;
    });
    await expect(
      screen.getByText("claude-team · Claude Code", { exact: true }),
    ).toBeVisible();
    await expect(name).toHaveValue("new integration draft");
  });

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
      window.sandrunCachedListActions.releaseList();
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
    expect(
      await browser.evaluate(
        () => window.sandrunCachedListActions.cancelAttempts,
      ),
    ).toEqual([1]);
    await expect
      .poll(() =>
        browser.evaluate(() =>
          window.sandrunCachedListActions.queuedRequestCanceled(),
        ),
      )
      .toBe(true);
    await expect(opener).toHaveCount(0);
  });
});

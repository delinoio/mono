// SPDX-License-Identifier: Apache-2.0

import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { mountModule, useModuleFixture } from "../mock/module.ts";
import { expect, type TestFixtures } from "e2e";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  INTEGRATION_PERMISSION_FIXTURE,
  integrationOpenings,
} from "../../products/sandrun/e2e/integration-permission-fixture.ts";
import { GITHUB_UNLINK_FRESHNESS_FIXTURE } from "../../products/sandrun/e2e/github-unlink-fixture.ts";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";

import { ACME, GLOBEX } from "./seed-data.ts";

describe("integrations", () => {
  describe("manual integration permissions and linking", () => {
    useModuleFixture("sandrun");
    for (const opening of integrationOpenings) {
      test(`closes ${opening.title} when the organization role becomes member`, async ({
        app,
        browser,
        screen,
      }) => {
        await app.open("/");
        await screen.getByRole("button", "Sign in with Delino").tap();
        await expect(
          screen.getByRole("link", "Acme Robotics Owner"),
        ).toBeVisible();
        await browser.evaluate(
          ({ key, mode }) => {
            sessionStorage.setItem(key, mode);
            return null;
          },
          {
            key: INTEGRATION_PERMISSION_FIXTURE,
            mode: opening.opener === "Link OwnSand" ? "unlinked" : "linked",
          },
        );
        const path = `/orgs/${ACME}/integrations`;
        await app.open(path);

        const scope = opening.row
          ? screen.getByRole("listitem").filter({ hasText: opening.row })
          : screen;
        const opener = scope.getByRole("button", opening.opener);
        const dialog = screen.getByRole(opening.role, opening.title);
        await opener.tap();
        await expect(dialog).toBeVisible();
        if (opening.draftField) {
          await dialog
            .getByLabel(opening.draftField, { exact: true })
            .fill("unsent-draft");
        }
        if (opening.credential) {
          await dialog
            .getByLabel(opening.credential, { exact: true })
            .fill("synthetic-unsent-key");
        }
        if (opening.opener === "Change runner group for acme-robotics") {
          await expect(
            dialog.getByRole("combobox", "Runner group"),
          ).toBeVisible();
        }

        const refreshRole = async (role: Role) => {
          const readCount = await browser.evaluate((next) => {
            const fixture = window.sandrunIntegrationPermissionFixture!;
            const count = fixture.organizationReads.length;
            fixture.setRole(next);
            // Make the cached role stale and exercise React Query's tab-focus refresh.
            const now = Date.now;
            Date.now = () => now() + 10_001;
            Object.defineProperty(document, "visibilityState", {
              configurable: true,
              value: "hidden",
            });
            window.dispatchEvent(new Event("visibilitychange"));
            Reflect.deleteProperty(document, "visibilityState");
            window.dispatchEvent(new Event("visibilitychange"));
            return count;
          }, role);
          await expect
            .poll(() =>
              browser.evaluate(
                (previous) =>
                  window.sandrunIntegrationPermissionFixture!.organizationReads.slice(
                    previous,
                  ),
                readCount,
              ),
            )
            .toEqual([role]);
        };

        if (opening.opener === "Replace API key") {
          await refreshRole(Role.ADMIN);
          await expect(dialog).toBeVisible();
          await app.screenshot("integration-admin-refresh-retains-draft");
        }

        await refreshRole(Role.MEMBER);
        await expect(dialog).toBeHidden();
        await expect(opener).toBeHidden();
        await expect(browser).toHaveURL(path);
        await expect(
          screen.getByRole("heading", "Integrations", { level: 1 }),
        ).toBeVisible();
        await expect(screen.getByText("acme-robotics · Active")).toBeVisible();
        await app.screenshot(`integration-member-${opening.mutation}`);

        await refreshRole(Role.ADMIN);
        await expect(opener).toBeVisible();
        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        await opener.tap();
        await expect(dialog).toBeVisible();
        if (opening.draftField) {
          await expect(
            dialog.getByLabel(opening.draftField, { exact: true }),
          ).toHaveValue("");
        }
        if (opening.opener === "Replace API key") {
          await app.screenshot("integration-admin-reopen-empty");
        }
        expect(
          await browser.evaluate(
            () => window.sandrunIntegrationPermissionFixture!.mutations,
          ),
        ).toEqual([]);
      });
    }

    test("removes and audits the OwnSand link only after confirmation", async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/integrations`);

      const dialog = screen.getByRole(
        "alertdialog",
        "Remove the OwnSand link?",
      );
      const remove = screen.getByRole("button", "Remove link", { exact: true });
      await remove.tap();
      await expect(dialog).toBeVisible();
      // The warning names every request state that removal ends, including
      // requests without a runner, before the operator confirms.
      await expect(dialog).toContainText(
        "Removing the link ends every queued, starting and running request of this organization, including requests without a runner.",
      );
      await expect(dialog).toContainText(
        "SandRun also stops starting runners, deletes every runner of this organization and deletes the stored API key.",
      );
      await browser.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);

      await remove.tap();
      await dialog.getByRole("button", "Remove link").tap();
      await expect(dialog).toBeHidden();
      await expect(screen.getByText("OwnSand is not linked")).toBeVisible();
      await waitForDialogExit(browser);

      await screen.getByRole("link", "Audit events", { exact: true }).tap();
      const audit = screen.getByRole("table", "Audit events");
      const removals = audit.getByRole("row").filter({
        has: screen.getByRole("cell", "OwnSand link removed"),
      });
      await expect(removals).toHaveCount(1);
      await expect(
        removals.filter({
          has: browser.locator(
            `code[aria-label$="${MOCK_IDS.ownsandAcmeLink}"]`,
          ),
        }),
      ).toBeVisible();
      await app.screenshot("ownsand-link-removal-audit");
    });

    test("links OwnSand and shows only when the key was set", async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${GLOBEX}/integrations`);
      await screen.getByRole("button", "Link OwnSand").tap();

      await expect(screen.getByLabel("OwnSand organization ID")).toBeFocused();
      await browser.keyboard.type("0193a000-0000-7000-8000-00000000aaaa");
      await screen.getByLabel("OwnSand API key").tap();
      await browser.keyboard.type("osk_e2e_secret");
      await screen.getByRole("button", "Link").tap();

      await expect(screen.getByText("Set at", { exact: false })).toBeVisible();
      await expect(screen.getByText("osk_e2e_secret")).toBeHidden();
    });

    test("replaces the API key for the linked OwnSand organization", async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await app.open(`/orgs/${ACME}/integrations`);

      await screen.getByRole("button", "Replace API key").tap();
      const dialog = screen.getByRole("dialog", "Replace the API key");
      await expect(dialog.getByLabel("OwnSand API key")).toBeFocused();
      await browser.keyboard.type("osk_e2e_replacement");
      await dialog.getByRole("button", "Replace key").tap();

      await expect(dialog).toBeHidden();
      await expect(
        screen.getByText("0193a000-0000-7000-8000-000000000001"),
      ).toBeVisible();
    });

    test("moves the running GitHub job into request history after removing the OwnSand link", async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}`);
      await expect(
        screen.getByText("1 request is starting or running."),
      ).toBeVisible();

      await screen.getByRole("link", "Integrations", { exact: true }).tap();
      await screen.getByRole("button", "Remove link").tap();
      const confirm = screen.getByRole(
        "alertdialog",
        "Remove the OwnSand link?",
      );
      await confirm.getByRole("button", "Remove link").tap();
      await expect(screen.getByRole("button", "Link OwnSand")).toBeVisible();
      await waitForDialogExit(browser);

      await screen.getByRole("link", "Requests", { exact: true }).tap();
      await expect(screen.getByText("No requests match")).toBeVisible();
      await screen.getByRole("checkbox", "Show ended requests").tap();
      const job = screen
        .getByRole("row")
        .filter({ hasText: "acme-robotics/firmware · build (ubuntu)" });
      await expect(job.getByRole("cell", "Failed")).toBeVisible();
      await expect(job.getByRole("cell", "Integration removed")).toBeVisible();
    });
  });

  test("refreshes cached requests and runners after unlinking their GitHub installation", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    // Keep the warmed work lists fresh even on slow runs. The flag is read when
    // the mock query client is created, so it must be set before the organization
    // route opens a new document.
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, GITHUB_UNLINK_FRESHNESS_FIXTURE);
    await app.open("/orgs/acme/sandrun");
    const queue = screen.getByRole("table", "Waiting requests");
    const active = screen.getByText("1 request is starting or running.");
    await expect(active).toBeVisible();
    await expect(queue).toContainText("GitHub job");

    const requestsLink = screen.getByRole("link", "Requests", { exact: true });
    const runnersLink = screen.getByRole("link", "Runners", { exact: true });
    const requests = screen.getByRole("table", "Requests");
    const running = requests.getByRole("row").filter({
      hasText: "acme-robotics/firmware · build (ubuntu)",
    });
    const queued = requests.getByRole("row").filter({
      hasText: "acme-robotics/firmware · test (ubuntu)",
    });
    const cancel = queued.getByRole(
      "button",
      "Cancel request " + MOCK_IDS.queuedJob,
      {
        exact: true,
      },
    );
    const requestHistory = screen.getByRole("checkbox", "Show ended requests");
    const runners = screen.getByRole("table", "Runners");
    const warm = runners.getByRole("row").filter({ hasText: "0193b000…00f2" });
    const remove = warm.getByRole(
      "button",
      "Delete runner " + MOCK_IDS.warmRunner,
      {
        exact: true,
      },
    );
    const runnerHistory = screen.getByRole("checkbox", "Show ended runners");

    await requestsLink.tap();
    await expect(running.getByRole("cell", "Running")).toBeVisible();
    await expect(cancel).toBeVisible();
    await requestHistory.tap();
    await expect(cancel).toBeVisible();

    await runnersLink.tap();
    await expect(remove).toBeVisible();
    await runnerHistory.tap();
    await expect(warm.getByRole("cell", "Warm", { exact: true })).toBeVisible();
    await expect(remove).toBeVisible();

    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    const installation = screen
      .getByRole("list", "GitHub installations")
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics · Active" });
    await installation.getByRole("button", "Unlink").tap();
    const confirm = screen.getByRole("alertdialog", "Unlink acme-robotics?");
    await expect(confirm).toBeVisible();
    await app.screenshot("github-unlink-confirmation");
    await expect(
      confirm.getByText(
        "It also ends this installation's starting and running requests and stops tracking them. Jobs on busy runners can still finish in GitHub.",
        { exact: false },
      ),
    ).toBeVisible();
    await confirm.getByRole("button", "Unlink").tap();
    await expect(installation).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Overview", { exact: true }).tap();
    await expect(queue).toContainText("Dev session");
    await expect(queue).not.toContainText("GitHub job");
    await expect(active).toBeHidden();

    await requestsLink.tap();
    await expect(requests).toContainText("windows-dev");
    await expect(running).toBeHidden();
    await expect(queued).toBeHidden();
    await requestHistory.tap();
    await expect(
      running.getByRole("cell", "Ended", { exact: true }),
    ).toBeVisible();
    await expect(queued.getByRole("cell", "Canceled")).toBeVisible();
    for (const row of [running, queued])
      await expect(row.getByRole("cell", "Integration removed")).toBeVisible();
    await expect(cancel).toBeHidden();
    await app.screenshot("github-unlink-request-history");

    await runnersLink.tap();
    const busy = runners.getByRole("row").filter({ hasText: "0193b000…00f1" });
    await expect(busy.getByRole("cell", "Busy", { exact: true })).toBeVisible();
    await expect(warm).toBeHidden();
    await runnerHistory.tap();
    await expect(
      warm.getByRole("cell", "Deleted", { exact: true }),
    ).toBeVisible();
    await expect(warm.getByRole("cell", "Clean up")).toBeVisible();
    await expect(remove).toBeHidden();
    await app.screenshot("github-unlink-runner-history");
  });

  describe("organization selection on GitHub return", () => {
    useModuleFixture("sandrun");
    test("the GitHub callback links the installation and removes code and state", async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(
        "/github/setup?installation_id=51000001&code=e2e_code&state=mock-state",
      );

      await expect(browser).toHaveURL("/github/setup");
      const setupHistoryLength = await browser.evaluate(
        () => window.history.length,
      );
      const picker = screen.getByRole("combobox", "SandRun organization");
      const submit = screen.getByRole("button", "Link installation");
      await expect(submit).toBeDisabled();
      await browser.evaluate(() => {
        const form = document.querySelector("main form");
        if (!(form instanceof HTMLFormElement)) {
          throw new Error("Expected the GitHub setup form");
        }
        form.requestSubmit();
        return null;
      });
      await expect(picker).toBeVisible();
      await expect(browser).toHaveURL("/github/setup");

      await picker.tap();
      await screen.getByRole("option", "Globex (admin)").tap();
      await expect(submit).toBeEnabled();
      await submit.tap();

      await expect(browser).toHaveURL(`/orgs/${GLOBEX}/integrations`);
      expect(await browser.evaluate(() => window.history.length)).toBe(
        setupHistoryLength,
      );
      await expect(
        screen.getByText("github-org-51000001", { exact: false }),
      ).toBeVisible();
    });

    test("the GitHub callback recovers from a wrong SandRun organization choice", async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${GLOBEX}/integrations`);
      await browser.evaluate(() => {
        // Return to the same mock API instance that issues the callback state.
        window.navigation.addEventListener(
          "navigate",
          (event) => {
            const destination = new URL(event.destination.url);
            if (destination.origin !== "https://github.com") return;
            event.preventDefault();
            const state = destination.searchParams.get("state");
            if (!state) throw new Error("Expected issued state");
            const query = new URLSearchParams({
              installation_id: "51000001",
              code: "fixture-code",
              state,
            });
            setTimeout(() => {
              window.history.pushState(null, "", `/github/setup?${query}`);
              window.dispatchEvent(new PopStateEvent("popstate"));
            }, 0);
          },
          { once: true },
        );
        return null;
      });
      await screen.getByRole("button", "Connect GitHub").tap();
      await expect(browser).toHaveURL("/github/setup");
      const historyLength = await browser.evaluate(() => window.history.length);
      const picker = screen.getByRole("combobox", "SandRun organization");
      const submit = screen.getByRole("button", "Link installation");
      await picker.tap();
      await screen.getByRole("option", "Acme Robotics (owner)").tap();
      await submit.tap();

      await expect(screen.getByRole("main").getByRole("alert")).toContainText(
        "Choose the SandRun organization where you started the GitHub installation.",
      );
      await expect(browser).toHaveURL("/github/setup");
      await expect(picker).toBeVisible();
      await expect(submit).toBeDisabled();
      await expect(picker).toBeFocused();
      await app.screenshot("github-organization-mismatch-recovery");

      await picker.tap();
      await screen.getByRole("option", "Globex (admin)").tap();
      await submit.tap();
      await expect(browser).toHaveURL(`/orgs/${GLOBEX}/integrations`);
      await expect(
        screen.getByText("github-org-51000001", { exact: false }),
      ).toBeVisible();
      expect(await browser.evaluate(() => window.history.length)).toBe(
        historyLength,
      );
      await app.screenshot("github-organization-recovery-success");
    });

    test("the GitHub callback rejects an installation linked to another organization", async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${GLOBEX}/integrations`);
      await browser.evaluate(() => {
        // Keep the transport that issued the state when GitHub returns.
        window.navigation.addEventListener(
          "navigate",
          (event) => {
            const destination = new URL(event.destination.url);
            if (destination.origin !== "https://github.com") return;
            event.preventDefault();
            const state = destination.searchParams.get("state");
            if (!state) throw new Error("Expected an issued state");
            const query = new URLSearchParams({
              installation_id: "41000001",
              code: "fixture-code",
              state,
            });
            setTimeout(() => {
              window.history.pushState(null, "", `/github/setup?${query}`);
              window.dispatchEvent(new PopStateEvent("popstate"));
            }, 0);
          },
          { once: true },
        );
        return null;
      });
      await screen.getByRole("button", "Connect GitHub").tap();
      await screen.getByRole("combobox", "SandRun organization").tap();
      await screen.getByRole("option", "Globex (admin)").tap();
      await screen.getByRole("button", "Link installation").tap();

      await expect(screen.getByRole("main").getByRole("alert")).toContainText(
        "the installation is already linked",
      );
      await expect(browser).toHaveURL("/github/setup");
      await screen.getByRole("link", "Go to your organizations").tap();
      await screen.getByRole("link", "Globex Admin").tap();
      await screen.getByRole("link", "Integrations", { exact: true }).tap();
      await expect(
        screen.getByText("No GitHub organization is connected"),
      ).toBeVisible();
      await screen.getByRole("link", "Audit events").tap();
      await expect(screen.getByText("No audit events")).toBeVisible();

      await screen.getByRole("link", "SandRun").tap();
      await screen.getByRole("link", "Acme Robotics Owner").tap();
      await screen.getByRole("link", "Integrations", { exact: true }).tap();
      await expect(
        screen
          .getByRole("list", "GitHub installations")
          .getByText("acme-robotics · Active"),
      ).toBeVisible();
    });

    test("the GitHub callback rejects an installation ID above the signed int64 limit", async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(
        "/github/setup?installation_id=9223372036854775808&code=e2e_code&state=mock-state",
      );

      await expect(screen.getByRole("main").getByRole("alert")).toContainText(
        "The address has no GitHub installation details.",
      );
      await expect(browser).toHaveURL("/github/setup");
      await expect(
        screen.getByRole("combobox", "SandRun organization"),
      ).toBeHidden();
    });
  });

  test("an owner can change the runner group and unlink an installation on the next page", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/integrations");

    const list = screen.getByRole("list", "GitHub installations");
    const later = list
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics-201" });
    await expect(later).toBeHidden();
    await screen.getByRole("button", "Show more").tap();
    await expect(later).toBeVisible();
    await expect(list.getByText("acme-robotics · Active")).toBeVisible();
    await expect(screen.getByRole("button", "Show more")).toBeHidden();

    await later
      .getByRole("button", "Change runner group for acme-robotics-201")
      .tap();
    const runnerGroup = screen.getByRole(
      "dialog",
      "Change the runner group for acme-robotics-201",
    );
    await runnerGroup.getByRole("combobox", "Runner group").tap();
    await screen.getByRole("option", "sandrun-private · selected").tap();
    await runnerGroup.getByRole("button", "Save").tap();
    await expect(runnerGroup).toBeHidden();
    await waitForDialogExit(browser);
    await expect(later).toContainText("Runner group: sandrun-private");

    await later.getByRole("button", "Unlink").tap();
    const confirm = screen.getByRole(
      "alertdialog",
      "Unlink acme-robotics-201?",
    );
    await confirm.getByRole("button", "Unlink").tap();
    await expect(later).toBeHidden();
    await expect(list.getByText("acme-robotics · Active")).toBeVisible();
  });

  async function runnerGroupFocusFixture({
    app,
    browser,
    screen,
  }: Pick<WebFixtures, "app" | "browser"> & Pick<TestFixtures, "screen">) {
    await mountModule(browser, "sandrun");
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open("/runner-group-fixture.html");
    const trigger = screen
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics · Active" })
      .getByRole("button", "Change runner group for acme-robotics");
    const dialog = screen.getByRole(
      "dialog",
      "Change the runner group for acme-robotics",
    );
    await expect(trigger).toBeVisible();
    await browser.evaluate(() => {
      const fixture = window.sandrunRunnerGroupFixture;
      fixture.listHold = fixture.holdLists();
      Array.from(document.querySelectorAll("button"))
        .find((button) => button.textContent === "Change runner group")
        ?.focus();
      return null;
    });
    await expect(trigger).toBeFocused();
    await browser.keyboard.press("Enter");
    const cancel = dialog.getByRole("button", "Cancel");
    await expect(cancel).toBeFocused();
    await expect
      .poll(() =>
        browser.evaluate(() =>
          window.sandrunRunnerGroupFixture.listHold!.hasPendingRequest(),
        ),
      )
      .toBe(true);
    return {
      trigger,
      dialog,
      cancel,
      picker: dialog.getByRole("combobox", "Runner group"),
      async releaseList() {
        await browser.evaluate(async () => {
          await window.sandrunRunnerGroupFixture.listHold!.release();
          // Let the browser run any focus work queued as the requests settled.
          await new Promise<void>((resolve) => {
            requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
          });
          return null;
        });
      },
    };
  }

  test("focuses the runner group picker when the first response arrives and when reopened from cache", async ({
    app,
    browser,
    screen,
  }) => {
    const { trigger, dialog, cancel, picker, releaseList } =
      await runnerGroupFocusFixture({ app, browser, screen });
    await expect(picker).toBeHidden();

    await releaseList();
    await expect(picker).toBeFocused();
    await app.screenshot("runner-group-focus-after-load");
    await browser.keyboard.press("Tab");
    await expect(cancel).toBeFocused();
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(trigger).toBeFocused();
    await waitForDialogExit(browser);

    await browser.keyboard.press("Enter");
    await expect(picker).toBeFocused();
    await app.screenshot("runner-group-focus-from-cache");
  });

  test("keeps focus on Cancel through refreshes that update and remount the runner group picker", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, cancel, picker, releaseList } =
      await runnerGroupFocusFixture({ app, browser, screen });
    await releaseList();
    await expect(picker).toBeFocused();
    await browser.keyboard.press("Tab");
    await expect(cancel).toBeFocused();

    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.holdRefresh()("default-only");
      return null;
    });
    await expect(picker).toBeVisible();
    await expect(cancel).toBeFocused();

    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.holdRefresh()("permission-denied");
      return null;
    });
    await expect(dialog.getByRole("alert")).toBeVisible();
    await expect(picker).toBeHidden();
    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.holdRefresh()();
      return null;
    });
    await expect(picker).toBeVisible();
    await browser.evaluate(async () => {
      await new Promise<void>((resolve) => {
        requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
      });
      return null;
    });
    await expect(cancel).toBeFocused();
  });

  for (const closeWith of ["Escape", "Cancel"] as const) {
    test(`returns focus to the runner group trigger after ${closeWith} during loading`, async ({
      app,
      browser,
      screen,
    }) => {
      const { trigger, dialog, cancel, picker, releaseList } =
        await runnerGroupFocusFixture({ app, browser, screen });
      await expect(picker).toBeHidden();

      if (closeWith === "Escape") await browser.keyboard.press("Escape");
      else await cancel.tap();
      await expect(dialog).toBeHidden();
      await expect(trigger).toBeFocused();
      await waitForDialogExit(browser);
      await releaseList();
      await expect(dialog).toBeHidden();
      await expect(trigger).toBeFocused();
      await app.screenshot(
        `runner-group-focus-after-${closeWith.toLowerCase()}`,
      );
    });
  }

  for (const { result, name, nextGroup, nextId } of [
    {
      result: "default-only",
      name: "requires a fresh runner group choice after removal",
      nextGroup: "Default (default) · all",
      nextId: "1",
    },
    {
      result: "failure",
      name: "retains the runner group after a transient refresh failure",
      nextGroup: "sandrun-private · selected",
      nextId: "7",
    },
  ] as const) {
    test(name, async ({ app, browser, screen }) => {
      await mountModule(browser, "sandrun");
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open("/runner-group-fixture.html");
      const installation = screen
        .getByRole("list", "GitHub installations")
        .getByRole("listitem")
        .filter({ hasText: "acme-robotics · Active" });
      await installation
        .getByRole("button", "Change runner group for acme-robotics")
        .tap();
      const dialog = screen.getByRole(
        "dialog",
        "Change the runner group for acme-robotics",
      );
      const group = dialog.getByRole("combobox", "Runner group");
      const save = dialog.getByRole("button", "Save");
      await group.tap();
      await screen.getByRole("option", "sandrun-private · selected").tap();

      await browser.evaluate(() => {
        const fixture = window.sandrunRunnerGroupFixture;
        fixture.releaseRefresh = fixture.holdRefresh();
        return null;
      });
      await expect(group).toHaveText("sandrun-private · selected");
      await browser.evaluate(async (result) => {
        await window.sandrunRunnerGroupFixture.releaseRefresh!(result);
        return null;
      }, result);

      if (result === "default-only") {
        await expect(group).toHaveText("Choose a runner group");
        await expect(save).toBeDisabled();
        expect(
          await browser.evaluate(() => {
            const form = document.querySelector<HTMLFormElement>(
              '[role="dialog"] form',
            )!;
            form.dispatchEvent(
              new SubmitEvent("submit", { bubbles: true, cancelable: true }),
            );
            return window.sandrunRunnerGroupFixture.updates.length;
          }),
        ).toBe(0);
        await app.screenshot("runner-group-removed");
        await group.tap();
        await expect(
          screen.getByRole("option", "sandrun-private · selected"),
        ).toBeHidden();
        await screen.getByRole("option", nextGroup).tap();
        await expect(save).toBeDisabled();
        expect(
          await browser.evaluate(
            () => window.sandrunRunnerGroupFixture.updates.length,
          ),
        ).toBe(0);
        return;
      } else {
        await expect(dialog.getByRole("alert")).toContainText(
          "The last refresh failed",
        );
        await expect(group).toHaveText(nextGroup);
        await expect(save).toBeEnabled();
        await app.screenshot("runner-group-refresh-failed");
        await dialog.getByRole("button", "Try again").tap();
        await expect(dialog.getByRole("alert")).toBeHidden();
        await expect(group).toHaveText(nextGroup);
      }

      await expect(save).toBeEnabled();
      await save.tap();
      await expect(dialog).toBeHidden();
      expect(
        await browser.evaluate(() =>
          window.sandrunRunnerGroupFixture.updates.map((update) => ({
            organizationId: update.organizationId,
            installationId: update.installationId,
            groupId: String(update.githubRunnerGroupId),
          })),
        ),
      ).toEqual([
        {
          organizationId: ACME,
          installationId: "0193b000-0000-7000-8000-0000000000d1",
          groupId: nextId,
        },
      ]);
    });
  }

  async function openRunnerGroupFixture({
    app,
    browser,
    screen,
  }: Pick<WebFixtures & TestFixtures, "app" | "browser" | "screen">) {
    await mountModule(browser, "sandrun");
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open("/runner-group-fixture.html");
    return screen
      .getByRole("list", "GitHub installations")
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics · Active" });
  }

  test("explains an empty runner group list and refreshes it", async ({
    app,
    browser,
    screen,
  }) => {
    const installation = await openRunnerGroupFixture({ app, browser, screen });
    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.setGroups([]);
      return null;
    });
    await installation
      .getByRole("button", "Change runner group for acme-robotics")
      .tap();
    const dialog = screen.getByRole(
      "dialog",
      "Change the runner group for acme-robotics",
    );
    const save = dialog.getByRole("button", "Save");

    await expect(
      dialog.getByText("No runner groups are available"),
    ).toBeVisible();
    await expect(
      dialog.getByText(/has no runner groups that SandRun can use/),
    ).toBeVisible();
    await expect(dialog.getByRole("combobox", "Runner group")).toBeHidden();
    const refresh = dialog.getByRole("button", "Refresh");
    await expect(refresh).toBeFocused();
    await expect(save).toBeDisabled();
    await app.screenshot("runner-group-empty");

    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.setGroups();
      return null;
    });
    await refresh.tap();
    const group = dialog.getByRole("combobox", "Runner group");
    await expect(group).toBeVisible();
    await expect(group).toHaveText("Choose a runner group");
    await expect(save).toBeDisabled();
    await group.tap();
    await screen.getByRole("option", "sandrun-private · selected").tap();
    await expect(save).toBeEnabled();
    await app.screenshot("runner-group-empty-refreshed");
  });

  test("refreshes the runner group list after the server rejects a vanished group", async ({
    app,
    browser,
    screen,
  }) => {
    const installation = await openRunnerGroupFixture({ app, browser, screen });
    await installation
      .getByRole("button", "Change runner group for acme-robotics")
      .tap();
    const dialog = screen.getByRole(
      "dialog",
      "Change the runner group for acme-robotics",
    );
    const group = dialog.getByRole("combobox", "Runner group");
    const save = dialog.getByRole("button", "Save");
    await group.tap();
    await screen.getByRole("option", "sandrun-private · selected").tap();

    await browser.evaluate(async () => {
      const fixture = window.sandrunRunnerGroupFixture;
      await fixture.setGroups([1n]);
      fixture.listHold = fixture.holdLists();
      return null;
    });
    await save.tap();

    await expect(dialog.getByRole("alert")).toContainText(
      "has no such runner group",
    );
    await expect(save).toBeDisabled();
    expect(
      await browser.evaluate(async () => {
        const fixture = window.sandrunRunnerGroupFixture;
        const hold = fixture.listHold!;
        for (let attempt = 0; attempt < 100; attempt += 1) {
          if (hold.hasPendingRequest()) break;
          await new Promise((resolve) => setTimeout(resolve, 10));
        }
        if (!hold.hasPendingRequest()) {
          throw new Error("runner group refresh is not pending");
        }
        const form = document.querySelector<HTMLFormElement>(
          '[role="dialog"] form',
        )!;
        form.dispatchEvent(
          new SubmitEvent("submit", { bubbles: true, cancelable: true }),
        );
        return fixture.updates.length;
      }),
    ).toBe(1);
    await browser.evaluate(async () => {
      const fixture = window.sandrunRunnerGroupFixture;
      const hold = fixture.listHold!;
      fixture.listHold = undefined;
      await hold.release();
      return null;
    });
    await expect(group).toHaveText("Choose a runner group");
    await expect(save).toBeDisabled();
    await app.screenshot("runner-group-rejected-refreshed");
    await group.tap();
    await expect(
      screen.getByRole("option", "sandrun-private · selected"),
    ).toBeHidden();
  });

  test("shows another administrator's runner group in an untouched picker", async ({
    app,
    browser,
    screen,
  }) => {
    const installation = await openRunnerGroupFixture({ app, browser, screen });
    await installation
      .getByRole("button", "Change runner group for acme-robotics")
      .tap();
    const dialog = screen.getByRole(
      "dialog",
      "Change the runner group for acme-robotics",
    );
    const group = dialog.getByRole("combobox", "Runner group");
    await expect(group).toHaveText("Default (default) · all");

    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.setCurrentGroup(7n);
      return null;
    });

    await expect(group).toHaveText("sandrun-private · selected");
    await expect(dialog.getByRole("button", "Save")).toBeDisabled();
    await app.screenshot("runner-group-follows-current");
  });

  test("disables Save for an unchanged runner group", async ({
    app,
    browser,
    screen,
  }) => {
    const installation = await openRunnerGroupFixture({ app, browser, screen });
    await installation
      .getByRole("button", "Change runner group for acme-robotics")
      .tap();
    const dialog = screen.getByRole(
      "dialog",
      "Change the runner group for acme-robotics",
    );
    const group = dialog.getByRole("combobox", "Runner group");
    const save = dialog.getByRole("button", "Save");
    await expect(group).toHaveText("Default (default) · all");
    await expect(save).toBeDisabled();

    await group.tap();
    await screen.getByRole("option", "sandrun-private · selected").tap();
    await expect(save).toBeEnabled();
    await group.tap();
    await screen.getByRole("option", "Default (default) · all").tap();
    await expect(save).toBeDisabled();
    expect(
      await browser.evaluate(
        () => window.sandrunRunnerGroupFixture.updates.length,
      ),
    ).toBe(0);
  });

  test("names the renamed GitHub organization in the unlink confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    const installation = await openRunnerGroupFixture({ app, browser, screen });
    await installation.getByRole("button", "Unlink").tap();
    await expect(
      screen.getByRole("alertdialog", "Unlink acme-robotics?"),
    ).toBeVisible();

    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.renameLogin("acme-renamed");
      return null;
    });

    await expect(
      screen.getByRole("alertdialog", "Unlink acme-renamed?"),
    ).toBeVisible();
    await app.screenshot("unlink-renamed-login");
  });

  test("a member can read a later page and switch to another organization's list", async ({
    app,
    screen,
  }) => {
    await app.open("/orgs/northwind/sandrun/integrations");

    const list = screen.getByRole("list", "GitHub installations");
    const later = list
      .getByRole("listitem")
      .filter({ hasText: "northwind-201" });
    await screen.getByRole("button", "Show more").tap();
    await expect(later).toBeVisible();
    await expect(later.getByRole("button", "Unlink")).toBeHidden();
    await expect(
      later.getByRole("button", "Change runner group for northwind-201"),
    ).toBeHidden();

    await app.open("/orgs/acme/sandrun/integrations");
    await expect(list.getByText("acme-robotics · Active")).toBeVisible();
    await expect(list.getByText("northwind · Active")).toBeHidden();
    await expect(later).toBeHidden();
    await expect(screen.getByRole("button", "Show more")).toBeVisible();
  });

  test("a GitHub install response cannot redirect a later Integrations visit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/integrations");
    await expect(screen.getByRole("button", "Connect GitHub")).toBeVisible();

    const redirects = await browser.evaluate(async () => {
      const button = document.querySelector<HTMLButtonElement>(
        "#github-title + button",
      )!;
      const nav = document.querySelector('nav[aria-label="Organization"]')!;
      const requests = nav.querySelector<HTMLAnchorElement>(
        'a[href$="/requests"]',
      )!;
      const integrations = nav.querySelector<HTMLAnchorElement>(
        'a[href$="/integrations"]',
      )!;
      let redirects = 0;
      const recordRedirect = (event: NavigateEvent) => {
        if (new URL(event.destination.url).origin === "https://github.com") {
          event.preventDefault();
          redirects += 1;
        }
      };
      window.navigation.addEventListener("navigate", recordRedirect);
      try {
        // Both links run before the in-memory API response can resolve.
        button.click();
        requests.click();
        integrations.click();
        await new Promise((resolve) => setTimeout(resolve, 0));
        return redirects;
      } finally {
        window.navigation.removeEventListener("navigate", recordRedirect);
      }
    });

    expect(redirects).toBe(0);
    await expect(browser).toHaveURL("/orgs/acme/sandrun/integrations");
  });

  describe("manual GitHub setup", () => {
    useModuleFixture("sandrun");
    test("an expired GitHub callback stays on setup and shows restart guidance", async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${GLOBEX}/integrations`);

      await browser.evaluate(() => {
        const issuedAt = Date.now();
        Date.now = () => issuedAt;
        // Simulate the GitHub redirect in the same document so the callback
        // uses the in-memory transport that issued the state.
        window.navigation.addEventListener(
          "navigate",
          (event) => {
            const destination = new URL(event.destination.url);
            if (destination.origin !== "https://github.com") return;
            event.preventDefault();
            const state = destination.searchParams.get("state");
            if (!state) throw new Error("Expected an issued state");
            const query = new URLSearchParams({
              installation_id: "51000002",
              code: "fixture-code",
              state,
            });
            Date.now = () => issuedAt + 600_000;
            setTimeout(() => {
              window.history.pushState(null, "", `/github/setup?${query}`);
              window.dispatchEvent(new PopStateEvent("popstate"));
            }, 0);
          },
          { once: true },
        );
        return null;
      });
      await screen.getByRole("button", "Connect GitHub").tap();
      await screen.getByRole("combobox", "SandRun organization").tap();
      await screen.getByRole("option", "Globex (admin)").tap();
      await screen.getByRole("button", "Link installation").tap();

      await expect(
        screen.getByText(
          "Start the installation again from your organization",
          {
            exact: false,
          },
        ),
      ).toBeVisible();
      await expect(browser).toHaveURL("/github/setup");
    });
  });
});

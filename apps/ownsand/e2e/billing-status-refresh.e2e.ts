// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { waitForDialogExit } from "./dialog-exit.ts";

const path = `/orgs/${MOCK_IDS.acme}/enrollment-tokens`;
const billingLink = "Manage billing at accounts.delino.io";
const settingsLink = "Link a billing account";

describe("billing banner refresh", () => {
  for (const { phase, code, terminal } of [
    { phase: "blocked", code: Code.NotFound, terminal: true },
    { phase: "blocked", code: Code.PermissionDenied, terminal: true },
    { phase: "blocked", code: Code.Unauthenticated, terminal: true },
    { phase: "suspended", code: Code.NotFound, terminal: true },
    { phase: "blocked", code: Code.Unavailable, terminal: false },
  ]) {
    test(`handles ${Code[code]} after a ${phase} status`, async ({
      app,
      browser,
      screen,
    }) => {
      const setStatusResult = (result: string) =>
        browser.evaluate((value) => {
          sessionStorage.setItem("ownsand-e2e-billing-status-result", value);
          return true;
        }, result);
      const readRefreshes = () =>
        browser.evaluate(() => {
          const value = sessionStorage.getItem(
            "ownsand-e2e-billing-status-refreshes",
          );
          return JSON.parse(value ?? "[]") as string[];
        });
      const submitBlockedMutation = async () => {
        await screen.getByRole("button", "Create token").tap();
        const dialog = screen.getByRole("dialog");
        await dialog.getByRole("button", "Create token").tap();
        await expect(
          dialog.getByRole("link", "https://accounts.delino.io"),
        ).toBeVisible();
        await browser.keyboard.press("Escape");
        await expect(dialog).toBeHidden();
      };

      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("heading", "Organizations", { level: 1 }),
      ).toBeVisible();
      await browser.evaluate((seed) => {
        sessionStorage.setItem("ownsand-e2e-billing-status-seed", seed);
        return true;
      }, phase);
      await app.open(path);

      const name = `This organization is ${phase}`;
      const banner = screen.getByRole("region", name);
      const heading = screen.getByRole("heading", "Enrollment tokens", {
        level: 1,
      });
      const evidence = `billing-status-${phase}-${Code[code]}`;
      await expect(heading).toBeVisible();
      await expect(banner.getByRole("link", billingLink)).toBeVisible();
      if (phase === "blocked") {
        await expect(banner).toContainText("No billing account is linked");
        await expect(banner.getByRole("link", settingsLink)).toBeVisible();
      } else {
        await expect(banner).toContainText(
          "The linked billing account has no active subscription",
        );
      }
      await app.screenshot(`${evidence}-before`);

      await setStatusResult(String(code));
      await submitBlockedMutation();
      await expect
        .poll(readRefreshes)
        .toEqual(Array.from({ length: terminal ? 1 : 3 }, () => String(code)));
      if (terminal) {
        await expect(banner).toBeHidden();
        await expect(screen.getByRole("link", billingLink)).toBeHidden();
        await expect(screen.getByRole("link", settingsLink)).toBeHidden();
      } else {
        await expect(banner).toContainText("No billing account is linked");
        await expect(banner.getByRole("link", billingLink)).toBeVisible();
        await expect(banner.getByRole("link", settingsLink)).toBeVisible();
      }
      await expect(heading).toBeVisible();
      await expect(
        screen.getByRole("navigation", "Organization"),
      ).toBeVisible();
      await expect(browser).toHaveURL(path);
      await app.screenshot(`${evidence}-after`);

      if (!terminal) {
        await setStatusResult("allowed");
        await submitBlockedMutation();
        await expect(banner).toBeHidden();
        expect(await readRefreshes()).toEqual([
          String(code),
          String(code),
          String(code),
          "allowed",
        ]);
        await expect(heading).toBeVisible();
        await app.screenshot(`${evidence}-recovered`);
      }
    });
  }
});

async function refreshBillingLinkStatus(
  action: "fail" | "terminal" | "read" | "link" | "unlink",
) {
  sessionStorage.setItem("ownsand-e2e-link-status-action", action);
  const now = Date.now;
  // Make the cached status stale for the normal tab-visibility refresh.
  Date.now = () => now() + 11_000;
  try {
    window.dispatchEvent(new Event("visibilitychange"));
    await Promise.resolve();
  } finally {
    Date.now = now;
  }
  return true;
}

function enableBillingLinkFixture() {
  sessionStorage.setItem("ownsand-e2e-link-status-fixture", "true");
  return true;
}

function readLinkRequests() {
  return JSON.parse(
    sessionStorage.getItem("ownsand-e2e-link-requests") ?? "[]",
  ) as string[];
}

function readUnlinkRequests() {
  return JSON.parse(
    sessionStorage.getItem("ownsand-e2e-unlink-requests") ?? "[]",
  ) as string[];
}

function countStatusReads() {
  return Number(sessionStorage.getItem("ownsand-e2e-link-status-reads"));
}

async function refreshBillingRole(role: "admin" | "owner") {
  sessionStorage.setItem("ownsand-e2e-billing-role", role);
  const now = Date.now;
  // Make the organization query stale without remounting Settings.
  Date.now = () => now() + 11_000;
  try {
    window.dispatchEvent(new Event("visibilitychange"));
    await Promise.resolve();
  } finally {
    Date.now = now;
  }
  return true;
}

describe("billing dialogs after ownership changes", () => {
  for (const action of ["link", "unlink"] as const) {
    test(`discards the ${action} dialog when the owner becomes an admin`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate(enableBillingLinkFixture);
      const settings = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;
      await app.open(settings);
      const billing = screen.getByRole("region", "Billing", { exact: true });
      const isLink = action === "link";
      const opener = billing.getByRole(
        "button",
        isLink ? settingsLink : "Unlink billing account",
      );
      const dialog = isLink
        ? screen.getByRole("dialog", settingsLink)
        : screen.getByRole("alertdialog", "Unlink Research lab credits?");
      const first = dialog.getByRole("radio", "Acme Robotics billing · Owner");
      if (!isLink) {
        await browser.evaluate(refreshBillingLinkStatus, "link");
        await expect(billing.getByText("Research lab credits")).toBeVisible();
      }
      await opener.tap();
      await expect(dialog).toBeVisible();
      if (isLink) {
        await first.tap();
        await expect(first).toHaveAttribute("aria-checked", "true");
      }

      await browser.evaluate(refreshBillingRole, "admin");
      await expect(opener).toBeHidden();
      await expect(dialog).toBeHidden();
      await expect(billing).toBeVisible();
      await expect(browser).toHaveURL(settings);
      await app.screenshot(`billing-${action}-dismissed-on-demotion`);

      await browser.evaluate(refreshBillingRole, "owner");
      await expect(screen.getByText("· Owner", { exact: true })).toBeVisible();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(opener).toBeVisible();
      expect(await browser.evaluate(readLinkRequests)).toEqual([]);
      expect(await browser.evaluate(readUnlinkRequests)).toEqual([]);

      await opener.tap();
      await expect(dialog).toBeVisible();
      if (isLink) {
        await expect(first).toBeFocused();
        await expect(first).toHaveAttribute("aria-checked", "false");
      } else {
        await expect(dialog.getByRole("button", "Cancel")).toBeFocused();
        await dialog.getByRole("button", "Unlink billing account").tap();
        await expect(dialog).toBeHidden();
        expect(await browser.evaluate(readUnlinkRequests)).toEqual([
          MOCK_IDS.labBillingAccount,
        ]);
      }
      await app.screenshot(`billing-${action}-after-ownership-restored`);
    });
  }
});

describe("billing link account identity", () => {
  const accountIds = [MOCK_IDS.acmeBillingAccount, MOCK_IDS.labBillingAccount];
  for (const [index, billingAccountId] of accountIds.entries()) {
    test(`submits the selected ID for matching account option ${index + 1}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-link-status-fixture", "true");
        sessionStorage.setItem("ownsand-e2e-link-account-collision", "true");
        return true;
      });
      await browser.setViewport({
        width: index === 0 ? 320 : 1024,
        height: 844,
      });
      await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
      const billing = screen.getByRole("region", "Billing", { exact: true });
      await billing.getByRole("button", settingsLink).tap();
      const dialog = screen.getByRole("dialog", settingsLink);
      const labels = accountIds.map((id) => `Shared credits · Owner (${id})`);
      for (const label of [...labels, "Shared credits · Admin"]) {
        await expect(dialog.getByText(label, { exact: true })).toBeVisible();
        await expect(
          dialog.getByRole("radio", label, { exact: true }),
        ).toBeVisible();
      }
      await expect(dialog.getByRole("radio", labels[0])).toBeFocused();
      const choice = dialog.getByRole("radio", labels[index]);
      await choice.tap();
      await expect(choice).toHaveAttribute("aria-checked", "true");
      await app.screenshot(`billing-link-matching-account-${index + 1}`);
      await dialog.getByRole("button", "Link").tap();
      await expect(dialog).toBeHidden();
      expect(await browser.evaluate(readLinkRequests)).toEqual([
        billingAccountId,
      ]);
    });
  }
});

describe("billing Link dialog status refresh", () => {
  test("closes on an external link and starts a fresh form after unlink", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(enableBillingLinkFixture);
    await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
    const billing = screen.getByRole("region", "Billing", { exact: true });
    const opener = billing.getByRole("button", settingsLink);
    const opening = screen.getByRole("dialog", settingsLink);
    const acme = opening.getByRole("radio", "Acme Robotics billing · Owner");
    const lab = opening.getByRole("radio", "Research lab credits · Admin");
    const unlink = billing.getByRole("button", "Unlink billing account");
    const chooseAccount = opening.getByText("Choose a billing account.");

    await opener.tap();
    await acme.tap();
    await expect(acme).toHaveAttribute("aria-checked", "true");
    await app.screenshot("billing-link-before-external-link");
    await browser.evaluate(refreshBillingLinkStatus, "link");
    await expect(opening).toBeHidden();
    await expect(billing.getByText("Research lab credits")).toBeVisible();
    await expect(unlink).toBeVisible();
    await expect(opening.getByRole("button", "Link")).toBeHidden();
    await expect(unlink).toBeFocused();
    expect(await browser.evaluate(readLinkRequests)).toEqual([]);
    await app.screenshot("billing-link-after-external-link");

    await browser.evaluate(refreshBillingLinkStatus, "unlink");
    await expect(opener).toBeVisible();
    await expect(opening).toBeHidden();
    await waitForDialogExit(browser);
    await opener.tap();
    await expect(acme).toHaveAttribute("aria-checked", "false");
    await expect(lab).toHaveAttribute("aria-checked", "false");

    await opening.getByRole("button", "Link").tap();
    await expect(chooseAccount).toBeVisible();
    await browser.evaluate(refreshBillingLinkStatus, "link");
    await expect(opening).toBeHidden();
    await waitForDialogExit(browser);
    await browser.evaluate(refreshBillingLinkStatus, "unlink");
    await opener.tap();
    await expect(acme).toBeVisible();
    await expect(chooseAccount).toBeHidden();
    expect(await browser.evaluate(readLinkRequests)).toEqual([]);
    await app.screenshot("billing-link-after-unlink-reopen");
  });

  test("preserves the opening through unlinked reads and completes a submitted link", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(enableBillingLinkFixture);
    await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
    const billing = screen.getByRole("region", "Billing", { exact: true });
    await billing.getByRole("button", settingsLink).tap();
    const opening = screen.getByRole("dialog", settingsLink);
    const acme = opening.getByRole("radio", "Acme Robotics billing · Owner");
    const refreshFailure = billing.getByText("The last refresh failed", {
      exact: false,
    });
    await acme.tap();
    await browser.evaluate(refreshBillingLinkStatus, "fail");
    await expect(refreshFailure).toBeVisible({ timeout: 10_000 });
    await expect(acme).toHaveAttribute("aria-checked", "true");
    await app.screenshot("billing-link-during-status-refresh-failure");

    await browser.evaluate(refreshBillingLinkStatus, "read");
    await expect(refreshFailure).toBeHidden();
    await expect(acme).toHaveAttribute("aria-checked", "true");
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-link-response", "hold");
      return true;
    });
    const link = opening.getByRole("button", "Link");
    await link.tap();
    await expect
      .poll(() =>
        browser.evaluate(() =>
          sessionStorage.getItem("ownsand-e2e-link-response"),
        ),
      )
      .toEqual("held");
    await expect(link).toHaveAttribute("disabled", "");
    expect(await browser.evaluate(readLinkRequests)).toEqual([
      MOCK_IDS.acmeBillingAccount,
    ]);

    await browser.evaluate(refreshBillingLinkStatus, "read");
    await expect(
      billing.getByRole("button", "Unlink billing account"),
    ).toBeVisible();
    await expect(opening).toBeHidden();
    const readsBeforeRelease = await browser.evaluate(countStatusReads);
    const success = screen.getByText("Linked Acme Robotics billing.");
    await expect(success).toBeHidden();
    await browser.evaluate(() =>
      window.dispatchEvent(new Event("ownsand-e2e-link-response-release")),
    );
    await expect(success).toBeVisible();
    await expect
      .poll(() => browser.evaluate(countStatusReads))
      .toBeGreaterThan(readsBeforeRelease);
    expect(await browser.evaluate(readLinkRequests)).toEqual([
      MOCK_IDS.acmeBillingAccount,
    ]);
    await app.screenshot("billing-link-after-held-success");
  });
});

describe("billing action recovery", () => {
  const unlinkLabel = "Unlink billing account";

  for (const action of ["Link", "Unlink"]) {
    test(`ends the ${action} opening when the status refresh is terminal`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate(enableBillingLinkFixture);
      await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);

      const billing = screen.getByRole("region", "Billing", { exact: true });
      const isLink = action === "Link";
      if (!isLink) await browser.evaluate(refreshBillingLinkStatus, "link");
      const opener = billing.getByRole(
        "button",
        isLink ? settingsLink : unlinkLabel,
      );
      const dialog = isLink
        ? screen.getByRole("dialog", settingsLink)
        : screen.getByRole("alertdialog");
      const submit = dialog.getByRole("button", isLink ? "Link" : unlinkLabel);
      const account = dialog.getByRole(
        "radio",
        "Acme Robotics billing · Owner",
      );
      if (!isLink) {
        await expect(billing.getByText("Research lab credits")).toBeVisible();
      }
      await opener.tap();
      if (isLink) {
        await account.tap();
        await expect(account).toHaveAttribute("aria-checked", "true");
      } else {
        await expect(
          dialog.getByRole("heading", "Unlink Research lab credits?"),
        ).toBeVisible();
      }
      await expect(submit).toBeVisible();
      await app.screenshot(
        `billing-${action.toLowerCase()}-before-terminal-status`,
      );

      await browser.evaluate(refreshBillingLinkStatus, "terminal");
      await expect(dialog).toBeHidden();
      await expect(submit).toBeHidden();
      await expect(
        billing.getByText("Your session ended. Sign in again."),
      ).toBeVisible();
      expect(await browser.evaluate(readLinkRequests)).toEqual([]);
      expect(await browser.evaluate(readUnlinkRequests)).toEqual([]);
      await app.screenshot(`billing-${action.toLowerCase()}-terminal-status`);

      await browser.evaluate(refreshBillingLinkStatus, "read");
      await expect(opener).toBeVisible();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await opener.tap();
      await expect(submit).toBeVisible();
      if (isLink)
        await expect(account).toHaveAttribute("aria-checked", "false");
      await app.screenshot(`billing-${action.toLowerCase()}-recovered-status`);
    });
  }

  test("keeps the unlink confirmation after a transient status refresh", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(enableBillingLinkFixture);
    await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
    await browser.evaluate(refreshBillingLinkStatus, "link");

    const billing = screen.getByRole("region", "Billing", { exact: true });
    await expect(billing.getByText("Research lab credits")).toBeVisible();
    await billing.getByRole("button", unlinkLabel).tap();
    const dialog = screen.getByRole(
      "alertdialog",
      "Unlink Research lab credits?",
    );
    await expect(dialog).toBeVisible();

    await browser.evaluate(refreshBillingLinkStatus, "fail");
    await expect(
      billing.getByText("The last refresh failed", { exact: false }),
    ).toBeVisible();
    await expect(dialog).toBeVisible();
    await app.screenshot("billing-unlink-transient-status");
    await browser.evaluate(refreshBillingLinkStatus, "read");
    await dialog.getByRole("button", unlinkLabel).tap();
    await expect(dialog).toBeHidden();
    expect(await browser.evaluate(readUnlinkRequests)).toEqual([
      MOCK_IDS.labBillingAccount,
    ]);
  });
});

describe("sandbox refresh after a billing relink", () => {
  for (const outcome of ["paying", "nonpaying", "rejected"] as const) {
    test(`uses sandbox responses after a ${outcome} relink`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-link-status-fixture", "relink");
        return true;
      });
      await app.open(`/orgs/${MOCK_IDS.acme}/sandboxes`);
      await browser.evaluate(() => {
        // Keep primed queries inside the cache freshness window.
        const now = Date.now();
        Date.now = () => now;
        return true;
      });

      const nav = screen.getByRole("navigation", "Organization");
      const filter = screen.getByRole("combobox", "State");
      const sandbox = screen.getByRole("link", "0193a000…00a1");
      const manuallyPaused = screen.getByRole("link", "0193a000…00a2");
      const showPaused = async () => {
        await filter.tap();
        await screen.getByRole("option", "Paused").tap();
        await expect(filter).toHaveText("Paused");
      };
      await showPaused();
      await expect(sandbox).toBeVisible();
      await sandbox.tap();
      await expect(screen.getByText("Paused", { exact: true })).toBeVisible();
      await app.screenshot(`billing-relink-${outcome}-before`);
      await nav.getByRole("link", "Settings").tap();
      await screen.getByRole("radio", "Billing & Usage").tap();

      const billing = screen.getByRole("region", "Billing", { exact: true });
      const unlinkLabel = "Unlink billing account";
      await billing.getByRole("button", unlinkLabel).tap();
      const confirmation = screen.getByRole("alertdialog");
      await confirmation.getByRole("button", unlinkLabel).tap();
      await expect(confirmation).toBeHidden();
      await waitForDialogExit(browser);
      await billing.getByRole("button", settingsLink).tap();
      const dialog = screen.getByRole("dialog", settingsLink);
      await dialog
        .getByRole(
          "radio",
          outcome === "nonpaying"
            ? "Research lab credits · Admin"
            : "Acme Robotics billing · Owner",
        )
        .tap();
      await browser.evaluate((result) => {
        sessionStorage.removeItem("ownsand-e2e-relink-sandbox-reads");
        if (result === "rejected") {
          sessionStorage.setItem("ownsand-e2e-link-response", "reject");
        }
        return true;
      }, outcome);
      await dialog.getByRole("button", "Link").tap();
      if (outcome === "rejected") {
        await expect(
          dialog.getByText(
            "OwnSand is not available right now. Try again in a moment.",
          ),
        ).toBeVisible();
        await app.screenshot("billing-relink-rejected-error");
        await browser.keyboard.press("Escape");
      }
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);

      const reads = () =>
        browser.evaluate(
          () =>
            JSON.parse(
              sessionStorage.getItem("ownsand-e2e-relink-sandbox-reads") ??
                "[]",
            ) as string[],
        );
      await nav.getByRole("link", "Sandboxes").tap();
      await showPaused();
      await expect(manuallyPaused).toBeVisible();
      if (outcome !== "rejected") {
        await expect.poll(reads).toContain("ListSandboxes");
      }
      if (outcome === "paying") {
        await expect(sandbox).toBeHidden();
        await app.screenshot("billing-relink-paying-paused-list");
        await filter.tap();
        await screen.getByRole("option", "All states").tap();
      } else {
        await expect(sandbox).toBeVisible();
      }
      await sandbox.tap();
      await expect(
        screen.getByText(outcome === "paying" ? "Running" : "Paused", {
          exact: true,
        }),
      ).toBeVisible();
      if (outcome !== "rejected") {
        await expect.poll(reads).toContain("GetSandbox");
      }
      await app.screenshot(`billing-relink-${outcome}-after`);
    });
  }
});

/**
 * The page clock of the "billing usage refresh" tests. The mock API seeds the
 * usage totals for the UTC month of `Date.now()` and reports every later
 * request in the month of that request, so a running clock could move the
 * usage of the new account into a month without totals. The instant is the
 * first second of a UTC year, which is still the previous year in the browser
 * time zone of e2e.config.ts.
 */
const USAGE_NOW_MS = Date.UTC(2027, 0, 1);

/** The accessible name of the usage table for the month of `USAGE_NOW_MS`. */
const USAGE_TABLE_NAME = "Usage in January 2027 (UTC)";

function freezePageClock(ms: number) {
  Date.now = () => ms;
}

function enableBillingUsageFixture(role: "owner" | "admin") {
  sessionStorage.setItem("ownsand-e2e-billing-usage-role", role);
  return true;
}

function readBillingUsageRequests() {
  const read = (key: string) =>
    JSON.parse(
      sessionStorage.getItem(`ownsand-e2e-billing-usage-${key}`) ?? "[]",
    ) as string[];
  return { usage: read("reads").length, status: read("status-reads") };
}

async function refreshUsageStatus() {
  await window.refreshBillingStatus!();
  return true;
}

async function relinkAndRefreshUsageStatus() {
  await window.relinkBillingUsageAccount!();
  sessionStorage.setItem("ownsand-e2e-billing-usage-result", "hold");
  await window.refreshBillingStatus!();
  return true;
}

describe("billing usage refresh", () => {
  for (const outcome of ["success", "failure"] as const) {
    test(`refreshes usage after a status-only relink with ${outcome}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript(freezePageClock, USAGE_NOW_MS);
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("heading", "Organizations", { level: 1 }),
      ).toBeVisible();
      await browser.evaluate(enableBillingUsageFixture, "owner");
      await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);

      const billing = screen.getByRole("region", "Billing", { exact: true });
      const table = billing.getByRole("table", USAGE_TABLE_NAME);
      const unlink = billing.getByRole("button", "Unlink billing account");
      const retry = billing.getByRole("button", "Try again");
      const oldDetails = [
        "Acme Robotics billing",
        "42,517.3 credits",
        "1,166.794 credits",
      ];
      const expectPreviousUsageHidden = async () => {
        for (const detail of oldDetails) {
          await expect(billing.getByText(detail, { exact: true })).toBeHidden();
        }
        await expect(table).toBeHidden();
      };
      for (const detail of oldDetails) {
        await expect(billing.getByText(detail, { exact: true })).toBeVisible();
      }
      await expect(table).toBeVisible();
      const initialRequests = await browser.evaluate(readBillingUsageRequests);
      await browser.evaluate(refreshUsageStatus);
      expect(await browser.evaluate(readBillingUsageRequests)).toEqual({
        usage: initialRequests.usage,
        status: [...initialRequests.status, MOCK_IDS.acmeBillingAccount],
      });
      await expect(table).toBeVisible();

      await unlink.tap();
      const opening = screen.getByRole(
        "alertdialog",
        "Unlink Acme Robotics billing?",
      );
      await expect(opening).toBeVisible();
      await browser.evaluate(relinkAndRefreshUsageStatus);
      await expect(
        billing.getByRole("status", "Loading the billing usage"),
      ).toBeVisible();
      await expect
        .poll(() => browser.evaluate(readBillingUsageRequests))
        .toEqual({
          usage: initialRequests.usage + 1,
          status: [
            ...initialRequests.status,
            MOCK_IDS.acmeBillingAccount,
            MOCK_IDS.labBillingAccount,
          ],
        });
      await expectPreviousUsageHidden();
      await expect(opening).toBeVisible();
      await app.screenshot(`billing-relink-${outcome}-loading`);

      await browser.evaluate((result) => {
        const key = "ownsand-e2e-billing-usage-result";
        sessionStorage.setItem(key, result === "failure" ? "fail" : "read");
        window.dispatchEvent(new Event(`${key}-release`));
        return true;
      }, outcome);
      if (outcome === "failure") {
        const error = billing.getByText(
          "OwnSand is not available right now. Try again in a moment.",
          { exact: true },
        );
        await expect(error).toBeVisible({ timeout: 10_000 });
        await expectPreviousUsageHidden();
        await opening.getByRole("button", "Unlink billing account").tap();
        await expect(opening).toBeHidden({ timeout: 10_000 });
        await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
        expect(
          await browser.evaluate(() =>
            JSON.parse(
              sessionStorage.getItem("ownsand-e2e-billing-unlink-requests") ??
                "[]",
            ),
          ),
        ).toEqual([MOCK_IDS.acmeBillingAccount]);
        await expect(retry).toBeVisible();
        await expectPreviousUsageHidden();
        await app.screenshot("billing-relink-usage-error");

        await unlink.tap();
        const nextOpening = screen.getByRole(
          "alertdialog",
          "Unlink the billing account?",
        );
        await expect(nextOpening).toBeVisible();
        await nextOpening.getByRole("button", "Cancel").tap();
        await expect(nextOpening).toBeHidden();
        await waitForDialogExit(browser);

        await browser.evaluate(() => {
          sessionStorage.removeItem("ownsand-e2e-billing-usage-result");
          return true;
        });
        await retry.tap();
      } else {
        await opening.getByRole("button", "Cancel").tap();
        await expect(opening).toBeHidden();
      }

      await expect(billing.getByText("Research lab credits")).toBeVisible();
      await expect(
        billing.getByText("-1,234.567 credits (debt)"),
      ).toBeVisible();
      await expect(
        billing.getByText("3,661.214 credits", { exact: true }),
      ).toBeVisible();
      await expect(table.getByText("9,999 calls")).toBeVisible();
      await expect(retry).toBeHidden();
      await app.screenshot(`billing-relink-${outcome}-usage-loaded`);
    });
  }

  test("shows admin usage when status omits the account ID", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(freezePageClock, USAGE_NOW_MS);
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
    await browser.evaluate(enableBillingUsageFixture, "admin");
    await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);

    const billing = screen.getByRole("region", "Billing", { exact: true });
    await expect(billing.getByText("Acme Robotics billing")).toBeVisible();
    await expect(billing.getByRole("table", USAGE_TABLE_NAME)).toBeVisible();
    await expect(
      billing.getByRole("button", "Unlink billing account"),
    ).toBeHidden();
    expect(await browser.evaluate(readBillingUsageRequests)).toEqual({
      usage: 1,
      status: [""],
    });
    await app.screenshot("billing-admin-usage-without-status-account-id");
  });
});

describe("sandbox billing recovery", () => {
  for (const { name, account, takePause, suspended, state } of [
    {
      name: "funded-recovery",
      account: "Acme Robotics billing · Owner",
      takePause: false,
      suspended: false,
      state: "Running",
    },
    {
      name: "caller-pause-takeover",
      account: "Acme Robotics billing · Owner",
      takePause: true,
      suspended: false,
      state: "Paused",
    },
    {
      name: "nonpaying-relink",
      account: "Research lab credits · Admin",
      takePause: false,
      suspended: true,
      state: "Paused",
    },
  ]) {
    test(name, async ({ app, browser, screen }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-billing-status-seed", "suspended");
        return true;
      });
      await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
      const banner = screen.getByRole(
        "region",
        "This organization is suspended",
      );
      await expect(banner).toBeVisible();

      if (takePause) {
        await browser.evaluate(async () => {
          await window.pauseBillingSandbox!();
          return true;
        });
      }
      const billing = screen.getByRole("region", "Billing", { exact: true });
      await billing.getByRole("button", "Unlink billing account").tap();
      const confirmUnlink = screen.getByRole(
        "alertdialog",
        "Unlink Research lab credits?",
      );
      await confirmUnlink.getByRole("button", "Unlink billing account").tap();
      await expect(confirmUnlink).toBeHidden();
      const backdrop = browser.locator(".dui-dialog-backdrop");
      await expect(backdrop).toHaveCount(0);
      await billing.getByRole("button", settingsLink).tap();
      const dialog = screen.getByRole("dialog", settingsLink);
      await dialog.getByRole("radio", account).tap();
      await dialog.getByRole("button", "Link").tap();
      await expect(dialog).toBeHidden();
      await expect(backdrop).toHaveCount(0);
      if (suspended) {
        await expect(banner).toBeVisible();
      } else {
        await expect(banner).toBeHidden();
      }

      const sandboxList = screen.getByRole("link", "Sandboxes", {
        exact: true,
      });
      await sandboxList.tap();
      const sandboxes = [
        ["0193a000…00a1", state],
        ["0193a000…00a2", "Paused"],
      ] as const;
      for (const [id, expected] of sandboxes) {
        await expect(
          screen
            .getByRole("row", new RegExp(id))
            .getByText(expected, { exact: true }),
        ).toBeVisible();
      }
      await app.screenshot(`sandbox-billing-${name}-list`);

      for (const [id, expected] of sandboxes) {
        await screen.getByRole("link", id).tap();
        await expect(screen.getByText(expected, { exact: true })).toBeVisible();
        await app.screenshot(`sandbox-billing-${name}-${id.slice(-4)}`);
        await sandboxList.tap();
      }
    });
  }
});

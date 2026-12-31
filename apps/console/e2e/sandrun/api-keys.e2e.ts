// SPDX-License-Identifier: Apache-2.0

import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_KEY_COLLISION_FIXTURE,
  API_KEY_FIXTURE_TIME,
  API_KEY_REVOKE_FIXTURE,
  DISTINCT_KEY_ID,
  EXPIRED_KEY_ID,
  SHARED_PREFIX_KEY_ID,
} from "../../products/sandrun/e2e/api-key-revoke-fixture.ts";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";

import { SEEDED_KEY_REVOKE } from "./seed-data.ts";

function measureApiKeyTitle(keyName: string) {
  const list = document.querySelector('ul[aria-label="Personal API keys"]');
  const title = Array.from(list?.querySelectorAll(".list-title") ?? []).find(
    (element) => element.textContent === keyName + " · Active",
  );
  const name = title?.firstChild;
  const column = title?.closest(".list-main");
  const revoke = title?.closest("li")?.querySelector("button");
  if (!list || !title || !(name instanceof Text) || !column || !revoke) {
    throw new Error("Missing active API key row for " + keyName);
  }

  const range = document.createRange();
  range.selectNodeContents(title);
  const fragments = Array.from(range.getClientRects()).filter(
    (rect) => rect.width > 0 && rect.height > 0,
  );
  const fits = (bounds: DOMRect) =>
    fragments.every(
      (rect) =>
        rect.left >= bounds.left &&
        rect.right <= bounds.right &&
        rect.top >= bounds.top &&
        rect.bottom <= bounds.bottom,
    );
  const revokeLeft = revoke.getBoundingClientRect().left;
  const titleLines = new Set(fragments.map((rect) => rect.top)).size;

  range.setStart(name, 0);
  range.setEnd(name, keyName.length);
  const nameLines = new Set(
    Array.from(range.getClientRects(), (rect) => rect.top),
  ).size;

  const root = document.documentElement;
  return {
    nameLines,
    titleLines,
    fitsTextColumn: fits(column.getBoundingClientRect()),
    fitsList: fits(list.getBoundingClientRect()),
    clearsRevoke: fragments.every((rect) => rect.right <= revokeLeft),
    viewportWidth: root.clientWidth,
    documentWidth: root.scrollWidth,
  };
}

describe("personal API keys", () => {
  test("wraps a 64-character key name clear of Revoke at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 844 });
    await app.open("/orgs/acme/sandrun/api-keys");
    await screen.getByRole("button", "Create API key").tap();
    const name = "W".repeat(64);
    await browser.keyboard.type(name);
    await screen.getByRole("button", "Create key").tap();
    const secret = screen.getByRole("dialog", "Your new personal API key");
    await secret.getByRole("button", "Done").tap();
    await expect(secret).toBeHidden();
    await waitForDialogExit(browser);

    const title = screen.getByText(name + " · Active", { exact: true });
    const row = screen.getByRole("listitem").filter({ hasText: name });
    const revoke = row.getByRole("button", /^Revoke /);
    await expect(title).toBeVisible();
    await expect(revoke).toBeVisible();

    const layout = await browser.evaluate(measureApiKeyTitle, name);
    expect(layout.nameLines).toBeGreaterThan(1);
    expect(layout.fitsTextColumn).toBe(true);
    expect(layout.fitsList).toBe(true);
    expect(layout.clearsRevoke).toBe(true);
    expect(layout.viewportWidth).toBe(320);
    expect(layout.documentWidth).toBe(layout.viewportWidth);

    await revoke.tap();
    const confirmation = screen.getByRole(
      "alertdialog",
      new RegExp(`^Revoke ${name} \\(`),
    );
    await expect(confirmation).toBeVisible();
    await confirmation.getByRole("button", "Cancel").tap();
    await expect(confirmation).toBeHidden();
    await expect(title).toBeVisible();
    await expect(revoke).toBeVisible();
  });

  test("keeps a short key title on one line beside Revoke at 1024 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/orgs/acme/sandrun/api-keys");

    const name = "claude-on-laptop";
    const row = screen.getByRole("listitem").filter({ hasText: name });
    await expect(
      row.getByText(name + " · Active", { exact: true }),
    ).toBeVisible();
    await expect(
      row.getByRole("button", SEEDED_KEY_REVOKE, { exact: true }),
    ).toBeVisible();

    const layout = await browser.evaluate(measureApiKeyTitle, name);
    expect(layout.titleLines).toBe(1);
    expect(layout.clearsRevoke).toBe(true);
  });

  test("shows a key as expired after a fresh list request", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/orgs/acme/sandrun/api-keys");
    const issuedAt = await browser.evaluate(() => {
      const issuedAt = Date.now();
      Date.now = () => issuedAt;
      return issuedAt;
    });

    await screen.getByRole("button", "Create API key").tap();
    await browser.keyboard.type("expiring-key");
    await screen.getByRole("combobox", "Expires after").tap();
    await screen.getByRole("option", "30 days").tap();
    await screen.getByRole("button", "Create key").tap();
    const dialog = screen.getByRole("dialog", "Your new personal API key");
    await browser.evaluate(() => {
      Date.now = () => new Date().getTime();
      return null;
    });
    await dialog.getByRole("button", "Done").tap();
    await expect(browser.locator('[role="dialog"]')).toBeHidden();
    await waitForDialogExit(browser);

    const row = screen
      .getByRole("listitem")
      .filter({ hasText: "expiring-key" });
    const revoke = row.getByRole("button", /^Revoke expiring-key /);
    await expect(row).toContainText("expiring-key · Active");
    await expect(revoke).toBeVisible();

    await screen.getByRole("link", "Requests", { exact: true }).tap();
    await expect(browser).toHaveURL("/orgs/acme/sandrun/requests");
    await browser.evaluate(
      (expiresAt) => {
        Date.now = () => expiresAt;
        return null;
      },
      issuedAt + 30 * 24 * 60 * 60 * 1000,
    );
    await screen.getByRole("link", "API keys", { exact: true }).tap();

    await expect(row).toContainText("expiring-key · Expired");
    await expect(revoke).toBeVisible();
  });
});

describe("API key revocation", () => {
  for (const { apiKeyId, prefix, showId, status } of [
    { apiKeyId: DISTINCT_KEY_ID, prefix: "sandrun_2aBc…", status: "Active" },
    {
      apiKeyId: EXPIRED_KEY_ID,
      prefix: "sandrun_9xYz…",
      showId: true,
      status: "Expired",
    },
  ]) {
    test(`revokes only the selected ${status.toLowerCase()} key among same-named keys`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");

      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "enabled");
        return null;
      }, API_KEY_REVOKE_FIXTURE);
      await app.open("/orgs/acme/sandrun/api-keys");
      await browser.evaluate((now) => {
        Date.now = () => now;
        return null;
      }, API_KEY_FIXTURE_TIME);

      const list = screen.getByRole("list", "Personal API keys");
      const reference = showId ? `${prefix} · Key ID: ${apiKeyId}` : prefix;
      const keyLabel = `deploy-bot (${reference})`;
      const action = list.getByRole("button", `Revoke ${keyLabel}`, {
        exact: true,
      });
      const row = list
        .getByRole("listitem")
        .filter({ hasText: prefix })
        .filter({ hasText: status });
      const otherActiveKey = list.getByRole(
        "button",
        `Revoke deploy-bot (sandrun_9xYz… · Key ID: ${SHARED_PREFIX_KEY_ID})`,
        { exact: true },
      );
      const revokedKey = list
        .getByRole("listitem")
        .filter({ hasText: "old-deploy · Revoked" });
      await expect(row).toContainText(`deploy-bot · ${status}`);
      if (showId) await expect(row).toContainText(`Key ID: ${apiKeyId}`);
      await expect(action).toBeVisible();
      await expect(otherActiveKey).toBeVisible();
      await expect(revokedKey).toBeVisible();
      await expect(revokedKey.getByRole("button")).toHaveCount(0);

      await action.tap();
      const dialog = screen.getByRole("alertdialog", `Revoke ${keyLabel}?`, {
        exact: true,
      });
      await expect(dialog).toBeVisible();
      await app.screenshot(
        `personal-key-${status.toLowerCase()}-revoke-confirmation`,
      );
      await dialog.getByRole("button", "Revoke key").tap();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(action).toHaveCount(0);
      await expect(
        list.getByRole("listitem").filter({ hasText: "deploy-bot · Revoked" }),
      ).toHaveCount(1);
      await expect(otherActiveKey).toBeVisible();
      await app.screenshot(`personal-key-${status.toLowerCase()}-revoked`);

      await screen.getByRole("link", "Audit events").tap();
      const revocations = screen
        .getByRole("table", "Audit events")
        .getByRole("row")
        .filter({ hasText: "API key revoked" });
      await expect(revocations).toHaveCount(1);
      await expect(
        revocations.filter({
          has: browser.locator(`code[aria-label$="${apiKeyId}"]`),
        }),
      ).toBeVisible();
    });
  }

  test("adds the key ID to an open confirmation when a refresh brings a colliding key", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");

    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, API_KEY_REVOKE_FIXTURE);
    await app.open("/orgs/acme/sandrun/api-keys");

    const list = screen.getByRole("list", "Personal API keys");
    const uniqueLabel = "deploy-bot (sandrun_2aBc…)";
    const collidingLabel = `deploy-bot (sandrun_2aBc… · Key ID: ${DISTINCT_KEY_ID})`;
    await list
      .getByRole("button", `Revoke ${uniqueLabel}`, { exact: true })
      .tap();
    const uniqueDialog = screen.getByRole(
      "alertdialog",
      `Revoke ${uniqueLabel}?`,
      {
        exact: true,
      },
    );
    await expect(uniqueDialog).toBeVisible();

    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "armed");
      // Age the cached list and trigger the normal tab-focus refresh.
      const now = Date.now;
      Date.now = () => now() + 10_001;
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        value: "hidden",
      });
      window.dispatchEvent(new Event("visibilitychange"));
      Reflect.deleteProperty(document, "visibilityState");
      window.dispatchEvent(new Event("visibilitychange"));
      return null;
    }, API_KEY_COLLISION_FIXTURE);

    const dialog = screen.getByRole(
      "alertdialog",
      `Revoke ${collidingLabel}?`,
      {
        exact: true,
      },
    );
    await expect(dialog).toBeVisible();
    await app.screenshot("personal-key-revoke-confirmation-gains-key-id");
    await dialog.getByRole("button", "Revoke key").tap();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Audit events").tap();
    const revocations = screen
      .getByRole("table", "Audit events")
      .getByRole("row")
      .filter({ hasText: "API key revoked" });
    await expect(revocations).toHaveCount(1);
    await expect(
      revocations.filter({
        has: browser.locator(`code[aria-label$="${DISTINCT_KEY_ID}"]`),
      }),
    ).toBeVisible();
  });

  test("revoking a key refreshes the already loaded Audit events", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/audit");
    await browser.evaluate(() => {
      const now = Date.now();
      Date.now = () => now;
      return null;
    });
    const events = screen.getByRole("table", "Audit events");
    const revoked = events
      .getByRole("row")
      .filter({ hasText: "API key revoked" });
    await expect(events).toBeVisible();
    await expect(revoked).toHaveCount(0);
    await screen.getByRole("link", "API keys").tap();
    await screen.getByRole("button", SEEDED_KEY_REVOKE, { exact: true }).tap();
    const dialog = screen.getByRole("alertdialog", `${SEEDED_KEY_REVOKE}?`);
    await dialog.getByRole("button", "Revoke key").tap();
    await waitForDialogExit(browser);
    await expect(screen.getByText("claude-on-laptop · Revoked")).toBeVisible();

    await screen.getByRole("link", "Audit events").tap();
    await expect(browser).toHaveURL("/orgs/acme/sandrun/audit");
    await expect(revoked).toHaveCount(1);
    await expect(
      revoked.filter({
        has: browser.locator(`code[aria-label$="${MOCK_IDS.apiKey}"]`),
      }),
    ).toBeVisible();
    await app.screenshot("audit-shows-revoked-key");
  });
});

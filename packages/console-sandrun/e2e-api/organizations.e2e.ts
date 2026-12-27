// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect, type Screen, type TestFixtures } from "e2e";
import { newUser, signIn } from "../../../scripts/dev/e2e-api/session.ts";

import { waitForDialogExit } from "../e2e/dialog-exit.ts";

async function createOrganization(
  app: TestFixtures["app"],
  browser: Browser,
  screen: Screen,
  name: string,
) {
  await app.open("/");
  await screen.getByRole("button", "Create organization").first().tap();
  const dialog = screen.getByRole("dialog", "Create an organization");
  await dialog.getByLabel("Organization name").fill(name);
  await dialog.getByRole("button", "Create").tap();
  await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+$/);
  await waitForDialogExit(browser);
  return browser.evaluate(() => location.pathname.split("/")[2]);
}

async function joinOrganization(
  app: TestFixtures["app"],
  browser: Browser,
  screen: Screen,
  admin: boolean,
) {
  await signIn(browser, await newUser());
  const organizationId = await createOrganization(
    app,
    browser,
    screen,
    "Globex",
  );
  await app.open(`/orgs/${organizationId}/members`);
  await screen.getByRole("button", "Invite someone").tap();
  if (admin) {
    await screen.getByRole("combobox", "Role", { exact: true }).tap();
    await screen.getByRole("option", "Admin").tap();
  }
  await screen.getByRole("button", "Create link").tap();
  await expect(
    screen.getByRole("dialog", "Your invitation link"),
  ).toBeVisible();
  const link = new URL(
    await browser.evaluate(
      () =>
        document.querySelector('code[aria-label="Invitation link"]')
          ?.textContent ?? "",
    ),
  );
  const invitee = await newUser();
  await browser.evaluate((items) => {
    for (const [key, value] of items) localStorage.setItem(key, value);
    return true;
  }, invitee.items);
  await app.open(link.pathname + link.hash);
  await screen.getByRole("button", "Join organization").tap();
  await expect(browser).toHaveURL(`/orgs/${organizationId}`);
  return organizationId;
}

describe("organizations", () => {
  test("keeps a new organization after a reload", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await createOrganization(app, browser, screen, "Fabrikam");
    await app.open("/");
    await expect(screen.getByRole("link", "Fabrikam Owner")).toBeVisible();
  });

  test("creates an organization with a full Unicode name from the focused dialog", async ({
    app,
    screen,
    browser,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    await screen.getByRole("button", "Create organization").first().tap();

    await expect(screen.getByLabel("Organization name")).toBeFocused();
    const name = "🧪".repeat(100);
    await browser.keyboard.type(` ${name} `);
    await screen.getByRole("button", "Create").tap();

    await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+$/);
    await expect(screen.getByText("Set up SandRun")).toBeVisible();
    await waitForDialogExit(browser);
    await expect(screen.getByRole("combobox", "Organization")).toContainText(
      name,
    );

    const organizationPath = await browser.evaluate(() => location.pathname);
    const setup = screen.getByRole("region", "Set up SandRun");
    await setup.getByRole("link", "Link OwnSand").tap();

    await expect(
      screen.getByRole("heading", "Integrations", { level: 1 }),
    ).toBeVisible();
    expect(await browser.evaluate(() => location.pathname)).toBe(
      `${organizationPath}/integrations`,
    );
  });

  test("keeps the Requests section when switching organizations", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    const first = await createOrganization(
      app,
      browser,
      screen,
      "Acme Robotics",
    );
    const second = await createOrganization(
      app,
      browser,
      screen,
      "Northwind Labs",
    );
    await app.open(`/orgs/${first}/requests`);
    const requests = screen.getByRole("heading", "Requests", { level: 1 });
    await expect(requests).toBeVisible();

    const switcher = screen.getByRole("combobox", "Organization");
    await switcher.tap();
    await screen.getByRole("option", "Northwind Labs").tap();

    await expect(browser).toHaveURL(`/orgs/${second}/requests`);
    await expect(switcher).toContainText("Northwind Labs");
    await expect(requests).toBeVisible();
  });

  test("opens the same organization from lowercase and uppercase UUID routes", async ({
    app,
    browser,
    screen,
  }) => {
    const organizationId = await joinOrganization(app, browser, screen, true);

    for (const [spelling, id] of [
      ["lowercase", organizationId],
      ["uppercase", organizationId.toUpperCase()],
    ]) {
      const path = `/orgs/${id}/settings`;
      await app.open(path);
      await expect(
        screen.getByRole("navigation", "Organization"),
      ).toContainText("Globex");
      await expect(
        screen.getByRole("navigation", "Organization"),
      ).toContainText("Admin");
      await expect(
        screen.getByRole("heading", "Settings", { level: 1 }),
      ).toBeVisible();
      await expect(browser).toHaveURL(path);
      await app.screenshot(`organization-${spelling}-uuid`);
    }
  });

  for (const { section, action, title, removed, remaining } of [
    {
      section: "members",
      action: "Leave organization",
      title: "Leave this organization?",
      removed: "Globex Member",
      remaining: "Contoso Owner",
    },
    {
      section: "settings",
      action: "Delete organization",
      title: "Delete Contoso?",
      removed: "Contoso Owner",
      remaining: "Globex Member",
    },
  ]) {
    test(`returns home after confirming ${action.toLowerCase()}`, async ({
      app,
      browser,
      screen,
    }) => {
      const membership = await joinOrganization(app, browser, screen, false);
      const owned = await createOrganization(app, browser, screen, "Contoso");
      await app.open("/");
      await expect(screen.getByRole("link", removed)).toBeVisible();
      await app.open(
        `/orgs/${section === "members" ? membership : owned}/${section}`,
      );
      await screen.getByRole("button", action).tap();
      const confirmation = screen.getByRole("alertdialog", title);
      await expect(confirmation).toBeVisible();
      await confirmation.getByRole("button", action).tap();

      await expect(browser).toHaveURL("/");
      await expect(
        screen.getByRole("heading", "Organizations", { level: 1 }),
      ).toBeVisible();
      await expect(screen.getByRole("link", remaining)).toBeVisible();
      await expect(screen.getByRole("link", removed)).toBeHidden();
    });
  }
});

describe("organization settings", () => {
  test("audits setting and clearing the limit for a signed-in admin", async ({
    app,
    browser,
    screen,
  }) => {
    const organizationId = await joinOrganization(app, browser, screen, true);
    await app.open(`/orgs/${organizationId}/settings`);

    const input = screen.getByLabel("Limit per user");
    const save = screen.getByRole("button", "Save limit");
    await expect(input).toBeFocused();
    await expect(save).toBeDisabled();
    await browser.keyboard.press("Enter");
    await expect(save).toBeDisabled();

    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("4");
    await expect(save).toBeEnabled();
    await save.tap();
    await expect(
      screen
        .getByRole("region", "Notifications")
        .getByText("Dev session limit saved."),
    ).toBeVisible();
    await expect(screen.getByRole("region", "Notifications")).toHaveCount(1);
    await expect(input).toHaveValue("4");
    await expect(save).toBeDisabled();
    await input.fill("4");
    await browser.keyboard.press("Enter");
    await expect(save).toBeDisabled();
    await app.screenshot("organization-settings-limit-set");

    await input.fill("");
    await expect(save).toBeEnabled();
    await save.tap();
    await expect(save).toBeDisabled();
    await expect(input).toHaveValue("");
    await app.screenshot("organization-settings-limit-cleared");

    await screen.getByRole("link", "Audit events").tap();
    await expect(browser).toHaveURL(`/orgs/${organizationId}/audit`);
    await expect(
      screen.getByText("Organization settings changed", { exact: true }),
    ).toHaveCount(2);
    await app.screenshot("organization-settings-audit-events");
  });
});

describe("invitations", () => {
  test("creates and revokes an invitation as an admin", async ({
    app,
    browser,
    screen,
  }) => {
    const organizationId = await joinOrganization(app, browser, screen, true);
    await app.open(`/orgs/${organizationId}/members`);
    await expect(screen.getByText("No pending invitations")).toBeVisible();

    await screen.getByRole("button", "Invite someone").tap();
    await screen.getByRole("button", "Create link").tap();
    const link = screen.getByRole("dialog", "Your invitation link");
    await expect(link).toContainText("/invitations/accept#secret=");
    await screen.getByRole("button", "Done").tap();
    await expect(link).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("button", "Revoke").tap();
    await expect(
      screen.getByRole("listitem").filter({ hasText: "Invitation revoked." }),
    ).toBeVisible();
    await expect(screen.getByText("No pending invitations")).toBeVisible();
  });

  test("hides invitation controls from members", async ({
    app,
    browser,
    screen,
  }) => {
    const memberOrg = await joinOrganization(app, browser, screen, false);
    await app.open(`/orgs/${memberOrg}/members`);
    await expect(
      screen.getByRole("heading", "Members", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Invite someone")).toBeHidden();
  });
});

test("runner profiles offer only GitHub jobs and dev sessions", async ({
  app,
  browser,
  screen,
}) => {
  await signIn(browser, await newUser());
  const organizationId = await createOrganization(
    app,
    browser,
    screen,
    "Contoso",
  );
  await app.open(`/orgs/${organizationId}/profiles`);
  await screen.getByRole("button", "Create runner profile").first().tap();
  const dialog = screen.getByRole("dialog", "Create a runner profile");
  await dialog.getByRole("combobox", "Workload kind").tap();
  await expect(screen.getByRole("option", "GitHub job")).toBeVisible();
  await expect(screen.getByRole("option", "Dev session")).toBeVisible();
  await expect(screen.getByRole("option", "Agent session")).toHaveCount(0);
});

describe("personal API keys", () => {
  test("shows a new key once and closes the dialog with Escape", async ({
    app,
    screen,
    browser,
  }) => {
    await signIn(browser, await newUser());
    const organizationId = await createOrganization(
      app,
      browser,
      screen,
      "Contoso",
    );
    await app.open(`/orgs/${organizationId}/api-keys`);
    await screen.getByRole("button", "Create API key").first().tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    const name = "🧪".repeat(64);
    await browser.keyboard.type(` ${name} `);
    await screen.getByRole("button", "Create key").tap();

    const dialog = screen.getByRole("dialog", "Your new personal API key");
    await expect(dialog).toContainText("appears only once");
    await expect(dialog).toContainText("works only for dev sessions");
    await expect(dialog).toContainText("sandrun_");

    // Capture the temporary key without printing it: the assertions below
    // only report booleans and the key shape, never the value itself.
    const secret = await browser.evaluate(
      () => document.querySelector('[role="dialog"] code')?.textContent ?? "",
    );
    expect(/^sandrun_[A-Za-z0-9_-]{43}$/.test(secret)).toBe(true);

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    const stillShown = await browser.evaluate(
      (value) => document.body.textContent?.includes(value) ?? false,
      secret,
    );
    expect(stillShown).toBe(false);
    await expect(screen.getByText(name, { exact: false })).toBeVisible();
    // The row keeps only the abbreviated prefix of the key.
    await expect(
      screen.getByText(`${secret.slice(0, 12)}…`, { exact: false }),
    ).toBeVisible();
  });

  test("keeps a key active on cancel and persists revocation after confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    const organizationId = await createOrganization(
      app,
      browser,
      screen,
      "Contoso",
    );
    const path = `/orgs/${organizationId}/api-keys`;
    await app.open(path);
    await screen.getByRole("button", "Create API key").first().tap();
    await screen.getByLabel("Name").fill("laptop");
    await screen.getByRole("button", "Create key").tap();
    await screen
      .getByRole("dialog", "Your new personal API key")
      .getByRole("button", "Done")
      .tap();
    await waitForDialogExit(browser);
    const revoke = screen.getByRole("button", /^Revoke laptop/);
    const dialog = screen.getByRole("alertdialog", /^Revoke laptop/);
    await revoke.tap();
    await dialog.getByRole("button", "Cancel").tap();
    await expect(dialog).toBeHidden();
    await app.open(path);
    await expect(screen.getByText("laptop · Active")).toBeVisible();
    await revoke.tap();
    await dialog.getByRole("button", "Revoke key").tap();
    await expect(screen.getByText("laptop · Revoked")).toBeVisible();
    await app.open(path);
    await expect(screen.getByText("laptop · Revoked")).toBeVisible();
    await expect(revoke).toBeHidden();
  });

  test("creates a key without an expiry when Never is selected", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    const organizationId = await createOrganization(
      app,
      browser,
      screen,
      "Contoso",
    );
    await app.open(`/orgs/${organizationId}/api-keys`);
    await screen.getByRole("button", "Create API key").first().tap();
    await screen.getByLabel("Name").tap();
    await browser.keyboard.type("non-expiring fixture key");
    await screen.getByLabel("Expires after").tap();
    await screen.getByRole("option", "Never").tap();
    await screen.getByRole("button", "Create key").tap();

    const dialog = screen.getByRole("dialog", "Your new personal API key");
    await expect(dialog).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(
      screen
        .getByRole("listitem")
        .filter({ hasText: "non-expiring fixture key" }),
    ).toContainText("does not expire");
  });
});

describe("routing", () => {
  test("shows Page not found for an unknown path", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/orgs/x/unknown");

    await expect(
      screen.getByRole("heading", "Page not found", { level: 1 }),
    ).toBeVisible();
  });
});

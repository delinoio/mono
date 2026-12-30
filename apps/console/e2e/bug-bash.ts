// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect, secrets } from "e2e";
import { qa } from "./state.ts";

const team = qa.console + "/orgs/acme/";
const profileName = "qa-linux-dev";

function organizationMenu(browser: Browser) {
  return browser.locator('button[aria-label^="Organization:"]');
}

async function checkRpc(
  browser: Browser,
  service: string,
  method: string,
  action: () => Promise<unknown>,
) {
  const [response] = await Promise.all([
    browser.waitForResponse(
      (response) => {
        const url = new URL(response.url);
        return (
          url.hostname === service + "-api.qa.test" &&
          response.request.method !== "OPTIONS" &&
          url.pathname.endsWith("/" + method)
        );
      },
      { timeout: 15000 },
    ),
    action(),
  ]);
  expect(response.status, service + " " + method).toBe(200);
}

async function login(browser: Browser, username: "alice" | "bob") {
  await browser.goto(qa.console);
  const user = browser
    .locator('input[name="identifier"],input[autocomplete="username"]')
    .first();
  await user.fill(username, { timeout: 15000 });
  await user.press("Enter");
  const password = browser.locator('input[type="password"]');
  await expect(password).toBeVisible({ timeout: 10000 });
  expect(new URL(await browser.url()).origin).toBe(
    qa.env.PUBLIC_LOGTO_ENDPOINT,
  );
  await password.fill(secrets.get("qaPassword"));
  await password.press("Enter");
  await expect(organizationMenu(browser)).toBeVisible({ timeout: 15000 });
}

test.setup(
  "Sign in to the local Console",
  { sessions: ["alice"] },
  async ({ app, browser, session }) => {
    await login(browser, "alice");
    if (new URL(app.baseUrl).origin === qa.accounts) {
      await checkRpc(browser, "accounts", "ListBillingAccounts", () =>
        app.open(),
      );
    }
    await session.save("alice");
  },
);

describe("Acme Robotics", { serial: true, session: "alice" }, () => {
  test("Create and switch organizations", async ({ app, browser, screen }) => {
    await app.open();
    const selector = organizationMenu(browser);
    await expect(selector).toBeVisible();
    const personal = await screen
      .getByRole("link", "Delino Console", { exact: true })
      .getAttribute("href");
    const acme = screen.getByRole("menuitem", /^Acme Robotics /);
    await selector.tap();
    const create = screen.getByRole("menuitem", "Create organization");
    await expect(create).toBeVisible();
    if (!(await acme.count())) {
      await create.tap();
      const dialog = screen.getByRole("dialog");
      await dialog.getByLabel("Organization name").fill("Acme Robotics");
      await dialog.getByLabel("Organization URL").fill("acme");
      await checkRpc(browser, "accounts", "CreateOrganization", () =>
        dialog.getByRole("button", "Create organization").tap(),
      );
    } else await acme.tap();
    await expect(browser).toHaveURL(team);
    await selector.tap();
    await screen.getByRole("menuitem", /^Personal /).tap();
    await expect(browser).toHaveURL(qa.console + personal);
    await selector.tap();
    await acme.tap();
    await expect(browser).toHaveURL(team);
  });

  test("Invite Bob and grant OwnSand membership", async ({
    app,
    browser,
    screen,
  }) => {
    await checkRpc(browser, "accounts", "ListOrganizationMembers", () =>
      app.open(team + "settings/members"),
    );
    await expect(screen.getByRole("button", "Invite")).toBeVisible();
    const bobName = screen.getByText("bob", { exact: true });
    const bob = screen.getByRole("listitem").filter({ has: bobName });
    if (!(await bob.count())) {
      const bobEmail = "bob@example.test";
      await screen.getByLabel("Email").fill(bobEmail);
      await checkRpc(browser, "accounts", "InviteOrganizationMember", () =>
        screen.getByRole("button", "Invite").tap(),
      );
      const invitation = await screen
        .getByRole("region", bobEmail, { exact: true })
        .getByLabel("Invitation link")
        .inputValue();
      expect(invitation.startsWith(qa.console + "/invite/")).toBe(true);
      await app.clearState();
      await login(browser, "bob");
      await app.open(invitation);
      await checkRpc(browser, "accounts", "AcceptOrganizationInvitation", () =>
        screen.getByRole("button", "Accept invitation").tap(),
      );
      await expect(browser).toHaveURL(team);
      await app.clearState();
      await login(browser, "alice");
      await app.open(team + "settings/permissions");
      await screen.getByRole("combobox", "bob, OwnSand").tap();
      await checkRpc(browser, "accounts", "SetProductAccess", () =>
        screen.getByRole("option", "Member").tap(),
      );
    }
  });

  const methods: Record<string, string> = {
    ownsand: "ListSandboxes",
    sandrun: "ListRunnerProfiles",
    sandcrew: "ListSessions",
    sandflow: "ListWorkflows",
    gateway: "Execute",
  };
  for (const product of qa.services.slice(1)) {
    test("Check " + product, async ({ app, browser, screen }) => {
      await checkRpc(browser, product, methods[product], () =>
        app.open(team + (product === "sandrun" ? "sandrun/profiles" : product)),
      );
      await expect(
        browser.locator('a[aria-label="Delino Console"][href="/orgs/acme/"]'),
      ).toBeVisible();
      if (product === "sandrun") {
        const profile = screen
          .getByRole("listitem")
          .filter({ hasText: profileName });
        const create = screen
          .getByRole("button", "Create runner profile")
          .first();
        await expect(create).toBeVisible();
        if (!(await profile.count())) {
          await create.tap();
          const dialog = screen.getByRole("dialog", "Create a runner profile");
          await dialog.getByLabel("Name").fill(profileName);
          await dialog.getByRole("combobox", "Workload kind").tap();
          await screen.getByRole("option", "Dev session").tap();
          await dialog.getByLabel("Maximum TTL (hours)").fill("");
          await dialog
            .getByRole("textbox", "Workspace path")
            .fill("/workspace");
          await checkRpc(browser, product, "CreateRunnerProfile", () =>
            dialog.getByRole("button", "Create profile").tap(),
          );
        }
        await expect(profile.first()).toBeVisible();
      }
      if (product === "sandcrew") {
        await app.open(team + "sandcrew/settings/organization");
        const allowed = screen.getByRole("checkbox", profileName);
        await expect(allowed).toBeVisible();
        if (!(await allowed.isChecked())) {
          await allowed.tap();
          await checkRpc(browser, product, "UpdateOrganizationSettings", () =>
            screen.getByRole("button", "Save settings").tap(),
          );
        }
        await app.open(team + "sandcrew/sessions/new");
        await expect(
          screen.getByText(profileName, { exact: false }).first(),
        ).toBeVisible();
      }
      if (product === "sandflow") {
        const editor = screen.getByRole("heading", "New workflow");
        if (!(await editor.isVisible())) {
          await screen.getByRole("button", "+ New").tap();
        }
        await expect(editor).toBeVisible();
        await expect(
          browser.locator("select option").filter({ hasText: profileName }),
        ).toHaveCount(1);
      }
      if (product === "gateway") {
        const access = screen.getByText("Open Access");
        const playground = screen.getByText("Open Playground");
        await expect(access.or(playground)).toBeVisible();
        if (await access.isVisible()) {
          await access.tap();
          await screen.getByRole("button", "+ Team").tap();
          await screen.getByLabel("Name").fill("QA Team");
          await screen.getByRole("button", "Create team").tap();
          await expect(
            screen.getByRole("button", "+ Create workspace"),
          ).toBeVisible();
          await app.open(team + "gateway");
        }
        await expect(playground).toBeVisible();
        await screen.getByText("Providers").first().tap();
        await expect(
          screen.getByRole("button", "+ Add provider"),
        ).toBeVisible();
      }
    });
  }

  test("Wait for seeded products to activate", async ({ app, screen }) => {
    const seeded = screen.getByRole("article").filter({
      hasText: /SandRun|SandCrew|Gateway Cloud/,
    });
    await expect
      .poll(
        async () => {
          await app.open(team);
          await expect(seeded).toHaveCount(3);
          return seeded.getByText("Active", { exact: true }).count();
        },
        { timeout: 90000, intervals: [2000, 5000] },
      )
      .toBe(3);
  });

  for (const product of ["gateway", "sandflow"]) {
    test("Return to the catalog from " + product, async ({ app, browser }) => {
      await app.open(team);
      const link = browser.locator(`h3 a[href="/orgs/acme/${product}"]`);
      await checkRpc(browser, product, methods[product], () => link.tap());
      await expect(browser).toHaveURL(team + product);
      await browser.back();
      await expect(browser).toHaveURL(team);
      await expect(link).toBeVisible();
    });
  }

  test("Open Accounts billing", async ({ app, browser, screen }) => {
    await app.open(team + "settings/billing");
    await checkRpc(browser, "accounts", "ListBillingAccounts", () =>
      screen.getByRole("link", "Open Delino Accounts Billing").tap(),
    );
    expect(new URL(await browser.url()).origin).toBe(qa.accounts);
  });

  test("Check Bob's product menu", async ({ app, browser }) => {
    await app.clearState();
    await login(browser, "bob");
    await app.open(team);
    await expect(
      browser.locator('h3 a[href="/orgs/acme/ownsand"]'),
    ).toBeVisible();
    await expect(browser.locator('a[href="/orgs/acme/gateway"]')).toHaveCount(
      0,
    );
  });
});

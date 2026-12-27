// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { openBrowser, login, qa } from "./browser.ts";
import type { Page } from "playwright-core";

async function checkRpc(
  page: Page,
  service: string,
  method: string,
  action: () => Promise<unknown>,
) {
  const [response] = await Promise.all([
    page.waitForResponse(
      (r) =>
        new URL(r.url()).hostname === service + "-api.qa.test" &&
        r.request().method() !== "OPTIONS" &&
        new URL(r.url()).pathname.endsWith("/" + method),
      { timeout: 15000 },
    ),
    action(),
  ]);
  assert.equal(
    response.status(),
    200,
    `${service} ${method} returned ${response.status()}`,
  );
  console.log("OK", service, method);
}

const browser = await openBrowser();
const { page } = browser;
const team = qa.console + "/acme/";
const profileName = "qa-linux-dev";
try {
  await login(page);
  const selector = page.locator("aside select");
  const personal = await selector.inputValue();
  if (!(await selector.locator('option[value="acme"]').count())) {
    await page.locator("details summary").first().click();
    await page.fill('input[name="name"]', "Acme Robotics");
    await page.fill('input[name="slug"]', "acme");
    await checkRpc(page, "accounts", "CreateOrganization", () =>
      page.locator("details button").click(),
    );
  } else await selector.selectOption("acme");
  await page.waitForURL(team);
  await selector.selectOption(personal);
  await page.waitForURL(qa.console + "/" + personal + "/");
  await selector.selectOption("acme");
  await page.waitForURL(team);
  await checkRpc(page, "accounts", "ListOrganizationMembers", () =>
    page.goto(team + "settings/members"),
  );
  const member = await openBrowser();
  try {
    await login(member.page, "bob");
    const menu = member.page.locator("aside select");
    if (!(await menu.locator('option[value="acme"]').count())) {
      await page.fill('input[name="email"]', "bob@example.test");
      await checkRpc(page, "accounts", "InviteOrganizationMember", () =>
        page.locator('form:has(input[type="email"]) button').click(),
      );
      const invitation = await page
        .locator("article input[readonly]")
        .inputValue();
      assert.ok(invitation.startsWith(qa.console + "/invite/"));
      await member.page.goto(invitation);
      await checkRpc(
        member.page,
        "accounts",
        "AcceptOrganizationInvitation",
        () => member.page.locator("section button").click(),
      );
      await member.page.waitForURL(team);
      await page.goto(team + "settings/permissions");
      const grants = page.locator("article").filter({ hasText: "bob" });
      await checkRpc(page, "accounts", "SetProductAccess", () =>
        grants.getByLabel("OwnSand").selectOption({ label: "Member" }),
      );
    }
    await member.page.goto(team);
    await menu.waitFor();
    await member.page.locator('aside a[href="/acme/ownsand"]').waitFor();
    assert.equal(
      await member.page.locator('aside a[href="/acme/gateway"]').count(),
      0,
    );
  } finally {
    await member.close();
  }
  const methods: Record<string, string> = {
    ownsand: "ListSandboxes",
    sandrun: "ListRunnerProfiles",
    sandcrew: "ListSessions",
    sandflow: "ListWorkflows",
    gateway: "Execute",
  };
  for (const product of qa.services.slice(1)) {
    await checkRpc(page, product, methods[product], () =>
      page.goto(team + (product === "sandrun" ? "sandrun/profiles" : product)),
    );
    await page.locator('nav.product-bar a[href="/acme/"]').waitFor();
    if (product === "sandrun") {
      const profile = page
        .getByRole("listitem")
        .filter({ hasText: profileName });
      const create = page
        .getByRole("button", { name: "Create runner profile" })
        .first();
      await create.waitFor();
      if (!(await profile.count())) {
        await create.click();
        const dialog = page.getByRole("dialog", {
          name: "Create a runner profile",
        });
        await dialog.getByLabel("Name", { exact: true }).fill(profileName);
        await dialog.getByRole("combobox", { name: "Workload kind" }).click();
        await page.getByRole("option", { name: "Dev session" }).click();
        await dialog.getByLabel("Maximum TTL (hours)").clear();
        await dialog
          .getByRole("textbox", { name: "Workspace path" })
          .fill("/workspace");
        await checkRpc(page, product, "CreateRunnerProfile", () =>
          dialog.getByRole("button", { name: "Create profile" }).click(),
        );
      }
      await profile.first().waitFor();
    }
    if (product === "sandcrew") {
      await page.goto(team + "sandcrew/settings/organization");
      const allowed = page.getByRole("checkbox", {
        name: profileName,
        exact: true,
      });
      await allowed.waitFor();
      if (!(await allowed.isChecked())) {
        await allowed.click();
        await checkRpc(page, product, "UpdateOrganizationSettings", () =>
          page.getByRole("button", { name: "Save settings" }).click(),
        );
      }
      await page.goto(team + "sandcrew/sessions/new");
      await page.getByText(profileName, { exact: false }).first().waitFor();
    }
    if (product === "sandflow") {
      await page.getByRole("button", { name: "+ New" }).click();
      await page
        .locator("select option")
        .filter({ hasText: profileName })
        .waitFor({ state: "attached" });
      console.log("OK sandflow shared SandRun profile");
    }
    if (product === "gateway") {
      const access = page.getByText("Open Access", { exact: true });
      const playground = page.getByText("Open Playground", { exact: true });
      await access.or(playground).waitFor();
      if (await access.isVisible()) {
        await access.click();
        await page.getByRole("button", { name: "+ Team", exact: true }).click();
        await page.getByLabel("Name", { exact: true }).fill("QA Team");
        await page
          .getByRole("button", { name: "Create team", exact: true })
          .click();
        await page
          .getByRole("button", { name: "+ Create workspace", exact: true })
          .waitFor();
        await page.goto(team + "gateway");
      }
      await playground.waitFor();
      await page.getByText("Providers", { exact: true }).first().click();
      await page.getByRole("button", { name: "+ Add provider" }).waitFor();
      console.log("OK gateway default workspace");
    }
  }
  await page.goto(team + "settings/billing");
  await checkRpc(page, "accounts", "ListBillingAccounts", () =>
    page.locator('a[href$="/billing"]').last().click(),
  );
  assert.equal(new URL(page.url()).origin, qa.accounts);
} finally {
  await browser.close();
}

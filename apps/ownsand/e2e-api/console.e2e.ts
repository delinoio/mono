// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect, type Screen } from "e2e";
import { waitForDialogExit } from "../e2e/dialog-exit.ts";
import {
  requiredEnv,
  newUser,
  signIn,
} from "../../../scripts/dev/e2e-api/session.ts";

/** The control plane sends a command to the device agent and waits for it. */
const DEVICE_COMMAND = { timeout: 30_000 };

/** Creates an organization in the console and returns its ID. */
async function createOrganization(
  screen: Screen,
  browser: Browser,
  name: string,
): Promise<string> {
  await screen.getByRole("button", "Create organization").first().tap();
  await screen.getByLabel("Organization name").fill(name);
  await screen
    .getByRole("dialog", "Create an organization")
    .getByRole("button", "Create")
    .tap();
  await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+\/sandboxes$/);
  await waitForDialogExit(browser);
  return browser.evaluate(() => location.pathname.split("/")[2]);
}

/** Calls the control plane with an API key, as the SDKs do. */
function listSandboxes(apiKey: string, organizationId: string) {
  return fetch(
    `${requiredEnv("E2E_API_URL")}/delino.ownsand.v1.SandboxService/ListSandboxes`,
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Connect-Protocol-Version": "1",
        Authorization: `Bearer ${apiKey}`,
      },
      body: JSON.stringify({ organizationId }),
    },
  );
}

describe("organizations", () => {
  test("keeps a new organization and its billing link after a reload", async ({
    app,
    browser,
    screen,
  }) => {
    const user = await newUser();
    if (!user.billingAccountName) throw new Error("Missing Accounts fixture");
    await signIn(browser, user);
    await app.open("/");
    await expect(
      screen.getByText("You are not in an organization yet"),
    ).toBeVisible();

    const organizationId = await createOrganization(
      screen,
      browser,
      "Fabrikam",
    );
    const blocked = screen.getByRole("region", "This organization is blocked");
    await expect(blocked).toBeVisible();

    await app.open(`/orgs/${organizationId}/settings?tab=billing`);
    await screen.getByRole("button", "Link a billing account").tap();
    const dialog = screen.getByRole("dialog", "Link a billing account");
    await dialog.getByRole("radio", `${user.billingAccountName} · Owner`).tap();
    await dialog.getByRole("button", "Link").tap();
    await expect(dialog).toBeHidden();

    await app.open(`/orgs/${organizationId}/settings?tab=billing`);
    await expect(screen.getByRole("region", "Billing")).toContainText(
      user.billingAccountName,
    );
    await expect(blocked).toBeHidden();
    await app.open("/");
    await expect(screen.getByRole("link", "Fabrikam Owner")).toBeVisible();
  });
});

describe("API keys", () => {
  test("creates a key that the control plane accepts until it is revoked", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await createOrganization(screen, browser, "Contoso");
    await app.open(`/orgs/${organizationId}/api-keys`);

    await screen.getByRole("button", "Create API key").first().tap();
    await screen.getByLabel("Name").fill("nightly-ci");
    await screen.getByRole("button", "Create key").tap();
    const secretDialog = screen.getByRole("dialog", "Your new API key");
    await expect(secretDialog).toContainText("osk_");
    const apiKey = await browser.evaluate(
      () => document.querySelector(".secret-value")?.textContent ?? "",
    );
    expect((await listSandboxes(apiKey, organizationId)).status).toBe(200);

    await secretDialog.getByRole("button", "Done").tap();
    await waitForDialogExit(browser);
    await screen.getByRole("button", /^Revoke API key nightly-ci/).tap();
    await screen
      .getByRole("alertdialog", "Revoke nightly-ci?")
      .getByRole("button", "Revoke key")
      .tap();
    await expect(
      screen
        .getByRole("list", "API keys")
        .getByRole("listitem")
        .filter({ hasText: "nightly-ci" })
        .getByText("Revoked", { exact: true }),
    ).toBeVisible();
    expect((await listSandboxes(apiKey, organizationId)).status).toBe(401);
  });
});

describe("invitations", () => {
  test("adds the user who accepts an invitation link", async ({
    app,
    browser,
    screen,
  }) => {
    const [owner, invitee] = await Promise.all([newUser(), newUser()]);
    await signIn(browser, owner);
    await app.open("/");
    const organizationId = await createOrganization(
      screen,
      browser,
      "Northwind",
    );
    await app.open(`/orgs/${organizationId}/members`);
    await screen.getByRole("button", "Invite someone").tap();
    await screen.getByRole("button", "Create link").tap();
    const secretDialog = screen.getByRole("dialog", "Your invitation link");
    await expect(secretDialog).toContainText("/invitations/accept#secret=");
    const link = new URL(
      await browser.evaluate(
        () => document.querySelector(".secret-value")?.textContent ?? "",
      ),
    );

    await browser.evaluate((items) => {
      for (const [key, value] of items) localStorage.setItem(key, value);
      return true;
    }, invitee.items);
    await app.open(link.pathname + link.hash);
    await screen.getByRole("button", "Accept invitation").tap();
    await expect(browser).toHaveURL(`/orgs/${organizationId}/sandboxes`);

    await app.open("/");
    await expect(screen.getByRole("link", "Northwind Member")).toBeVisible();
    await app.open(`/orgs/${organizationId}/members`);
    await expect(
      screen.getByRole("list", "Members").getByRole("listitem"),
    ).toHaveCount(2);
  });
});

describe("sandboxes", () => {
  // False on a host whose device agent cannot run a Linux guest.
  const enabled = requiredEnv("OWNSAND_E2E_SANDBOXES") === "true";

  test.runIf(enabled)(
    "creates, pauses, resumes and deletes a sandbox on a device",
    async ({ app, browser, screen }) => {
      await signIn(browser, await newUser("/users/device-owner"));
      await app.open(`/orgs/${requiredEnv("OWNSAND_E2E_ORG")}/sandboxes`);

      await screen.getByRole("button", "Create sandbox").first().tap();
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByRole("combobox", "Source").tap();
      await screen.getByRole("option", "Linux base image").tap();
      await dialog.getByRole("combobox", "Network").tap();
      await screen.getByRole("option", "No network").tap();
      await dialog.getByLabel("vCPUs").fill("1");
      await dialog.getByLabel("Memory (MiB)").fill("512");
      await dialog.getByLabel("Disk (GiB)").fill("2");
      await dialog.getByRole("button", "Create").tap();
      await expect(browser).toHaveURL(
        /\/sandboxes\/[0-9a-f-]+$/,
        DEVICE_COMMAND,
      );
      await waitForDialogExit(browser);

      const pause = screen.getByRole("button", "Pause", { exact: true });
      const resume = screen.getByRole("button", "Resume", { exact: true });
      await expect(pause).toBeVisible(DEVICE_COMMAND);
      await pause.tap();
      await expect(resume).toBeVisible(DEVICE_COMMAND);
      await resume.tap();
      await expect(pause).toBeVisible(DEVICE_COMMAND);

      await screen.getByRole("button", "Delete", { exact: true }).tap();
      await screen
        .getByRole("alertdialog", "Delete this sandbox?")
        .getByRole("button", "Delete sandbox")
        .tap();
      await expect(
        screen.getByText("Deleted by a caller", { exact: true }),
      ).toBeVisible(DEVICE_COMMAND);
    },
  );
});

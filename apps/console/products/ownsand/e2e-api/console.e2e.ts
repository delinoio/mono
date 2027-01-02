// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect, type Screen, type TestFixtures } from "e2e";
import { waitForDialogExit } from "../e2e/dialog-exit.ts";
import {
  expectUnregisteredProductMethod,
  newUser,
  productRequest,
  requiredEnv,
  signIn,
} from "../../../../../scripts/dev/e2e-api/session.ts";

/** The control plane sends a command to the device agent and waits for it. */
const DEVICE_COMMAND = { timeout: 30_000 };

/** Opens a team granted by Accounts and returns its ID. */
async function openOrganization(
  screen: Screen,
  browser: Browser,
  name: string,
): Promise<string> {
  await screen.getByRole("link", name).tap();
  await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+\/sandboxes$/);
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
  test("returns focus to Create organization after Escape closes the dialog", async ({
    app,
    screen,
    browser,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    await openOrganization(screen, browser, "Contoso Owner");
    await app.open("/");
    await expect(screen.getByRole("link", "Contoso Owner")).toBeVisible();
    await screen.getByRole("button", "Create organization").tap();
    await expect(screen.getByLabel("Organization name")).toBeFocused();

    await browser.keyboard.press("Escape");

    await expect(screen.getByLabel("Organization name")).toBeHidden();
    await expect(
      screen.getByRole("button", "Create organization"),
    ).toBeFocused();
  });

  test("persists billing links and blocks the organization between unlinking and relinking", async ({
    app,
    browser,
    screen,
  }) => {
    const user = await newUser();
    if (!user.billingAccountName) throw new Error("Missing Accounts fixture");
    await signIn(browser, user);
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Fabrikam Owner",
    );
    const blocked = screen.getByRole("region", "This organization is blocked");
    await expect(blocked).toBeVisible();

    await app.open(`/orgs/${organizationId}/settings?tab=billing`);
    const control = user.billingControl;
    if (!control || !control.endsWith(`/${organizationId}`))
      throw new Error("Missing billing control");
    const update = async (method: "POST" | "DELETE") => {
      const response = await fetch(control, { method });
      if (!response.ok) throw new Error(`Accounts fixture: ${response.status}`);
    };
    await expect(
      screen.getByRole("link", "Link a billing account"),
    ).toBeVisible();
    const linkResponse = await productRequest(
      "ownsand",
      user.accessToken,
      "BillingService/LinkBillingAccount",
      { organizationId },
    );
    expect(linkResponse.ok).toBe(false);
    expect(await linkResponse.json()).toMatchObject({
      code: "failed_precondition",
    });
    await update("POST");
    await app.open(`/orgs/${organizationId}/settings?tab=billing`);
    await expect(screen.getByRole("region", "Billing")).toContainText(
      user.billingAccountName,
    );
    await expect(blocked).toBeHidden();

    await expect(
      screen.getByRole("button", "Unlink billing account"),
    ).toBeHidden();
    const unlinkResponse = await productRequest(
      "ownsand",
      user.accessToken,
      "BillingService/UnlinkBillingAccount",
      { organizationId },
    );
    expect(unlinkResponse.ok).toBe(false);
    expect(await unlinkResponse.json()).toMatchObject({
      code: "failed_precondition",
    });
    await update("DELETE");
    await app.open(`/orgs/${organizationId}/settings?tab=billing`);

    await expect(blocked).toBeVisible();
    await expect(blocked).toContainText(
      "create sandboxes, snapshots, templates or enrollment tokens",
    );
    await expect(blocked).toContainText(
      "enrolling devices (even with an existing enrollment token)",
    );

    await update("POST");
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
  test("shows a new key once and closes the dialog with Escape", async ({
    app,
    screen,
    browser,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Contoso Owner",
    );
    await app.open(`/orgs/${organizationId}/api-keys`);
    await screen.getByRole("button", "Create API key").first().tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    await browser.keyboard.type("nightly-ci");
    await screen.getByRole("button", "Create key").tap();

    const dialog = screen.getByRole("dialog", "Your new API key");
    await expect(dialog).toContainText("shown only once");
    // Headless Chromium can deny clipboard writes, which moves focus to the
    // manual copy field. Simulate a successful write for this keyboard flow.
    const showsIssuedKey = await browser.evaluate(() => {
      const secret = document.querySelector<HTMLTextAreaElement>(
        '[role="dialog"] textarea',
      )?.value;
      Object.defineProperty(navigator.clipboard, "writeText", {
        configurable: true,
        value: async (text: string) => {
          if (text !== secret) throw new Error("Unexpected clipboard text");
        },
      });
      return secret?.startsWith("osk_") ?? false;
    });
    expect(showsIssuedKey).toBe(true);

    // The focus starts on Copy, so Enter copies and keeps the dialog open;
    // one Tab reaches Done.
    await expect(dialog.getByRole("button", "Copy")).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(screen.getByText("Copied", { exact: true })).toBeVisible();
    await expect(dialog).toBeVisible();
    await browser.keyboard.press("Tab");
    await expect(dialog.getByRole("button", "Done")).toBeFocused();

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    const nightlyRow = screen
      .getByRole("list", "API keys")
      .getByRole("listitem")
      .filter({ hasText: "nightly-ci" });
    await expect(nightlyRow.getByText("Active", { exact: true })).toBeVisible();
    await expect(screen.getByRole("button", "Create API key")).toBeFocused();
  });

  test("creates a key that the control plane accepts until it is revoked", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Contoso Owner",
    );
    await app.open(`/orgs/${organizationId}/api-keys`);

    await screen.getByRole("button", "Create API key").first().tap();
    await screen.getByLabel("Name").fill("nightly-ci");
    await screen.getByRole("button", "Create key").tap();
    const secretDialog = screen.getByRole("dialog", "Your new API key");
    await expect(secretDialog).toBeVisible();
    const apiKey = await browser.evaluate(
      () =>
        (document.querySelector(".secret-value") as HTMLTextAreaElement | null)
          ?.value ?? "",
    );
    expect(apiKey).toMatch(/^osk_/);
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
    await expect(
      screen.getByRole("button", /^Revoke API key nightly-ci/),
    ).toBeHidden();
    expect((await listSandboxes(apiKey, organizationId)).status).toBe(401);
  });
});

async function joinOrganization(
  app: TestFixtures["app"],
  browser: Browser,
  screen: Screen,
) {
  await signIn(browser, await newUser());
  await app.open("/");
  return openOrganization(screen, browser, "Northwind Member");
}

describe("Accounts membership", () => {
  test("leaves team and membership changes unregistered even for an owner", async () => {
    const user = await newUser();
    for (const method of [
      "OrganizationService/CreateOrganization",
      "MemberService/CreateInvitation",
      "MemberService/AcceptInvitation",
      "MemberService/RemoveMember",
    ]) {
      await expectUnregisteredProductMethod(
        "ownsand",
        user.accessToken,
        method,
      );
    }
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
      const sandboxPath = await browser.evaluate(() => location.pathname);
      const sandboxId = sandboxPath.split("/").at(-1);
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
        .getByRole("alertdialog", `Delete sandbox ${sandboxId}?`)
        .getByRole("button", "Delete sandbox")
        .tap();
      await expect(
        screen.getByText("Deleted by a caller", { exact: true }),
      ).toBeVisible(DEVICE_COMMAND);
    },
  );
});

describe("routing", () => {
  test("shows not found for missing organization and sandbox UUIDs", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Contoso Owner",
    );

    const missingId = "0193A000-0000-7000-8000-0000000000FF";
    const notFound =
      "This item was not found, or you no longer have access to it.";

    await app.open(`/orgs/${missingId}/sandboxes`);
    await expect(
      screen.getByRole("link", "Go to your organizations"),
    ).toBeVisible();
    await expect(screen.getByText(notFound)).toBeVisible();

    await app.open(`/orgs/${organizationId}/sandboxes/${missingId}`);
    await expect(screen.getByRole("navigation", "Organization")).toBeVisible();
    await expect(screen.getByText(notFound)).toBeVisible();
  });

  test("shows Page not found for a malformed percent escape and recovers", async ({
    app,
    screen,
    browser,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();

    // The development server answers a raw malformed URL with 400 before the
    // app loads, so the failure is reachable only through client-side
    // navigation. Push the malformed path and fire popstate, as a history
    // traversal does, so the console parses it in the browser.
    await browser.evaluate(() => {
      window.history.pushState(null, "", "/orgs/%/sandboxes");
      window.dispatchEvent(new PopStateEvent("popstate"));
      return true;
    });

    await expect(
      screen.getByRole("heading", "Page not found", { level: 1 }),
    ).toBeVisible();

    await screen.getByRole("link", "Go to your organizations").tap();

    await expect(browser).toHaveURL("/");
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
  });
});

describe("roles", () => {
  test("hides admin sections from a member", async ({
    app,
    browser,
    screen,
  }) => {
    const organizationId = await joinOrganization(app, browser, screen);
    await app.open(`/orgs/${organizationId}/sandboxes`);

    await expect(screen.getByRole("link", "Sandboxes")).toBeVisible();
    await expect(screen.getByRole("link", "API keys")).toBeHidden();
    await expect(screen.getByRole("link", "Enrollment tokens")).toBeHidden();
  });

  test("does not disclose another user's team", async () => {
    const [owner, outsider] = await Promise.all([newUser(), newUser()]);
    const response = await productRequest(
      "ownsand",
      outsider.accessToken,
      "OrganizationService/GetOrganization",
      { organizationId: owner.organizationId },
    );
    expect(response.status).toBe(404);
    expect(await response.json()).toMatchObject({ code: "not_found" });
  });
  test("hides Billing on Settings for a member", async ({
    app,
    browser,
    screen,
  }) => {
    const organizationId = await joinOrganization(app, browser, screen);
    await app.open("/");
    await expect(screen.getByRole("link", "Northwind Member")).toBeVisible();

    const settingsPath = `/orgs/${organizationId}/settings`;
    await app.open(settingsPath);

    await expect(browser).toHaveURL(settingsPath);
    await expect(
      screen.getByRole("heading", "Settings", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("region", "Billing")).toBeHidden();
  });
});

/**
 * A toast closes itself after five seconds, and five seconds is also the
 * default budget of an assertion. A wait for the toast to close starts after
 * the wait for it to open. It can end together with the toast timer, so a busy
 * runner makes it fail. Allow twice the toast lifetime.
 */
const TOAST_EXPIRY = { timeout: 10_000 };
describe("agent version policy", () => {
  test("retranslates the pinned version error and keeps the draft", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Contoso Owner",
    );
    await app.open(`/orgs/${organizationId}/settings`);

    await screen.getByRole("radio", "Pin a version").tap();
    const draft = " ";
    await screen.getByRole("textbox", "Pinned version").fill(draft);
    await screen.getByRole("button", "Save policy").tap();
    // Scope the messages to the policy region and the toast to its region. The
    // announcer, a shared live region outside both, briefly repeats a message
    // and made an unscoped lookup ambiguous.
    const englishError = screen
      .getByRole("region", "Agent version policy")
      .getByText("Enter the agent version to pin, for example 1.4.2.");
    await expect(englishError).toBeVisible();
    await app.screenshot("pinned-version-error-en");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "한국어").tap();
    const input = screen.getByRole("textbox", "고정 버전");
    const koreanError = screen
      .getByRole("region", "에이전트 버전 정책")
      .getByText("고정할 에이전트 버전을 입력하세요(예: 1.4.2).");
    await expect(koreanError).toBeVisible();
    await expect(englishError).toBeHidden();
    await expect(input).toHaveValue(draft);
    await app.screenshot("pinned-version-error-ko");

    await input.fill("1.4.2");
    await expect(koreanError).toBeHidden();
    await screen.getByRole("button", "정책 저장").tap();
    // The UI SDK toast announces the message in a separate live region too, so
    // an unscoped text locator can match two nodes. Scope it to the toast
    // region, as the other settings tests do.
    await expect(
      screen
        .getByRole("region", "알림")
        .getByText("에이전트 버전 정책을 저장했습니다."),
    ).toBeVisible();
  });

  test("preserves the saved pin when a new pin exceeds 64 UTF-8 bytes", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Contoso Owner",
    );
    await app.open(`/orgs/${organizationId}/settings`);

    const version = screen.getByRole("textbox", "Pinned version");
    const save = screen.getByRole("button", "Save policy");
    const notifications = screen.getByRole("region", "Notifications");
    const saved = notifications.getByText("Agent version policy saved.");
    const acceptedVersion = "a" + "界".repeat(21);
    await screen.getByRole("radio", "Pin a version").tap();
    await version.fill(acceptedVersion);
    await save.tap();
    await expect(saved).toBeVisible();
    await expect(saved).toBeHidden(TOAST_EXPIRY);

    const oversizedVersion = "界".repeat(22);
    await version.fill(oversizedVersion);
    await save.tap();
    await expect(
      screen
        .getByRole("region", "Agent version policy")
        .getByText("An agent version can be at most 64 bytes."),
    ).toBeVisible();
    await expect(version).toHaveValue(oversizedVersion);
    await expect(saved).toBeHidden();

    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await screen.getByRole("link", "Settings", { exact: true }).tap();
    await expect(version).toHaveValue(acceptedVersion);
  });

  test("keeps a rejected pin as a draft and lets the owner save a correction", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Contoso Owner",
    );
    await app.open(`/orgs/${organizationId}/settings`);

    const version = screen.getByRole("textbox", "Pinned version");
    const save = screen.getByRole("button", "Save policy");
    const notifications = screen.getByRole("region", "Notifications");
    const saved = notifications.getByText("Agent version policy saved.");
    await screen.getByRole("radio", "Pin a version").tap();
    await version.fill("1.4.2");
    await save.tap();
    await expect(saved).toBeVisible();
    await expect(saved).toBeHidden(TOAST_EXPIRY);

    await version.fill("1. 4.2");
    await save.tap();
    await expect(
      screen
        .getByRole("region", "Agent version policy")
        .getByText(
          "An agent version must not contain spaces, tabs or line breaks.",
        ),
    ).toBeVisible();
    await expect(version).toHaveValue("1. 4.2");
    await expect(saved).toBeHidden();

    const devices = screen.getByRole("link", "Devices", { exact: true });
    const settings = screen.getByRole("link", "Settings", { exact: true });
    await devices.tap();
    await settings.tap();
    await expect(version).toHaveValue("1.4.2");

    await version.fill("1.4.3");
    await save.tap();
    await expect(saved).toBeVisible();
    await devices.tap();
    await settings.tap();
    await expect(version).toHaveValue("1.4.3");
  });

  test("leaves the saved version in place when the owner leaves an unsaved edit", async ({
    app,
    screen,
    browser,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    const organizationId = await openOrganization(
      screen,
      browser,
      "Contoso Owner",
    );
    await app.open(`/orgs/${organizationId}/settings`);

    const pin = screen.getByRole("radio", "Pin a version");
    const version = screen.getByRole("textbox", "Pinned version");
    await pin.tap();
    await version.tap();
    await browser.keyboard.type("1.4.2");
    await screen.getByRole("button", "Save policy").tap();
    await expect(screen.getByRole("region", "Notifications")).toContainText(
      "Agent version policy saved.",
    );

    await screen.getByRole("radio", "Hold updates").tap();
    await expect(version).toBeHidden();
    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await screen.getByRole("link", "Settings", { exact: true }).tap();

    await expect(pin).toHaveAttribute("aria-checked", "true");
    await expect(version).toHaveValue("1.4.2");
  });
});

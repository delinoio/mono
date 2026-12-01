// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { CREDENTIAL_REENTRY_FIXTURE } from "./credential-reentry-fixture.ts";

describe("mock integration credential replacement", () => {
  test("validates replacements before saving integration or audit changes", async ({
    app,
    browser,
  }) => {
    await app.open("/credential-replacement-fixture.html");

    const rejected = {
      errorCode: Code.InvalidArgument,
      unchangedIntegration: true,
      unchangedAudit: true,
    };
    await expect(browser.locator("output")).toHaveText(
      JSON.stringify({
        missingMask: rejected,
        emptyCredentials: rejected,
        conflictingConcretePath: rejected,
        replacementExact: true,
        replacementAudited: true,
        nameOnlyPreserved: true,
        nameOnlyAudited: true,
      }),
    );
  });
});

describe("agent integration replacement retry", () => {
  test("keeps the name draft and requires each replacement before updating", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, CREDENTIAL_REENTRY_FIXTURE);
    await app.open(`/orgs/${MOCK_IDS.acme}/integrations`);

    const row = screen.getByRole("listitem").filter({
      hasText: "codex-prod · OpenAI Codex",
    });
    await row.getByRole("button", "Edit").tap();
    const dialog = screen.getByRole("dialog", "Edit codex-prod");
    const submit = dialog.getByRole("button", "Save changes");
    const name = dialog.getByLabel("Name");
    const environmentKey = dialog.getByLabel("Environment key");
    const webhookSecret = dialog.getByLabel("Webhook secret");
    const error = "Enter the replacement again before saving.";
    const updates = () =>
      browser.evaluate(() => window.sandrunCredentialReentry!.updates);

    await name.fill("codex-retry");
    await environmentKey.fill("synthetic-first-environment");
    await webhookSecret.fill("synthetic-first-webhook");
    await submit.tap();
    const mask = ["name", "credentials"];
    await expect.poll(updates).toEqual([mask]);
    await browser.evaluate(() => {
      window.sandrunCredentialReentry!.rejectFirst!();
      return null;
    });
    await expect(
      dialog.getByText(
        "SandRun is not available right now. Try again in a moment.",
      ),
    ).toBeVisible();

    await submit.tap();
    await expect(dialog.getByText(error)).toHaveCount(2);
    await expect(name).toHaveValue("codex-retry");
    expect(await updates()).toEqual([mask]);
    await app.screenshot("integration-credential-reentry-required");

    await environmentKey.fill("synthetic-retry-environment");
    await submit.tap();
    await expect(dialog.getByText(error)).toHaveCount(1);
    expect(await updates()).toEqual([mask]);
    await webhookSecret.fill("synthetic-retry-webhook");
    await submit.tap();
    await expect(dialog).toBeHidden();
    await expect(screen.getByText("codex-retry · OpenAI Codex")).toBeVisible();
    expect(await updates()).toEqual([mask, mask]);
  });
});

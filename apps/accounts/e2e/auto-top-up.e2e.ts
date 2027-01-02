// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import en from "../i18n/messages/en.json";

// Every amount field shows the accepted input syntax after its hint, in the
// same text, so a hint is matched together with that guidance.
const syntax = (example: string) =>
  en["amount.inputSyntax"].replace("{example}", example);
const exampleAmount = "25,000";
const capExample = "10,000,000";

describe("automatic top-up settings", () => {
  test("shows the limits that apply to the current switch state", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/auto-top-up.html");
    await screen.getByRole("link", "Settings").click();
    const form = screen.getByRole("form", "Automatic top-up");
    const amount = form.getByRole("textbox", "Top-up amount (credits)");
    const threshold = form.getByRole("textbox", "Threshold (credits)");
    const cap = form.getByRole("textbox", "Monthly cap (credits)");
    const toggle = form.getByRole("switch", "Automatic top-up");
    const save = form.getByRole("button", "Save Automatic top-up");
    const saves = () => browser.evaluate(() => window.autoTopUpFixture.saves());
    const disabledGuidance = form.getByText(
      "Enter 0 credits or more in multiples of 10. Blank fields save as 0 credits. Saved values are available when you turn automatic top-up on.",
    );
    const enabledGuidance = [
      form.getByText(`At least 10,000 credits. ${syntax(exampleAmount)}`, {
        exact: true,
      }),
      form.getByText(
        `25,000 credits to 10,000,000 credits. 1,000 credits cost 1 USD before tax. ${syntax(exampleAmount)}`,
        { exact: false },
      ),
      form.getByText(
        `Required. At least the top-up amount. ${syntax(capExample)}`,
        { exact: true },
      ),
    ];

    await toggle.click();
    await expect(disabledGuidance).toBeVisible();
    await expect(
      form.getByText(
        `1,000 credits cost 1 USD before tax. ${syntax(exampleAmount)}`,
        {
          exact: false,
        },
      ),
    ).toBeVisible();
    for (const guidance of enabledGuidance) {
      await expect(guidance).toBeHidden();
    }

    await threshold.fill("");
    await amount.fill("5,000");
    await cap.fill("");
    await save.click();
    await expect(amount).toHaveValue("5000");
    await expect(save).toBeEnabled();

    await amount.fill("15,000,000");
    await save.click();
    await expect(amount).toHaveValue("15000000");
    await expect(save).toBeEnabled();
    expect(await saves()).toEqual([
      { enabled: false, threshold: "0", amount: "5000000", cap: "0" },
      { enabled: false, threshold: "0", amount: "15000000000", cap: "0" },
    ]);

    await toggle.click();
    await expect(disabledGuidance).toBeHidden();
    for (const guidance of enabledGuidance) {
      await expect(guidance).toBeVisible();
    }
    await save.click();
    await expect(form.getByText("Enter at most 10,000,000.")).toBeVisible();
    expect(await saves()).toHaveLength(2);

    await threshold.fill("10,000");
    await amount.fill("25,000");
    await save.click();
    await expect(form.getByText("Enter an amount.")).toBeVisible();
    expect(await saves()).toHaveLength(2);

    await cap.fill("24990");
    await save.click();
    await expect(
      form.getByText("Enter at least the top-up amount (25,000)."),
    ).toBeVisible();
    expect(await saves()).toHaveLength(2);

    await cap.fill("25,000");
    await save.click();
    await expect(amount).toHaveValue("25000");
    expect(await saves()).toHaveLength(3);
    expect((await saves())[2]).toEqual({
      enabled: true,
      threshold: "10000000",
      amount: "25000000",
      cap: "25000000",
    });
  });

  test("keeps newer edits when a confirming read arrives before the save response", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/auto-top-up.html");
    await screen.getByRole("link", "Settings").click();
    const form = screen.getByRole("form", "Automatic top-up");
    const amount = form.getByRole("textbox", "Top-up amount (credits)");
    const save = form.getByRole("button", "Save Automatic top-up");

    await amount.fill("60,000");
    await browser.evaluate(() => window.autoTopUpFixture.holdSaveResponse());
    await save.click();
    await expect
      .poll(() => browser.evaluate(() => window.autoTopUpFixture.savedAmount()))
      .toBe("60000000");
    await amount.fill("75,000");

    await browser.evaluate(() => window.autoTopUpFixture.refreshCounters());
    await expect(form.getByText("30,000 credits")).toBeVisible();
    await expect(amount).toHaveValue("75,000");
    await expect(save).toBeDisabled();

    const readsBeforeResponse = await browser.evaluate(() =>
      window.autoTopUpFixture.holdConfirmation(),
    );
    await browser.evaluate(() => window.autoTopUpFixture.releaseSaveResponse());
    await expect
      .poll(() => browser.evaluate(() => window.autoTopUpFixture.readCount()))
      .toBe(readsBeforeResponse + 1);
    await expect(amount).toHaveValue("75,000");
    await expect(save).toBeDisabled();
    await browser.evaluate(() => window.autoTopUpFixture.releaseConfirmation());
    await expect(save).toBeEnabled();
    await expect(amount).toHaveValue("75,000");

    await save.click();
    await expect(amount).toHaveValue("75000");
    const saves = await browser.evaluate(() => window.autoTopUpFixture.saves());
    expect(saves.map((request) => request?.amount)).toEqual([
      "60000000",
      "75000000",
    ]);
  });

  for (const scenario of [
    {
      title:
        "shows the confirmed save after an independent read resets the draft",
      laterEdit: null,
      finalAmount: "60000",
      screenshot: "automatic-top-up-confirmed-after-reset",
    },
    {
      title: "keeps an edit made after an independent read resets the draft",
      laterEdit: "75,000",
      finalAmount: "75,000",
      screenshot: "automatic-top-up-edit-after-reset",
    },
  ]) {
    test(scenario.title, async ({ app, browser, screen }) => {
      await browser.setViewport({ width: 1280, height: 1000 });
      await app.open("/auto-top-up.html");
      await screen.getByRole("link", "Settings").click();
      const form = screen.getByRole("form", "Automatic top-up");
      const amount = form.getByRole("textbox", "Top-up amount (credits)");
      const save = form.getByRole("button", "Save Automatic top-up");

      await amount.fill("60,000");
      await browser.evaluate(() => window.autoTopUpFixture.holdSave());
      await save.click();
      await expect(save).toBeDisabled();

      await browser.evaluate(() =>
        window.autoTopUpFixture.refreshAmount(70_000_000),
      );
      await expect(amount).toHaveValue("70000");
      if (scenario.laterEdit !== null) await amount.fill(scenario.laterEdit);

      const readsBeforeConfirmation = await browser.evaluate(() =>
        window.autoTopUpFixture.holdConfirmation(),
      );
      await browser.evaluate(() => window.autoTopUpFixture.releaseSave());
      await expect
        .poll(() => browser.evaluate(() => window.autoTopUpFixture.readCount()))
        .toBe(readsBeforeConfirmation + 1);
      await expect(save).toBeDisabled();

      await browser.evaluate(() =>
        window.autoTopUpFixture.releaseConfirmation(),
      );
      await expect(save).toBeEnabled();
      await expect(amount).toHaveValue(scenario.finalAmount);
      const saves = await browser.evaluate(() =>
        window.autoTopUpFixture.saves(),
      );
      expect(saves).toEqual([
        {
          enabled: true,
          threshold: "10000000",
          amount: "60000000",
          cap: "200000000",
        },
      ]);
      await app.screenshot(scenario.screenshot);
    });
  }

  test("resets the draft when a read changes editable values during a save", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1280, height: 1000 });
    await app.open("/auto-top-up.html");
    await screen.getByRole("link", "Settings").click();
    const form = screen.getByRole("form", "Automatic top-up");
    const amount = form.getByRole("textbox", "Top-up amount (credits)");
    const save = form.getByRole("button", "Save Automatic top-up");

    await amount.fill("60,000");
    await browser.evaluate(() => window.autoTopUpFixture.holdSaveResponse());
    await save.click();
    await expect
      .poll(() => browser.evaluate(() => window.autoTopUpFixture.savedAmount()))
      .toBe("60000000");
    await amount.fill("75,000");

    await browser.evaluate(() =>
      window.autoTopUpFixture.refreshAmount(70_000_000),
    );
    await expect(amount).toHaveValue("70000");
    const readsBeforeResponse = await browser.evaluate(() =>
      window.autoTopUpFixture.holdConfirmation(),
    );
    await browser.evaluate(() => window.autoTopUpFixture.releaseSaveResponse());
    await expect
      .poll(() => browser.evaluate(() => window.autoTopUpFixture.readCount()))
      .toBe(readsBeforeResponse + 1);
    await expect(save).toBeDisabled();

    await browser.evaluate(() => window.autoTopUpFixture.releaseConfirmation());
    await expect(save).toBeEnabled();
    await expect(amount).toHaveValue("70000");
    const saves = await browser.evaluate(() => window.autoTopUpFixture.saves());
    expect(saves.map((request) => request?.amount)).toEqual(["60000000"]);
    await app.screenshot("automatic-top-up-later-saved-amount");
  });

  test("resets the draft when a later read matches a rejected save", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/auto-top-up.html");
    await screen.getByRole("link", "Settings").click();
    const form = screen.getByRole("form", "Automatic top-up");
    const amount = form.getByRole("textbox", "Top-up amount (credits)");
    const save = form.getByRole("button", "Save Automatic top-up");

    await amount.fill("60,000");
    await browser.evaluate(() => window.autoTopUpFixture.holdSave());
    await save.click();
    await amount.fill("75,000");
    await browser.evaluate(() => window.autoTopUpFixture.rejectSave());
    await expect(save).toBeEnabled();
    await expect(amount).toHaveValue("75,000");

    await browser.evaluate(() =>
      window.autoTopUpFixture.refreshAmount(60_000_000),
    );
    await expect(amount).toHaveValue("60000");
  });
});

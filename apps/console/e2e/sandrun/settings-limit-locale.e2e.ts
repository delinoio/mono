// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("SandRun organization settings", () => {
  test("uses the selected language to display and validate the limit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    // The mock records settings requests so the test can check the serialized limit.
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-settings-limit", "5");
      return null;
    });
    const path = "/orgs/globex/sandrun/settings";
    await app.open(path);

    const englishInput = screen.getByLabel("Limit per user");
    const englishSave = screen.getByRole("button", "Save limit");
    const englishError = screen
      .getByRole("region", "Dev sessions per user")
      .getByText(
        "Enter a whole number from 1 to 2,147,483,647, or clear the field for no limit.",
      );
    const updates = () =>
      browser.evaluate(() => window.sandrunSettingsUpdates ?? null);

    await expect(englishInput).toHaveValue("5");
    for (const invalid of ["1,1", "1,11,2"]) {
      await englishInput.fill(invalid);
      await expect(englishError).toBeHidden();
      await browser.keyboard.press("Tab");
      await expect(englishInput).toHaveValue(invalid);
      await englishSave.tap();
      await expect(englishError).toBeVisible();
      expect(await updates()).toEqual([]);
      await app.screenshot(`settings-invalid-english-grouping-${invalid}`);
    }

    await englishInput.fill("1234");
    await browser.keyboard.press("Tab");
    await expect(englishInput).toHaveValue("1,234");
    await app.screenshot("settings-limit-english");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Deutsch").tap();
    const germanInput = screen.getByLabel("Limit pro Nutzer");
    const germanSave = screen.getByRole("button", "Limit speichern");
    await expect(germanInput).toHaveValue("1.234");
    await expect(browser).toHaveURL(path);
    await app.screenshot("settings-limit-german");

    await germanSave.tap();
    await expect(germanSave).toBeDisabled();
    const groupedUpdate = {
      settings: { maxDevSessionsPerUser: 1234 },
      paths: ["max_dev_sessions_per_user"],
    };
    expect(await updates()).toEqual([groupedUpdate]);

    await germanInput.fill("1,25");
    await browser.keyboard.press("Tab");
    await expect(germanInput).toHaveValue("1,25");
    await germanSave.tap();
    await expect(
      screen.getByText(
        "Geben Sie eine ganze Zahl von 1 bis 2.147.483.647 ein oder lassen Sie das Feld leer, wenn kein Limit gelten soll.",
      ),
    ).toBeVisible();
    expect(await updates()).toEqual([groupedUpdate]);
    await app.screenshot("settings-invalid-german-fraction");

    await germanInput.fill("1.112");
    await germanSave.tap();
    await expect(germanSave).toBeDisabled();
    await expect(germanInput).toHaveValue("1.112");
    expect(await updates()).toEqual([
      groupedUpdate,
      {
        settings: { maxDevSessionsPerUser: 1112 },
        paths: ["max_dev_sessions_per_user"],
      },
    ]);
  });

  test("shows all digits of a large limit and its decrement before saving", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-settings-limit", "2147483647");
      return null;
    });
    await app.open("/orgs/globex/sandrun/settings");

    const updates = () =>
      browser.evaluate(() => window.sandrunSettingsUpdates ?? null);
    const max = 2_147_483_647;
    const blur = () =>
      browser.evaluate(() => {
        const input = document.querySelector(".dui-number-input-control");
        if (!(input instanceof HTMLInputElement)) {
          throw new Error("Expected the dev session limit input");
        }
        input.blur();
        return null;
      });
    const focus = () =>
      browser.evaluate(() => {
        const input = document.querySelector(".dui-number-input-control");
        if (!(input instanceof HTMLInputElement)) {
          throw new Error("Expected the dev session limit input");
        }
        input.focus();
        return null;
      });
    const read = (lang: string, value: number) =>
      browser.evaluate(
        ({ lang, value }) => {
          const input = document.querySelector(".dui-number-input-control");
          if (!(input instanceof HTMLInputElement)) {
            throw new Error("Expected the dev session limit input");
          }
          return {
            value: input.value,
            formatted: new Intl.NumberFormat(lang).format(value),
            clientWidth: input.clientWidth,
            scrollWidth: input.scrollWidth,
            viewportWidth: document.documentElement.clientWidth,
            documentWidth: document.documentElement.scrollWidth,
          };
        },
        { lang, value },
      );

    const cases = [
      {
        lang: "en",
        label: "Limit per user",
        save: "Save limit",
        width: 1280,
      },
      {
        lang: "fr",
        label: "Limite par utilisateur",
        save: "Enregistrer la limite",
        width: 1280,
        language: "Language",
        option: "Français",
      },
      {
        lang: "de",
        label: "Limit pro Nutzer",
        save: "Limit speichern",
        width: 430,
        language: "Langue",
        option: "Deutsch",
      },
      {
        lang: "ja",
        label: "ユーザーごとの上限",
        save: "上限を保存",
        width: 430,
        language: "Sprache",
        option: "日本語",
      },
    ] as const;

    for (const scenario of cases) {
      if ("language" in scenario) {
        // The language menu is in the mobile navigation at narrow widths.
        await browser.setViewport({ width: 1280, height: 900 });
        await screen.getByRole("combobox", scenario.language).tap();
        await screen.getByRole("option", scenario.option).tap();
      }
      await browser.setViewport({ width: scenario.width, height: 900 });
      const input = screen.getByLabel(scenario.label);
      const save = screen.getByRole("button", scenario.save);

      await input.fill(String(max));
      await blur();
      const formattedMax = new Intl.NumberFormat(scenario.lang).format(max);
      await expect(input).toHaveValue(formattedMax);
      await expect(save).toBeDisabled();
      const before = await read(scenario.lang, max);
      expect(before.value).toBe(formattedMax);
      expect(
        before.scrollWidth,
        `${scenario.lang} max width`,
      ).toBeLessThanOrEqual(before.clientWidth);
      expect(
        before.documentWidth,
        `${scenario.lang} max horizontal overflow`,
      ).toBe(before.viewportWidth);
      await app.screenshot(`settings-limit-large-${scenario.lang}-before`);

      await focus();
      await browser.keyboard.press("ArrowDown");
      await blur();
      const decremented = max - 1;
      const formattedDecremented = new Intl.NumberFormat(scenario.lang).format(
        decremented,
      );
      await expect(input).toHaveValue(formattedDecremented);
      await expect(save).toBeEnabled();
      const after = await read(scenario.lang, decremented);
      expect(after.value).toBe(formattedDecremented);
      expect(after.value).not.toBe(before.value);
      expect(
        after.scrollWidth,
        `${scenario.lang} decremented width`,
      ).toBeLessThanOrEqual(after.clientWidth);
      expect(
        after.documentWidth,
        `${scenario.lang} decremented horizontal overflow`,
      ).toBe(after.viewportWidth);
      await app.screenshot(`settings-limit-large-${scenario.lang}-after`);
    }

    const current = cases.at(-1)!;
    const shortInput = screen.getByLabel(current.label);
    const shortSave = screen.getByRole("button", current.save);
    await shortInput.fill("1234");
    await blur();
    await expect(shortInput).toHaveValue("1,234");
    const short = await read(current.lang, 1234);
    expect(short.scrollWidth, "short value width").toBeLessThanOrEqual(
      short.clientWidth,
    );
    await focus();
    await browser.keyboard.press("ArrowDown");
    await blur();
    await expect(shortInput).toHaveValue("1,233");
    const shortDecremented = await read(current.lang, 1233);
    expect(
      shortDecremented.scrollWidth,
      "short decremented width",
    ).toBeLessThanOrEqual(shortDecremented.clientWidth);
    await expect(shortSave).toBeEnabled();
    await app.screenshot("settings-limit-short-japanese-after");

    expect(await updates()).toEqual([]);
  });
});

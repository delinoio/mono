// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { CHAIN_KEY } from "./run-fixture.ts";

const cases = [
  {
    width: 1280,
    lang: "ko",
    option: "한국어",
    scrolled: true,
    name: "워크플로 이름",
    tabs: ["실행 기록", "편집", "메모리"],
  },
  {
    width: 1280,
    lang: "es",
    option: "Español",
    scrolled: false,
    name: "Nombre del flujo",
    tabs: ["Ejecuciones", "Editar", "Memoria"],
  },
  {
    width: 390,
    lang: "ko",
    option: "한국어",
    scrolled: true,
    name: "워크플로 이름",
    tabs: ["실행 기록", "편집", "메모리"],
  },
  {
    width: 390,
    lang: "es",
    option: "Español",
    scrolled: false,
    name: "Nombre del flujo",
    tabs: ["Ejecuciones", "Editar", "Memoria"],
  },
] as const;

const name = "Draft check";

describe("SandFlow translation failure", () => {
  for (const {
    width,
    lang,
    option,
    scrolled,
    name: nameLabel,
    tabs,
  } of cases) {
    test(`re-selecting ${option} loads the failed translation at ${width}px and keeps the draft`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 600 });
      let offline = true;
      await browser.route(
        `**/*products_sandflow_i18n_messages_${lang}_json.js`,
        (route) => (offline ? route.abort() : route.continue()),
      );
      const chooseLanguage = async (label: string) => {
        if (width <= 900) {
          await browser.evaluate(() => {
            const trigger = document.querySelector<HTMLButtonElement>(
              ".console-mobile-account-trigger",
            );
            if (!trigger) throw new Error("Missing account trigger");
            trigger.click();
            return null;
          });
          await expect(screen.getByRole("dialog")).toBeVisible();
          await browser.evaluate(() => {
            const select = document.querySelector<HTMLButtonElement>(
              ".console-account-drawer .dui-select",
            );
            if (!select) throw new Error("Missing language select");
            select.click();
            return null;
          });
        } else {
          await browser.evaluate(() => {
            const select = document.querySelector<HTMLButtonElement>(
              ".console-topbar-right .dui-select",
            );
            if (!select) throw new Error("Missing language select");
            select.click();
            return null;
          });
        }
        await screen.getByRole("option", label, { exact: true }).click();
        if (width <= 900) {
          await browser.keyboard.press("Escape");
          await expect(screen.getByRole("dialog")).toBeHidden();
        }
      };

      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "two");
        return null;
      }, CHAIN_KEY);
      await app.open("/orgs/acme/sandflow");
      const edit = screen.getByRole("button", {
        name: "Edit",
        exact: true,
      });
      await expect(edit).toBeVisible();
      await edit.click();
      const nameInput = screen.getByLabel("Workflow name", {
        exact: true,
      });
      await nameInput.fill(name);

      await chooseLanguage(option);
      const alert = browser.locator(".dui-host-banner [role=alert]");
      await expect(alert).toBeVisible();
      await expect(
        screen.getByLabel("Workflow name", { exact: true }),
      ).toHaveValue(name);

      offline = false;
      await chooseLanguage(option);
      await expect(alert).toHaveCount(0);
      for (const tab of tabs) {
        await expect(
          screen.getByRole("button", { name: tab, exact: true }),
        ).toBeVisible();
      }
      await expect(screen.getByLabel(nameLabel, { exact: true })).toHaveValue(
        name,
      );

      await chooseLanguage("English");
      await expect(
        screen.getByRole("button", { name: "Edit", exact: true }),
      ).toBeVisible();
      await expect(
        screen.getByLabel("Workflow name", { exact: true }),
      ).toHaveValue(name);

      await chooseLanguage(option);
      await expect(
        screen.getByRole("button", { name: tabs[0], exact: true }),
      ).toBeVisible();
      await expect(screen.getByLabel(nameLabel, { exact: true })).toHaveValue(
        name,
      );
    });

    test(`stays visible at the ${width}px viewport with the Edit ${scrolled ? "scrolled" : "at the top"}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 600 });
      await browser.route(
        `**/*products_sandflow_i18n_messages_${lang}_json.js`,
        (route) => route.abort(),
      );
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "two");
        return null;
      }, CHAIN_KEY);
      await app.open("/orgs/acme/sandflow");
      const edit = screen.getByRole("button", {
        name: "Edit",
        exact: true,
      });
      await expect(edit).toBeVisible();
      await edit.click();
      const nameInput = screen.getByLabel("Workflow name", {
        exact: true,
      });
      await nameInput.fill(name);
      await browser.evaluate((scrolled) => {
        const save = [...document.querySelectorAll("button")].findLast(
          (button) =>
            button.offsetParent !== null &&
            button.textContent?.trim() === "Save",
        );
        if (!save) throw new Error("Missing Save button");
        if (scrolled) save.scrollIntoView({ block: "center" });
        else window.scrollTo(0, 0);
        return null;
      }, scrolled);
      await browser.evaluate(async () => {
        await new Promise(requestAnimationFrame);
        await new Promise(requestAnimationFrame);
        return null;
      });

      const before = await browser.evaluate(() => {
        const save = [...document.querySelectorAll("button")].findLast(
          (button) =>
            button.offsetParent !== null &&
            button.textContent?.trim() === "Save",
        );
        if (!save) throw new Error("Missing Save button");
        const rect = save.getBoundingClientRect();
        return {
          saveTop: rect.top,
          scrollY: window.scrollY,
        };
      });

      if (width <= 900) {
        await browser.evaluate(() => {
          const trigger = document.querySelector<HTMLButtonElement>(
            'button[aria-label="Account and language"]',
          );
          if (!trigger) throw new Error("Missing account trigger");
          trigger.click();
          return null;
        });
        await expect(screen.getByRole("dialog")).toBeVisible();
        await browser.evaluate(() => {
          const select = document.querySelector<HTMLButtonElement>(
            ".console-account-drawer .dui-select",
          );
          if (!select) throw new Error("Missing language select");
          select.click();
          return null;
        });
      } else {
        await browser.evaluate(() => {
          const select = document.querySelector<HTMLButtonElement>(
            ".console-topbar-right .dui-select",
          );
          if (!select) throw new Error("Missing language select");
          select.click();
          return null;
        });
      }
      await screen.getByRole("option", option, { exact: true }).click();
      if (width <= 900) {
        await browser.keyboard.press("Escape");
        await expect(screen.getByRole("dialog")).toBeHidden();
      }

      const alert = browser.locator(".dui-host-banner [role=alert]");
      await expect(alert).toBeVisible();
      await browser.evaluate(async () => {
        await new Promise(requestAnimationFrame);
        await new Promise(requestAnimationFrame);
        return null;
      });
      const after = await browser.evaluate(() => {
        const alert = document.querySelector<HTMLElement>(
          ".dui-host-banner [role=alert]",
        );
        if (!alert) throw new Error("Missing translation failure alert");
        const rect = alert.getBoundingClientRect();
        const topbar = document
          .querySelector(".dui-topbar")
          ?.getBoundingClientRect();
        const hit = document.elementFromPoint(
          rect.left + rect.width / 2,
          rect.top + rect.height / 2,
        );
        const save = [...document.querySelectorAll("button")].findLast(
          (button) =>
            button.offsetParent !== null &&
            button.textContent?.trim() === "Save",
        );
        if (!save) throw new Error("Missing Save button");
        const draft = [...document.querySelectorAll("input")].find(
          (input) =>
            input.offsetParent !== null && input.value === "Draft check",
        );
        return {
          top: rect.top,
          bottom: rect.bottom,
          left: rect.left,
          right: rect.right,
          topbarBottom: topbar?.bottom ?? 0,
          innerHeight,
          innerWidth,
          hitAlert: Boolean(hit?.closest("[role=alert]")),
          saveTop: save.getBoundingClientRect().top,
          draft: draft?.value ?? "",
          scrollY: window.scrollY,
        };
      });

      expect(after.top).toBeGreaterThanOrEqual(after.topbarBottom);
      expect(after.bottom).toBeLessThanOrEqual(after.innerHeight);
      expect(after.left).toBeGreaterThanOrEqual(0);
      expect(after.right).toBeLessThanOrEqual(after.innerWidth);
      expect(after.hitAlert, "the alert is hit-testable").toBe(true);
      expect(after.draft, "the Edit draft is retained").toBe(name);
      if (scrolled) {
        expect(
          Math.abs(after.saveTop - before.saveTop),
          `the Edit keeps its position (scroll ${before.scrollY} -> ${after.scrollY})`,
        ).toBeLessThanOrEqual(1);
      }
    });
  }
});

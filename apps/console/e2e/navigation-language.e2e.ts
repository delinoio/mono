// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const routes = [
  { name: "sandcrew-sessions", path: "/orgs/acme/sandcrew/sessions" },
  { name: "catalog", path: "/orgs/acme/" },
  { name: "sandcrew-new-session", path: "/orgs/acme/sandcrew/sessions/new" },
  { name: "ownsand", path: "/orgs/acme/ownsand" },
  { name: "sandrun", path: "/orgs/acme/sandrun" },
  { name: "sandflow", path: "/orgs/acme/sandflow" },
] as const;

const english = {
  language: "English",
  account: "Account and language",
  open: "Open navigation menu",
  close: "Close navigation menu",
};
const korean = {
  language: "한국어",
  account: "계정 및 언어",
  open: "탐색 메뉴 열기",
  close: "탐색 메뉴 닫기",
};
const german = {
  language: "Deutsch",
  account: "Konto und Sprache",
  open: "Navigationsmenü öffnen",
  close: "Navigationsmenü schließen",
};

describe("Compact Console navigation language", () => {
  for (const { labels, width } of [
    { labels: english, width: 390 },
    { labels: korean, width: 390 },
    { labels: german, width: 390 },
    { labels: korean, width: 375 },
  ]) {
    test(`uses ${labels.language} for the drawer close button at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      const [initialRoute] = routes;
      await browser.setViewport({ width, height: 680 });
      await app.open(initialRoute.path);
      await expect(screen.getByRole("button", english.open)).toBeVisible();
      if (labels !== english) {
        await screen.getByRole("button", english.account).tap();
        await screen.getByRole("combobox", "Language").tap();
        await screen
          .getByRole("option", labels.language, { exact: true })
          .tap();
        const account = screen.getByRole("dialog", labels.account);
        await expect(account).toBeVisible();
        await browser.keyboard.press("Escape");
        await expect(account).toBeHidden();
      }

      for (const { name, path } of routes) {
        if (path !== initialRoute.path) await app.open(path);

        const trigger = screen.getByRole("button", labels.open, {
          exact: true,
        });
        await trigger.tap();
        const drawer = screen.getByRole("dialog");
        const close = drawer.getByRole("button", labels.close, { exact: true });
        if (name === "sandflow") {
          // SandFlow puts its New button before the drawer close control. The
          // mock library is empty and no create is pending, so the editor of a
          // new workflow is showing with New enabled. New takes the drawer's
          // initial focus before the close control.
          const newButton = drawer.getByRole("button", /^\+/);
          await expect(newButton).toBeEnabled();
          await expect(newButton).toBeFocused();
        } else {
          await expect(close).toBeFocused();
        }
        // Focus can enter the drawer before it slides into the viewport.
        await expect
          .poll(() =>
            browser.evaluate(
              () =>
                document
                  .querySelector(".dui-sidebar-drawer")
                  ?.getBoundingClientRect().left === 0,
            ),
          )
          .toBe(true);
        await app.screenshot(`${name}-drawer`);

        await browser.keyboard.press("Escape");
        await expect(drawer).toBeHidden();
        await expect(trigger).toBeFocused();
      }
    });
  }
});

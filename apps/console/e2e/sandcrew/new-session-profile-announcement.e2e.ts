// SPDX-License-Identifier: Apache-2.0
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";

const MACOS_PROFILE = "0194c100-0000-7000-8000-000000000002";
const ANNOUNCEMENT =
  "The chosen runner profile is no longer available. Start session is disabled until you choose another profile.";

/**
 * Ages the runner-profile query and simulates a return to the tab, so the
 * console refetches the profile list with the current sessionStorage fixture.
 */
async function refreshProfiles(
  browser: WebFixtures["browser"],
  disallowedProfileId: string | null,
) {
  await browser.evaluate(async (id) => {
    if (id === null) {
      sessionStorage.removeItem("sandcrew.mock-disallowed-runner-profile");
    } else {
      sessionStorage.setItem("sandcrew.mock-disallowed-runner-profile", id);
    }
    const now = Date.now;
    Date.now = () => now() + 11_000;
    try {
      window.dispatchEvent(new Event("visibilitychange"));
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
    } finally {
      Date.now = now;
    }
    return null;
  }, disallowedProfileId);
}

describe("new-session runner-profile announcement", () => {
  for (const width of [1120, 375]) {
    test(`announces a removed chosen runner offscreen at ${width} by 520`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 520 });
      await app.open("/");
      await browser.evaluate(() => {
        sessionStorage.removeItem("sandcrew.mock-disallowed-runner-profile");
        return null;
      });
      await app.open("/orgs/acme/sandcrew/sessions/new");
      const message = screen.getByLabel("First message");
      const picker = screen.getByRole("combobox", "Runner profile");
      const start = screen.getByRole("button", "Start session");
      await message.focus();
      await browser.keyboard.type("Keep this message");
      await picker.tap();
      await screen.getByRole("option", "macOS 4 vCPU").tap();
      await message.focus();
      const before = await browser.evaluate(() => ({
        scrollY: window.scrollY,
        viewport: window.innerHeight,
      }));
      expect(before.viewport).toBe(520);
      await browser.evaluate(() => {
        const region = document.querySelector(
          '.new-session-form [aria-live="assertive"]',
        );
        if (region === null) throw new Error("missing live region");
        const announcements: string[] = [];
        Reflect.set(window, "sandcrewProfileAnnouncements", announcements);
        const observer = new MutationObserver(() => {
          const text = region.textContent?.trim() ?? "";
          if (text !== "" && announcements.at(-1) !== text) {
            announcements.push(text);
          }
        });
        observer.observe(region, {
          childList: true,
          characterData: true,
          subtree: true,
        });
        return null;
      });

      await refreshProfiles(browser, MACOS_PROFILE);
      await expect(
        screen.getByText(
          "The runner profile is no longer available. Choose another profile.",
        ),
      ).toBeVisible();
      await expect(message).toBeFocused();
      await expect(message).toHaveValue("Keep this message");
      await expect(picker).toHaveAttribute("aria-invalid", "true");
      await expect(picker).not.toContainText("macOS 4 vCPU");
      await expect(start).toBeDisabled();
      const pickerBox = await picker.boundingBox();
      expect(pickerBox).not.toBeNull();
      expect(pickerBox?.y ?? 0).toBeGreaterThan(520);
      const after = await browser.evaluate(() => ({
        scrollY: window.scrollY,
        viewport: window.innerHeight,
      }));
      expect(after.scrollY).toBe(before.scrollY);
      const announcement = browser.locator(
        '.new-session-form [aria-live="assertive"]',
      );
      await expect(announcement).toHaveText(ANNOUNCEMENT);
      const announcements = await browser.evaluate((): string[] => {
        const recorded = Reflect.get(window, "sandcrewProfileAnnouncements");
        return Array.isArray(recorded) ? (recorded as string[]) : [];
      });
      expect(announcements).toContain(ANNOUNCEMENT);

      await refreshProfiles(browser, null);
      await expect(picker).toContainText("macOS 4 vCPU");
      await expect(picker).not.toHaveAttribute("aria-invalid", "true");
      await expect(start).toBeEnabled();
      await expect(announcement).toHaveText("");
      await expect(message).toHaveValue("Keep this message");
      await expect(message).toBeFocused();
    });
  }
});

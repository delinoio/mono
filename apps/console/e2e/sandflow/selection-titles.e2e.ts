// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  LONG_SELECTIONS_KEY,
  SELECTION_EVENTS,
  SELECTION_PROFILE_IDS,
  SELECTION_PROFILE_NAMES,
  SELECTION_SAVES_KEY,
  SELECTION_STARTS_KEY,
} from "./run-fixture.ts";

const widths = [320, 520, 901, 1280] as const;

function readStored(key: string) {
  return JSON.parse(sessionStorage.getItem(key) ?? "[]") as string[];
}

describe("SandFlow long selector names", () => {
  for (const width of widths) {
    test(`keeps long runner and event selections inspectable at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await app.open("/");
      await browser.evaluate(
        ({ key }) => {
          sessionStorage.setItem(key, "true");
          localStorage.setItem(
            "delino.language.selection",
            JSON.stringify({ lang: "en", generation: Date.now() }),
          );
          return null;
        },
        { key: LONG_SELECTIONS_KEY },
      );
      await app.open("/orgs/acme/sandflow");
      await expect(browser.locator(".sandflow-root h1")).toHaveText(
        "Long selections",
      );

      const trigger = screen.getByRole("combobox", {
        name: "Triggers",
        exact: true,
      });
      await trigger.selectOption({ value: "event" });
      await expect(trigger).toHaveValue("event");
      const eventTitles: string[] = [
        (await trigger.getAttribute("title")) ?? "",
      ];
      await browser.evaluate(() => {
        if (document.activeElement instanceof HTMLElement) {
          document.activeElement.blur();
        }
        return null;
      });
      await screen.getByRole("button", { name: "Start run" }).tap();
      await expect
        .poll(() => browser.evaluate(readStored, SELECTION_STARTS_KEY))
        .toEqual([SELECTION_EVENTS[0]]);

      await screen.getByRole("button", { name: "Edit", exact: true }).tap();
      const profile = screen.getByRole("combobox", {
        name: "Linux runner profile",
        exact: true,
      });
      await expect(
        browser.locator(
          `.sandflow-root option[value="${SELECTION_PROFILE_IDS[0]}"]`,
        ),
      ).toBeAttached();
      await profile.selectOption({ value: SELECTION_PROFILE_IDS[0] });
      await expect(profile).toHaveValue(SELECTION_PROFILE_IDS[0]);
      const profileTitles: string[] = [
        (await profile.getAttribute("title")) ?? "",
      ];
      await browser.evaluate(() => {
        if (document.activeElement instanceof HTMLElement) {
          document.activeElement.blur();
        }
        return null;
      });
      await expect(profile).toHaveAttribute(
        "title",
        SELECTION_PROFILE_NAMES[0],
      );
      await screen.getByRole("button", { name: "Save", exact: true }).tap();
      await expect
        .poll(() => browser.evaluate(readStored, SELECTION_SAVES_KEY))
        .toEqual([SELECTION_PROFILE_IDS[0]]);
      await expect(
        screen.getByRole("button", { name: "Runs", exact: true }),
      ).toHaveAttribute("aria-pressed", "true");

      await expect(trigger).toHaveAttribute("title", "Select…");
      await expect
        .poll(() =>
          browser.evaluate(
            (value) =>
              Array.from(
                document.querySelectorAll<HTMLOptionElement>(
                  ".sandflow-root .start-form select option[value='event']",
                ),
              ).some((option) => option.textContent === value),
            `Event: ${SELECTION_EVENTS[1]}`,
          ),
        )
        .toBe(true);
      await trigger.selectOption({ value: "event" });
      await expect(trigger).toHaveValue("event");
      await expect(trigger).toHaveAttribute(
        "title",
        `Event: ${SELECTION_EVENTS[1]}`,
      );
      eventTitles.push((await trigger.getAttribute("title")) ?? "");
      await browser.evaluate(() => {
        if (document.activeElement instanceof HTMLElement) {
          document.activeElement.blur();
        }
        return null;
      });
      await screen.getByRole("button", { name: "Start run" }).tap();
      await expect
        .poll(() => browser.evaluate(readStored, SELECTION_STARTS_KEY))
        .toEqual([...SELECTION_EVENTS]);

      await screen.getByRole("button", { name: "Edit", exact: true }).tap();
      await expect(profile).toHaveValue(SELECTION_PROFILE_IDS[0]);
      await expect(profile).toHaveAttribute(
        "title",
        SELECTION_PROFILE_NAMES[0],
      );
      await profile.selectOption({ value: SELECTION_PROFILE_IDS[1] });
      await expect(profile).toHaveValue(SELECTION_PROFILE_IDS[1]);
      profileTitles.push((await profile.getAttribute("title")) ?? "");
      await browser.evaluate(() => {
        if (document.activeElement instanceof HTMLElement) {
          document.activeElement.blur();
        }
        return null;
      });
      await expect(profile).toHaveAttribute(
        "title",
        SELECTION_PROFILE_NAMES[1],
      );
      await screen.getByRole("button", { name: "Save", exact: true }).tap();
      await expect
        .poll(() => browser.evaluate(readStored, SELECTION_SAVES_KEY))
        .toEqual([...SELECTION_PROFILE_IDS]);

      expect(profileTitles).toEqual([...SELECTION_PROFILE_NAMES]);
      expect(eventTitles).toEqual(
        SELECTION_EVENTS.map((eventName) => `Event: ${eventName}`),
      );
      expect(profileTitles[0]!.slice(-1)).not.toBe(profileTitles[1]!.slice(-1));
      expect(eventTitles[0]!.endsWith(".test")).toBe(true);
      expect(eventTitles[1]!.endsWith(".prod")).toBe(true);
    });
  }
});

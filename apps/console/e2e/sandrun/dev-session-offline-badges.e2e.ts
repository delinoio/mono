// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  DEV_SESSION_OFFLINE_FIXTURE,
  OFFLINE_SESSION_LABEL,
} from "../../products/sandrun/e2e/dev-session-offline-fixture.ts";

function measureStatusBadges() {
  const card = document.querySelector(".data-card");
  const status = card?.querySelector(".data-card-status");
  const badges = Array.from(status?.querySelectorAll(".dui-badge") ?? []);
  if (!card || !status || badges.length !== 2) {
    throw new Error("Missing dev session status badges");
  }
  const cardBox = card.getBoundingClientRect();
  const boxes = badges.map((badge) => {
    const rect = badge.getBoundingClientRect();
    return {
      left: rect.left,
      right: rect.right,
      top: rect.top,
      width: rect.width,
      height: rect.height,
    };
  });
  return {
    viewportWidth: document.documentElement.clientWidth,
    documentWidth: document.documentElement.scrollWidth,
    cardLeft: cardBox.left,
    cardRight: cardBox.right,
    boxes,
    fitsCard: boxes.every(
      (box) =>
        box.width > 0 &&
        box.height > 0 &&
        box.left >= cardBox.left - 0.5 &&
        box.right <= cardBox.right + 0.5,
    ),
  };
}

describe("Dev session offline status badges", () => {
  test("stay inside narrow dev session cards in English and Spanish", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 640 });
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, DEV_SESSION_OFFLINE_FIXTURE);
    await app.open("/orgs/acme/sandrun/dev-sessions");

    const list = screen.getByRole("list", "Dev sessions");
    await expect(list.getByRole("listitem")).toHaveCount(1);
    await expect(list).toContainText(OFFLINE_SESSION_LABEL);
    await expect(list.getByText("Waiting to resume")).toBeVisible();
    await expect(list.getByText("Device offline")).toBeVisible();

    const english = await browser.evaluate(measureStatusBadges);
    expect(english.viewportWidth).toBe(320);
    expect(english.documentWidth).toBe(english.viewportWidth);
    expect(english.fitsCard).toBe(true);

    await screen.getByRole("button", "Account and language").tap();
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Español").tap();
    await expect(screen.getByRole("dialog", "Cuenta e idioma")).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(screen.getByRole("dialog", "Cuenta e idioma")).toBeHidden();
    const spanishList = screen.getByRole("list", "Sesiones de desarrollo");
    await expect(
      spanishList.getByText("En espera de reanudación"),
    ).toBeVisible();
    await expect(
      spanishList.getByText("Dispositivo sin conexión"),
    ).toBeVisible();

    const spanish = await browser.evaluate(measureStatusBadges);
    expect(spanish.documentWidth).toBe(spanish.viewportWidth);
    expect(spanish.fitsCard).toBe(true);
    await browser.reload();
    const reloaded = screen.getByRole("list", "Sesiones de desarrollo");
    await expect(reloaded.getByText("En espera de reanudación")).toBeVisible();
    await expect(reloaded.getByText("Dispositivo sin conexión")).toBeVisible();

    const reloadedSpanish = await browser.evaluate(measureStatusBadges);
    expect(reloadedSpanish.documentWidth).toBe(reloadedSpanish.viewportWidth);
    expect(reloadedSpanish.fitsCard).toBe(true);
    await app.screenshot("dev-session-offline-badges-es-320");
  });
});

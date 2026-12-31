// SPDX-License-Identifier: Apache-2.0

import { describe, test } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";

import { ACME, NORTHWIND, GLOBEX } from "./seed-data.ts";

describe("overview", () => {
  describe("manual linking", () => {
    useModuleFixture("sandrun");
    test("shows no devices after linking an unseeded OwnSand organization", async ({
      app,
      browser,
      screen,
    }) => {
      const ownsandOrganizationId = "0193a000-0000-7000-8000-00000000f036";
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/integrations`);

      await screen.getByRole("button", "Remove link").tap();
      const confirm = screen.getByRole(
        "alertdialog",
        "Remove the OwnSand link?",
      );
      await confirm.getByRole("button", "Remove link").tap();
      await waitForDialogExit(browser);
      await screen.getByRole("button", "Link OwnSand").tap();
      const link = screen.getByRole("dialog", "Link OwnSand");
      await expect(link.getByLabel("OwnSand organization ID")).toBeFocused();
      await browser.keyboard.type(ownsandOrganizationId);
      await link.getByLabel("OwnSand API key").tap();
      await browser.keyboard.type("osk_fixture");
      await link.getByRole("button", "Link", { exact: true }).tap();
      await expect(screen.getByText(ownsandOrganizationId)).toBeVisible();
      await waitForDialogExit(browser);

      // Open Overview for the first capacity request in this browser session.
      await screen.getByRole("link", "Overview", { exact: true }).tap();
      const pool = screen.getByRole("region", "Device pool");
      await expect(pool.getByText("No devices", { exact: true })).toBeVisible();
      await expect(pool.getByRole("table", "Devices")).toBeHidden();
    });

    test("guides an unlinked organization to integrations from the device pool", async ({
      app,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${GLOBEX}`);

      const pool = screen.getByRole("region", "Device pool");
      const integrations = pool.getByRole("link", "Go to integrations");
      await expect(pool).toContainText(
        "An admin must link an OwnSand organization",
      );
      await expect(pool.getByRole("alert")).toBeHidden();
      await expect(pool.getByRole("button", "Try again")).toBeHidden();
      await expect(integrations).toHaveAttribute(
        "href",
        `/orgs/${GLOBEX}/integrations`,
      );
      await integrations.tap();
      await expect(
        screen.getByRole("heading", "Integrations", { level: 1 }),
      ).toBeVisible();
    });
  });

  test("shows the live queue and the device pool", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun");

    await expect(
      screen.getByRole("heading", "Overview", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("status", "Queue updates")).toContainText(
      "Live",
    );
    await expect(screen.getByText("Live")).toHaveAttribute(
      "data-variant",
      "success",
    );
    await expect(screen.getByRole("table", "Waiting requests")).toContainText(
      "GitHub job",
    );
    const waitingKinds = await browser.evaluate(() =>
      Array.from(
        document.querySelectorAll(
          'table[aria-label="Waiting requests"] tbody td:nth-child(3)',
        ),
        (cell) => cell.textContent,
      ),
    );
    expect(waitingKinds).toEqual(["GitHub job", "Dev session"]);
    await expect(screen.getByRole("table", "Devices")).toContainText(
      "build-box",
    );
  });

  describe("manual links and UUID routes", () => {
    useModuleFixture("sandrun");
    test("cancels a request and opens a fresh live queue from an uppercase UUID route", async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      const path = `/orgs/${ACME.toUpperCase()}`;
      await app.open(path);
      const status = screen.getByRole("status", "Queue updates");
      const queue = screen.getByRole("table", "Waiting requests");
      await expect(status).toContainText("Live");
      await expect(queue).toContainText("GitHub job");

      await screen.getByRole("link", "Requests").tap();
      await expect(browser).toHaveURL(`${path}/requests`);
      const job = screen
        .getByRole("table", "Requests")
        .getByRole("row")
        .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
      await job.getByRole("button", "Cancel").tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Cancel request acme-robotics/firmware · test (ubuntu) (${MOCK_IDS.queuedJob})?`,
      );
      await dialog.getByRole("button", "Cancel request").tap();
      await expect(dialog).toBeHidden();
      await expect(job).toBeHidden();
      await waitForDialogExit(browser);

      await screen.getByRole("link", "Overview").tap();
      await expect(browser).toHaveURL(path);
      await expect(status).toContainText("Live");
      await expect(queue).toContainText("Dev session");
      await expect(queue).not.toContainText("GitHub job");
      await app.screenshot("organization-uppercase-uuid-live-queue");
    });

    test("an invalid OwnSand link shows the dispatch banner", async ({
      app,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${NORTHWIND}/requests`);

      await expect(screen.getByRole("alert", "OwnSand link")).toContainText(
        "Runners are not starting",
      );
      await expect(
        screen.getByRole("link", "Go to integrations"),
      ).toHaveAttribute("href", `/orgs/${NORTHWIND}/integrations`);
    });
  });
});

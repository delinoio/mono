// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

describe("GitHub setup visit", () => {
  for (const outcome of [
    "active success",
    "late success",
    "late failure",
  ] as const) {
    test(outcome, async ({ app, browser, screen }) => {
      const integrations = `/orgs/${MOCK_IDS.globex}/integrations`;
      const installation = screen.getByText("github-org-51000001", {
        exact: false,
      });
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
      await app.open("/github-setup-visit-fixture.html");
      await expect(screen.getByRole("button", "Connect GitHub")).toBeVisible();
      await expect(
        screen.getByText("No GitHub organization is connected"),
      ).toBeVisible();

      await browser.evaluate(() => {
        window.history.pushState(
          null,
          "",
          "/github/setup?installation_id=51000001&code=e2e_code&state=mock-state",
        );
        window.dispatchEvent(new PopStateEvent("popstate"));
        return null;
      });
      await screen.getByRole("combobox", "SandRun organization").tap();
      await screen.getByRole("option", "Globex (admin)").tap();
      await screen.getByRole("button", "Link installation").tap();
      await expect
        .poll(() => browser.evaluate(() => window.githubSetupVisit.linkCalls))
        .toBe(1);

      const length = await browser.evaluate((returnToSetup) => {
        if (returnToSetup) {
          // Both transitions occur in one browser task.
          window.history.pushState(null, "", "/");
          window.dispatchEvent(new PopStateEvent("popstate"));
          window.history.pushState(
            { entry: "returned setup" },
            "",
            "/github/setup#returned",
          );
          window.dispatchEvent(new PopStateEvent("popstate"));
        }
        return window.history.length;
      }, outcome !== "active success");

      await browser.evaluate((fail) => {
        window.githubSetupVisit.release(fail);
        return null;
      }, outcome === "late failure");
      await expect
        .poll(() =>
          browser.evaluate(() => window.githubSetupVisit.linkStatus() ?? null),
        )
        .toBe(outcome === "late failure" ? "error" : "success");

      if (outcome === "active success") {
        await expect(browser).toHaveURL(integrations);
        await expect(installation).toBeVisible();
      } else {
        await expect(browser).toHaveURL("/github/setup#returned");
        await expect(
          screen.getByText("has no GitHub installation details", {
            exact: false,
          }),
        ).toBeVisible();
        await expect(screen.getByText("Previous callback failed")).toBeHidden();
        expect(await browser.evaluate(() => window.history.state)).toEqual({
          entry: "returned setup",
        });
      }
      expect(await browser.evaluate(() => window.history.length)).toBe(length);
      expect(
        await browser.evaluate(() => window.githubSetupVisit.linkCalls),
      ).toBe(1);
      await app.screenshot(`github-setup-${outcome.replace(" ", "-")}`);

      if (outcome === "late success") {
        await browser.evaluate((path) => {
          window.history.pushState(null, "", path);
          window.dispatchEvent(new PopStateEvent("popstate"));
          return null;
        }, integrations);
        await expect(installation).toBeVisible();
        await app.screenshot("github-setup-late-success-refreshed");
      }
    });
  }
});

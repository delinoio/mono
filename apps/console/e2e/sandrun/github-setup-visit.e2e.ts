// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { expect } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-sandrun/src/mock/mock-api.ts";

useModuleFixture("sandrun");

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
      // The callback values go through a direct transport call, so the shared
      // mutation cache stays empty.
      expect(
        await browser.evaluate(() => window.githubSetupVisit.linkCacheSize()),
      ).toBe(0);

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

  for (const scenario of [
    "issuer ineligible",
    "issuer selected",
    "no selection",
  ] as const) {
    test(`requires confirmation after eligibility shrinks with ${scenario}`, async ({
      app,
      browser,
      screen,
    }) => {
      const picker = screen.getByRole("combobox", "SandRun organization");
      const submit = screen.getByRole("button", "Link installation");
      const issuer = screen.getByRole("option", "Globex (admin)");
      const other = screen.getByRole("option", "Acme Robotics (owner)");
      const issuerLostEligibility = scenario === "issuer ineligible";
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
      await app.open("/github-setup-visit-fixture.html");
      await expect(screen.getByRole("button", "Connect GitHub")).toBeVisible();
      await browser.evaluate(async () => {
        await window.githubSetupVisit.openIssuedCallback();
        return null;
      });
      await picker.tap();
      await expect(issuer).toBeVisible();
      await expect(other).toBeVisible();
      if (scenario === "no selection") {
        await browser.keyboard.press("Escape");
      } else {
        await issuer.tap();
      }

      async function refreshEligibility(ineligibleId: string | null) {
        await browser.evaluate(async (id) => {
          Object.defineProperty(document, "visibilityState", {
            configurable: true,
            value: "hidden",
          });
          window.dispatchEvent(new Event("visibilitychange"));
          await window.githubSetupVisit.changeEligibility(id);
          Reflect.deleteProperty(document, "visibilityState");
          window.dispatchEvent(new Event("visibilitychange"));
          return null;
        }, ineligibleId);
      }

      await refreshEligibility(
        issuerLostEligibility ? MOCK_IDS.globex : MOCK_IDS.acme,
      );
      await picker.tap();
      await expect(issuerLostEligibility ? issuer : other).toBeHidden();
      await expect(issuerLostEligibility ? other : issuer).toBeVisible();
      expect(
        await browser.evaluate(() => window.githubSetupVisit.linkCalls),
      ).toBe(0);
      await expect(
        screen.getByText("The installation link works only once", {
          exact: false,
        }),
      ).toBeHidden();
      await app.screenshot(
        `github-setup-shrunk-${scenario.replaceAll(" ", "-")}`,
      );
      await browser.keyboard.press("Escape");

      if (scenario === "issuer selected") {
        await expect(picker).toContainText("Globex (admin)");
        await expect(submit).toBeEnabled();
      } else {
        await expect(submit).toBeDisabled();
        if (issuerLostEligibility) {
          await refreshEligibility(null);
          await picker.tap();
          await expect(issuer).toBeVisible();
          expect(
            await browser.evaluate(() => window.githubSetupVisit.linkCalls),
          ).toBe(0);
          await app.screenshot("github-setup-issuer-returned");
        } else {
          await picker.tap();
        }
        await issuer.tap();
      }

      await browser.evaluate(() => {
        window.githubSetupVisit.release(false);
        return null;
      });
      await submit.tap();
      await expect(browser).toHaveURL(`/orgs/${MOCK_IDS.globex}/integrations`);
      await expect(
        screen.getByText("github-org-51000001", { exact: false }),
      ).toBeVisible();
      expect(
        await browser.evaluate(() => window.githubSetupVisit.linkCalls),
      ).toBe(1);
    });
  }
  for (const outcome of ["fresh list", "failed refresh"] as const) {
    test(`links only after the visit's own list loads with ${outcome}`, async ({
      app,
      browser,
      screen,
    }) => {
      const list = () =>
        browser.evaluate(() => window.githubSetupVisit.listCalls);
      const links = () =>
        browser.evaluate(() => window.githubSetupVisit.linkCalls);
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
      await app.open("/github-setup-visit-fixture.html");
      await expect(screen.getByRole("button", "Connect GitHub")).toBeVisible();

      // The cached list shows only Acme Robotics as eligible. The list that the
      // setup visit requests shows only Globex, the organization that started
      // setup. The shared cache stays fresh, so the visit must refresh it.
      await browser.evaluate(() => {
        window.history.pushState(null, "", "/");
        window.dispatchEvent(new PopStateEvent("popstate"));
        return null;
      });
      // Seed only after the Organizations page subscribes. An earlier refetch
      // can be canceled when the outgoing page drops its observer.
      await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
      await browser.evaluate(async (acme) => {
        window.githubSetupVisit.showOnlyOrganizations([acme]);
        await window.githubSetupVisit.refreshOrganizations();
        return null;
      }, MOCK_IDS.acme);
      // A canceled or failed seed keeps the original list, so check the shared
      // cache entry before the visit starts.
      await expect
        .poll(() =>
          browser.evaluate(() =>
            window.githubSetupVisit.organizationsCacheState(),
          ),
        )
        .toEqual({
          status: "success",
          fetchStatus: "idle",
          organizations: [
            { organizationId: MOCK_IDS.acme, callerRole: Role.OWNER },
          ],
        });
      const callsBeforeVisit = await list();
      await browser.evaluate(async (globex) => {
        window.githubSetupVisit.showOnlyOrganizations([globex]);
        window.githubSetupVisit.holdOrganizationList();
        await window.githubSetupVisit.openIssuedCallback();
        return null;
      }, MOCK_IDS.globex);
      // React strict mode can start the request twice, so require at least one.
      await expect.poll(list).toBeGreaterThan(callsBeforeVisit);
      await expect(
        screen.getByRole("status", "Loading your organizations"),
      ).toBeVisible();
      await expect(
        screen.getByText("Only an owner or admin", { exact: false }),
      ).toBeHidden();
      expect(await links()).toBe(0);
      await app.screenshot(
        `github-setup-fresh-list-held-${outcome.replace(" ", "-")}`,
      );

      await browser.evaluate((fail) => {
        window.githubSetupVisit.release(false);
        window.githubSetupVisit.releaseOrganizationList(fail);
        return null;
      }, outcome === "failed refresh");
      if (outcome === "failed refresh") {
        await expect(
          screen.getByText("The last refresh failed", { exact: false }),
        ).toBeVisible();
        expect(await links()).toBe(0);
        await app.screenshot("github-setup-fresh-list-failed");
        await screen.getByRole("button", "Try again").tap();
      }
      await expect(browser).toHaveURL(`/orgs/${MOCK_IDS.globex}/integrations`);
      await expect(
        screen.getByText("github-org-51000001", { exact: false }),
      ).toBeVisible();
      expect(await links()).toBe(1);
    });
  }
});

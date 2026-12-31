// SPDX-License-Identifier: Apache-2.0

import { describe, test } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";
import { Code } from "@connectrpc/connect";
import {
  SETUP_GUIDANCE_FIXTURE,
  SetupGitHubRefresh,
} from "../../products/sandrun/e2e/setup-guidance-fixture.ts";

import { NORTHWIND } from "./seed-data.ts";

describe("setup with an invalid OwnSand link", () => {
  useModuleFixture("sandrun");
  const organizationPath = `/orgs/${NORTHWIND}`;
  const integrationsPath = `${organizationPath}/integrations`;

  test("keeps OwnSand incomplete on Overview", async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(organizationPath);

    const checklist = screen.getByRole("region", "Set up SandRun");
    const ownSandStep = checklist.getByRole("listitem").filter({
      hasText: "Link OwnSand",
    });
    await expect(ownSandStep).toHaveAttribute("data-done", "false");
    await expect(
      ownSandStep.getByRole("link", "Replace OwnSand API key"),
    ).toHaveAttribute("href", integrationsPath);
    await app.screenshot("invalid-ownsand-overview");
  });

  for (const error of [Code.NotFound, Code.PermissionDenied]) {
    test(`hides stale OwnSand setup guidance after ${Code[error]}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "link-refresh");
        return null;
      }, SETUP_GUIDANCE_FIXTURE);
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(organizationPath);

      const checklist = screen.getByRole("region", "Set up SandRun");
      const banner = screen.getByRole("alert", "OwnSand link");
      const pool = screen.getByRole("region", "Device pool");
      const replaceKey = "Replace OwnSand API key";
      await expect(checklist.getByRole("link", replaceKey)).toBeVisible();
      await expect(banner).toBeVisible();

      await browser.evaluate((code) => {
        window.sandrunSetupLinkRefreshFixture!.setLinkError(code);
        // Age the cached lookup and trigger React Query's tab-focus refresh.
        const now = Date.now;
        Date.now = () => now() + 10_001;
        Object.defineProperty(document, "visibilityState", {
          configurable: true,
          value: "hidden",
        });
        window.dispatchEvent(new Event("visibilitychange"));
        Reflect.deleteProperty(document, "visibilityState");
        window.dispatchEvent(new Event("visibilitychange"));
        return null;
      }, error);

      const poolError = pool.getByRole("alert");
      await expect(poolError).toContainText("Could not load the OwnSand link.");
      await expect(checklist).toBeHidden();
      await expect(banner).toBeHidden();
      await app.screenshot(`ownsand-${Code[error]}-overview`);

      await screen.getByRole("link", "Runners").tap();
      await expect(
        screen.getByText("Runners start to handle waiting requests", {
          exact: false,
        }),
      ).toBeVisible();
      await expect(screen.getByRole("link", replaceKey)).toBeHidden();
      await expect(banner).toBeHidden();
      await app.screenshot(`ownsand-${Code[error]}-runners`);

      await screen.getByRole("link", "Overview").tap();
      await expect(poolError).toBeVisible();
      await browser.evaluate(() => {
        window.sandrunSetupLinkRefreshFixture!.setLinkError();
        return null;
      });
      await pool.getByRole("button", "Try again").tap();

      await expect(poolError).toBeHidden();
      await expect(checklist.getByRole("link", replaceKey)).toBeVisible();
      await expect(banner).toBeVisible();
      await app.screenshot(`ownsand-${Code[error]}-recovered`);

      await screen.getByRole("link", "Runners").tap();
      await expect(screen.getByRole("link", replaceKey)).toBeVisible();
    });
  }

  test("opens the organization's Integrations from empty Runners", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`${organizationPath}/runners`);

    await expect(screen.getByText("No runners match")).toBeVisible();
    const action = screen.getByRole("link", "Replace OwnSand API key");
    await expect(action).toBeVisible();
    await app.screenshot("invalid-ownsand-runners");
    await action.tap();

    await expect(browser).toHaveURL(integrationsPath);
    await expect(
      screen.getByRole("heading", "Integrations", { level: 1 }),
    ).toBeVisible();
  });
});

describe("setup with inactive GitHub installations", () => {
  const organizationPath = "/orgs/acme/sandrun";
  const workSource = "Connect GitHub for Actions";
  const runnerProfile = "Create a runner profile";

  for (const [mode, nextAction, destination] of [
    ["inactive-github", workSource, "integrations"],
    ["inactive-github-with-profile", undefined, undefined],
    ["active-github-continuation", runnerProfile, "profiles"],
    ["failed-github-continuation", undefined, undefined],
  ] as const) {
    test(`shows shared setup guidance for ${mode}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ({ key, mode }) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        { key: SETUP_GUIDANCE_FIXTURE, mode },
      );
      await app.open(organizationPath);

      const checklist = screen.getByRole("region", "Set up SandRun");
      await expect(
        screen.getByRole("heading", "Overview", { level: 1 }),
      ).toBeVisible();
      if (nextAction !== undefined) {
        await expect(checklist.getByRole("link", nextAction)).toHaveAttribute(
          "href",
          `${organizationPath}/${destination}`,
        );
      } else {
        await expect(checklist).toBeHidden();
      }
      await app.screenshot(`setup-${mode}-overview`);

      await screen.getByRole("link", "Runners").tap();
      await expect(screen.getByText("No runners match")).toBeVisible();
      if (nextAction !== undefined) {
        await expect(screen.getByRole("link", nextAction)).toHaveAttribute(
          "href",
          `${organizationPath}/${destination}`,
        );
      } else {
        await expect(
          screen.getByText("Runners start to handle waiting requests", {
            exact: false,
          }),
        ).toBeVisible();
      }
      await app.screenshot(`setup-${mode}-runners`);

      if (mode === "inactive-github") {
        await screen.getByRole("link", workSource).tap();
        await expect(browser).toHaveURL(`${organizationPath}/integrations`);
        const installations = screen.getByRole("list", "GitHub installations");
        const suspended = installations
          .getByRole("listitem")
          .filter({ hasText: "github-first-page · Suspended" });
        await expect(suspended.getByRole("button", "Unlink")).toBeVisible();
        await screen.getByRole("button", "Show more").tap();
        const deleted = installations
          .getByRole("listitem")
          .filter({ hasText: "github-second-page · Deleted" });
        await expect(deleted.getByRole("button", "Unlink")).toBeVisible();
        await app.screenshot("setup-inactive-github-integrations");
      }
    });
  }
});

describe("setup after a lookup fails to refresh", () => {
  const lookups = [
    { method: "ListGitHubInstallations", name: "github" },
    { method: "ListRunnerProfiles", name: "profiles" },
  ] as const;
  const failures = [
    { code: Code.Internal, name: "transient" },
    { code: Code.PermissionDenied, name: "terminal" },
  ] as const;

  for (const mode of Object.values(SetupGitHubRefresh)) {
    for (const lookup of lookups) {
      for (const failure of failures) {
        const action =
          mode === SetupGitHubRefresh.Empty
            ? "Connect GitHub for Actions"
            : "Create a runner profile";
        const hidden =
          failure.name === "terminal" &&
          // The work-source step in Empty mode does not depend on profiles.
          ((lookup.method === "ListRunnerProfiles" &&
            mode !== SetupGitHubRefresh.Empty) ||
            lookup.method === "ListGitHubInstallations");
        test(`${hidden ? "hides" : "keeps"} guidance after a ${failure.name} ${lookup.name} refresh error for ${mode}`, async ({
          app,
          browser,
          screen,
        }) => {
          await app.open("/");
          await browser.evaluate(
            ({ key, mode }) => {
              sessionStorage.setItem(key, mode);
              return null;
            },
            { key: SETUP_GUIDANCE_FIXTURE, mode },
          );
          await app.open("/orgs/acme/sandrun");

          const checklist = screen.getByRole("region", "Set up SandRun");
          await expect(checklist.getByRole("link", action)).toBeVisible();
          await app.screenshot(`setup-${mode}-${lookup.name}-before`);

          await browser.evaluate(
            ({ code, method }) => {
              window.sandrunSetupGitHubRefreshFixture!.refresh(
                true,
                code,
                method,
              );
              return null;
            },
            { code: failure.code, method: lookup.method },
          );
          await expect
            .poll(() =>
              browser.evaluate(() =>
                window.sandrunSetupGitHubRefreshFixture!.failedScans(),
              ),
            )
            .toBeGreaterThan(0);
          if (hidden) {
            await expect(checklist).toBeHidden();
          } else {
            await expect(checklist.getByRole("link", action)).toBeVisible();
          }
          if (
            mode === SetupGitHubRefresh.Empty &&
            lookup.method === "ListRunnerProfiles"
          ) {
            const profileStep = checklist.getByText("Create a runner profile");
            if (failure.name === "terminal") {
              await expect(profileStep).toBeHidden();
            } else {
              await expect(profileStep).toBeVisible();
            }
          }
          await app.screenshot(
            `setup-${mode}-${lookup.name}-${failure.name}-overview`,
          );

          await screen.getByRole("link", "Runners").tap();
          const emptyAction = screen.getByRole("link", action);
          if (hidden) {
            await expect(
              screen.getByText("Runners start to handle waiting requests", {
                exact: false,
              }),
            ).toBeVisible();
            await expect(emptyAction).toBeHidden();
          } else {
            await expect(emptyAction).toBeVisible();
          }
          await app.screenshot(
            `setup-${mode}-${lookup.name}-${failure.name}-runners`,
          );

          if (hidden) {
            await browser.evaluate(
              ({ method }) => {
                window.sandrunSetupGitHubRefreshFixture!.refresh(
                  false,
                  undefined,
                  method,
                );
                return null;
              },
              { method: lookup.method },
            );
            await expect(emptyAction).toBeVisible();
            await screen.getByRole("link", "Overview").tap();
            await expect(checklist.getByRole("link", action)).toBeVisible();
            await app.screenshot(`setup-${mode}-${lookup.name}-recovered`);
          }
        });
      }
    }
  }
});

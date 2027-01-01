// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, test } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { isUuidV7 } from "sandrun-sdk";
import {
  ORGANIZATION_CREATION_FIXTURE,
  OrganizationCreationMode,
} from "../../products/sandrun/e2e/organization-creation-fixture.ts";
import { OMIT_ORGANIZATION_FIXTURE } from "../../products/sandrun/e2e/organization-response-fixture.ts";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";
import { DISPLAY_NAME_FIXTURE } from "../../products/sandrun/e2e/display-name-fixture.ts";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";
import {
  OWN_SAND_CAPACITY_FIXTURE,
  REPLACEMENT_DEVICE,
  REPLACEMENT_ORG,
} from "../../products/sandrun/e2e/ownsand-capacity-fixture.ts";
import { ACME_UUID_SPELLINGS } from "../../products/sandrun/e2e/organization-switcher-fixture.ts";
import {
  HOLD_SETTINGS_UPDATE,
  STALE_READ_AFTER_SETTINGS_UPDATE,
} from "../../products/sandrun/e2e/settings-mock.ts";

import { ACME, NORTHWIND, GLOBEX, UNKNOWN_ORG } from "./seed-data.ts";

describe("capacity after changing the OwnSand link", () => {
  useModuleFixture("sandrun");
  for (const result of ["device", "error"] as const) {
    test(`loads replacement capacity with result: ${result}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "enabled");
        return null;
      }, OWN_SAND_CAPACITY_FIXTURE);
      await screen.getByRole("button", "Sign in with Delino").tap();
      await screen.getByRole("link", "Northwind Labs Member").tap();
      const pool = screen.getByRole("region", "Device pool");
      await expect(pool.getByText("northwind-build-box")).toBeVisible();

      const switcher = screen.getByRole("combobox", "Organization");
      await switcher.tap();
      await screen.getByRole("option", "Acme Robotics").tap();
      await expect(pool.getByText("build-box", { exact: true })).toBeVisible();
      const integrations = screen.getByRole("link", "Integrations", {
        exact: true,
      });
      const overview = screen.getByRole("link", "Overview", { exact: true });
      const runners = screen.getByRole("link", "Runners", { exact: true });
      const acmeLinkId = () =>
        browser.evaluate(
          () => window.sandrunOwnSandCapacityFixture!.acmeLinkId() ?? null,
        );
      expect(await acmeLinkId()).toBe(MOCK_IDS.ownsandAcmeLink);

      await integrations.tap();
      await screen.getByRole("button", "Remove link").tap();
      const confirm = screen.getByRole(
        "alertdialog",
        "Remove the OwnSand link?",
      );
      await confirm.getByRole("button", "Remove link").tap();
      await expect(screen.getByRole("button", "Link OwnSand")).toBeVisible();
      await waitForDialogExit(browser);
      expect(await acmeLinkId()).toBeNull();
      await overview.tap();
      await expect(pool.getByText("OwnSand link required")).toBeVisible();

      await integrations.tap();
      await screen.getByRole("button", "Link OwnSand").tap();
      const link = screen.getByRole("dialog", "Link OwnSand");
      await link.getByLabel("OwnSand organization ID").fill(REPLACEMENT_ORG);
      await link.getByLabel("OwnSand API key").fill("osk_capacity_fixture");
      await link.getByRole("button", "Link", { exact: true }).tap();
      await expect(link).toBeHidden();
      await waitForDialogExit(browser);
      const replacementLinkId = await acmeLinkId();
      expect(isUuidV7(replacementLinkId!)).toBe(true);
      expect(replacementLinkId).not.toBe(MOCK_IDS.ownsandAcmeLink);

      await overview.tap();
      await expect(
        pool.getByRole("status", "Loading the device pool"),
      ).toBeVisible();
      await expect(pool.getByText("build-box", { exact: true })).toHaveCount(0);
      await app.screenshot(`relinked-overview-pending-${result}`);
      await runners.tap();
      const table = screen.getByRole("table", "Runners");
      await expect(table.getByText("0193a000…00d1").first()).toBeVisible();
      await expect(table.getByText("build-box", { exact: true })).toHaveCount(
        0,
      );
      await app.screenshot(`relinked-runners-pending-${result}`);
      await overview.tap();
      await expect(
        pool.getByRole("status", "Loading the device pool"),
      ).toBeVisible();
      await expect
        .poll(() =>
          browser.evaluate(
            () =>
              window.sandrunOwnSandCapacityFixture!.capacityReads.replacement,
          ),
        )
        .toBeGreaterThan(0);
      await browser.evaluate((value) => {
        window.sandrunOwnSandCapacityFixture!.releaseCapacity(value);
        return null;
      }, result);
      await expect(
        pool.getByRole("link", "Manage devices in OwnSand"),
      ).toHaveAttribute(
        "href",
        `https://console.delino.io/orgs/${REPLACEMENT_ORG}/ownsand/devices`,
      );

      if (result === "device") {
        await expect(
          pool.getByText(REPLACEMENT_DEVICE, { exact: true }),
        ).toBeVisible();
        await app.screenshot("relinked-overview-replacement-pool");
        // The relink must reset only this organization's capacity. Northwind's
        // entry can be stale by now and refetch, so hold every new read: the
        // pool then shows Northwind's devices only if the cache kept them.
        await browser.evaluate(() => {
          window.sandrunOwnSandCapacityFixture!.holdCapacityReads();
          return null;
        });
        await switcher.tap();
        await screen.getByRole("option", "Northwind Labs").tap();
        await expect(pool.getByText("northwind-build-box")).toBeVisible();
        await expect(
          pool.getByRole("status", "Loading the device pool"),
        ).toHaveCount(0);
      } else {
        const retry = pool.getByRole(
          "button",
          "Try again to load the device pool",
        );
        await expect(retry).toBeVisible();
        await expect(retry).toHaveText("Try again");
        await expect(pool.getByText("build-box", { exact: true })).toHaveCount(
          0,
        );
        await app.screenshot("relinked-overview-capacity-error");
        await runners.tap();
        await expect(table.getByText("0193a000…00d1").first()).toBeVisible();
        await expect(table.getByText("build-box", { exact: true })).toHaveCount(
          0,
        );
        await overview.tap();
        const loading = pool.getByRole("status", "Loading the device pool");
        await expect(loading).toBeVisible();
        await browser.evaluate(() => {
          window.sandrunOwnSandCapacityFixture!.releaseCapacity("error");
          return null;
        });
        await expect(retry).toBeVisible();
        await retry.tap();
        await expect(loading).toBeVisible();
        await browser.evaluate(() => {
          window.sandrunOwnSandCapacityFixture!.releaseCapacity("empty");
          return null;
        });
        await expect(
          pool.getByText("No devices", { exact: true }),
        ).toBeVisible();
        await app.screenshot("relinked-overview-empty-after-retry");
      }
    });
  }

  test("shows the key replacement guidance after capacity rejects the API key", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, OWN_SAND_CAPACITY_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    const pool = screen.getByRole("region", "Device pool");
    await expect(pool.getByText("build-box", { exact: true })).toBeVisible();

    await browser.evaluate(() => {
      window.sandrunOwnSandCapacityFixture!.rejectApiKey();
      return null;
    });
    // Replacing the key resets the cached capacity, so the next Overview visit
    // reads it again and meets the rejection.
    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    await screen.getByRole("button", "Replace API key").tap();
    const replace = screen.getByRole("dialog", "Replace the API key");
    await replace.getByLabel("OwnSand API key").fill("osk_rejected_fixture");
    await replace.getByRole("button", "Replace key").tap();
    await expect(replace).toBeHidden();
    await waitForDialogExit(browser);
    // Replacing the key updates the existing link, so its ID does not change.
    expect(
      await browser.evaluate(
        () => window.sandrunOwnSandCapacityFixture!.acmeLinkId() ?? null,
      ),
    ).toBe(MOCK_IDS.ownsandAcmeLink);
    await screen.getByRole("link", "Overview", { exact: true }).tap();
    await expect(pool.getByRole("link", "Go to integrations")).toBeVisible();
    await expect(
      pool.getByRole("button", "Try again to load the device pool"),
    ).toHaveCount(0);
    await app.screenshot("capacity-rejected-key-guidance");
    const reads = await browser.evaluate(
      () => window.sandrunOwnSandCapacityFixture!.capacityReads.acme,
    );
    await new Promise((resolve) => setTimeout(resolve, 500));
    expect(
      await browser.evaluate(
        () => window.sandrunOwnSandCapacityFixture!.capacityReads.acme,
      ),
    ).toBe(reads);
  });

  test("keeps the current capacity after a rejected removal", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, OWN_SAND_CAPACITY_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    const pool = screen.getByRole("region", "Device pool");
    await expect(pool.getByText("build-box", { exact: true })).toBeVisible();

    await browser.evaluate(() => {
      window.sandrunOwnSandCapacityFixture!.rejectNextRemoval();
      return null;
    });
    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    await screen.getByRole("button", "Remove link").tap();
    const confirm = screen.getByRole("alertdialog", "Remove the OwnSand link?");
    await confirm.getByRole("button", "Remove link").tap();
    await expect(confirm.getByRole("alert")).toBeVisible();
    await app.screenshot("rejected-removal");
    await confirm.getByRole("button", "Cancel").tap();

    // A stale entry can refetch here, so hold every new read: the pool then
    // shows the current devices only if the rejected removal kept the cache.
    await browser.evaluate(() => {
      window.sandrunOwnSandCapacityFixture!.holdCapacityReads();
      return null;
    });
    await waitForDialogExit(browser);
    await screen.getByRole("link", "Overview", { exact: true }).tap();
    await expect(pool.getByText("build-box", { exact: true })).toBeVisible();
    await expect(
      pool.getByRole("status", "Loading the device pool"),
    ).toHaveCount(0);
  });
});

describe("member management identity", () => {
  useModuleFixture("sandrun");
  test("requires a known caller ID to manage another member", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/leave-organization-fixture.html?role=admin");

    const roster = screen.getByRole("list", "Members");
    const roleControls = roster.getByRole("combobox");
    const removeControls = roster.getByRole("button", "Remove", {
      exact: true,
    });
    const leave = screen.getByRole("button", "Leave organization");
    const peer = roster.getByRole("listitem").filter({ hasText: "Lin Chen" });
    const dialog = screen.getByRole(
      "alertdialog",
      "Remove Lin Chen (mock-user-lin)?",
    );
    const setCaller = (value: string) =>
      browser.evaluate((detail) => {
        window.dispatchEvent(new CustomEvent("sandrun-e2e-caller", { detail }));
        return null;
      }, value);

    await expect(roster).toContainText("Mina Kim");
    await expect(roster).toContainText("Ada Park");
    await expect(peer).toBeVisible();
    await expect(roleControls).toHaveCount(0);
    await expect(removeControls).toHaveCount(0);
    await expect(leave).toHaveCount(0);
    await app.screenshot("member-management-without-caller-id");

    await setCaller("resolved");
    await expect(leave).toBeVisible();
    await expect(roleControls).toHaveCount(1);
    await expect(peer.getByRole("combobox", "Role of Lin Chen")).toBeVisible();
    await expect(removeControls).toHaveCount(1);
    await app.screenshot("member-management-with-caller-id");
    await peer.getByRole("button", "Remove", { exact: true }).tap();
    await expect(dialog.getByRole("button", "Remove member")).toBeEnabled();

    await setCaller("");
    await expect(dialog).toBeHidden();
    await expect(roster).toContainText("Mina Kim");
    await expect(peer).toBeVisible();
    await expect(roleControls).toHaveCount(0);
    await expect(removeControls).toHaveCount(0);
    await expect(leave).toHaveCount(0);
    await expect(browser.locator("body")).toHaveAttribute(
      "data-leave-requests",
      "0",
    );
    await expect(browser).toHaveURL(`/orgs/${GLOBEX}/members`);
    await waitForDialogExit(browser);

    await setCaller("resolved");
    await expect(peer.getByRole("button", "Remove")).toBeVisible();
    await expect(dialog).toHaveCount(0);
  });
});

describe("leave organization confirmation", () => {
  useModuleFixture("sandrun");
  const fixture = "/leave-organization-fixture.html";
  const membersPath = `/orgs/${NORTHWIND}/members`;
  const action = "Leave organization";

  test("requires a fresh confirmation after the caller ID disappears", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(fixture);

    const roster = screen.getByRole("list", "Members");
    const leave = screen.getByRole("button", action);
    const dialog = screen.getByRole("alertdialog", "Leave this organization?");
    const confirm = dialog.getByRole("button", action);
    const body = browser.locator("body");
    await expect(roster).toContainText("Mina Kim");
    await expect(leave).toHaveCount(0);
    await expect(body).toHaveAttribute("data-leave-requests", "0");
    await app.screenshot("members-without-caller-id");

    await browser.evaluate(() => {
      return window.dispatchEvent(
        new CustomEvent("sandrun-e2e-caller", { detail: "resolved" }),
      );
    });
    await leave.tap();
    await expect(dialog).toBeVisible();

    await browser.evaluate(() => {
      return window.dispatchEvent(
        new CustomEvent("sandrun-e2e-caller", { detail: "missing" }),
      );
    });

    await expect(dialog).toBeHidden();
    await expect(browser).toHaveURL(membersPath);
    await expect(roster).toContainText("Mina Kim");
    await expect(leave).toHaveCount(0);
    await expect(body).toHaveAttribute("data-leave-requests", "0");
    await expect(body).toHaveAttribute("data-roster-reads", "1");
    await expect(body).toHaveAttribute("data-organization-reads", "1");

    await browser.evaluate(() => {
      return window.dispatchEvent(
        new CustomEvent("sandrun-e2e-caller", { detail: "resolved" }),
      );
    });
    await expect(leave).toBeVisible();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await leave.tap();
    await confirm.tap();
    await expect(body).toHaveAttribute("data-leave-requests", "1");
    await expect(body).toHaveAttribute("data-leave-organization-id", NORTHWIND);
    await expect(body).toHaveAttribute("data-leave-user-id", "mock-user-owner");

    await browser.evaluate(() => {
      return window.dispatchEvent(
        new CustomEvent("sandrun-e2e-leave-result", { detail: "unavailable" }),
      );
    });
    await expect(
      dialog.getByText(
        "SandRun is not available right now. Try again in a moment.",
      ),
    ).toBeVisible();
    await expect(confirm).toBeEnabled();
    await app.screenshot("leave-retry-after-failure");

    await confirm.tap();
    await expect(body).toHaveAttribute("data-leave-requests", "2");
    await browser.evaluate(() => {
      return window.dispatchEvent(
        new CustomEvent("sandrun-e2e-leave-result", { detail: "success" }),
      );
    });

    await expect(browser).toHaveURL("/");
    await expect(body).toHaveAttribute("data-organization-reads", "2");
    await expect(body).toHaveAttribute("data-path-at-organization-read", "/");
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await expect(screen.getByRole("link", "Northwind Labs Member")).toHaveCount(
      0,
    );
  });

  for (const [roleName, role, organizationId] of [
    ["admin", Role.ADMIN, GLOBEX],
    ["member", Role.MEMBER, NORTHWIND],
  ] as const) {
    test(`dismisses the ${roleName} confirmation after an owner role refresh`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${fixture}?role=${roleName}`);
      await expect(screen.getByRole("list", "Members")).toBeVisible();
      await browser.evaluate(() => {
        window.dispatchEvent(
          new CustomEvent("sandrun-e2e-caller", { detail: "resolved" }),
        );
        return null;
      });

      const leave = screen.getByRole("button", action);
      const dialog = screen.getByRole(
        "alertdialog",
        "Leave this organization?",
      );
      const confirm = dialog.getByRole("button", action);
      const navigation = screen.getByRole("navigation", "Organization");
      const body = browser.locator("body");
      await leave.tap();
      await expect(dialog).toBeVisible();
      await app.screenshot(`leave-${roleName}-before-owner-refresh`);

      await browser.evaluate(async (ownerRole) => {
        window.sandrunStaleLeaveConfirm = [
          ...document.querySelectorAll<HTMLButtonElement>(
            '[role="alertdialog"] button',
          ),
        ].find((button) => button.textContent === "Leave organization");
        if (!window.sandrunStaleLeaveConfirm) {
          throw new Error("Missing Leave confirmation button");
        }
        await window.sandrunRefreshLeaveRole(ownerRole);
        return null;
      }, Role.OWNER);
      await expect(
        navigation.getByText("Owner", { exact: true }),
      ).toBeVisible();
      await browser.evaluate(() => {
        window.sandrunStaleLeaveConfirm!.click();
        delete window.sandrunStaleLeaveConfirm;
        return null;
      });
      await expect(dialog).toHaveCount(0);
      await expect(leave).toHaveCount(0);
      await expect(browser).toHaveURL(`/orgs/${organizationId}/members`);
      await expect(body).toHaveAttribute("data-leave-requests", "0");
      await waitForDialogExit(browser);
      await app.screenshot(`leave-${roleName}-dismissed-by-owner-refresh`);

      const refreshRole = (nextRole: Role) =>
        browser.evaluate(async (next) => {
          await window.sandrunRefreshLeaveRole(next);
          return null;
        }, nextRole);
      await refreshRole(role);
      await expect(leave).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await leave.tap();
      await expect(dialog).toBeVisible();
      await refreshRole(role);
      await confirm.tap();
      await expect(body).toHaveAttribute("data-leave-requests", "1");
      await expect(body).toHaveAttribute(
        "data-leave-organization-id",
        organizationId,
      );
      await expect(body).toHaveAttribute(
        "data-leave-user-id",
        "mock-user-owner",
      );
      await browser.evaluate(() => {
        window.dispatchEvent(
          new CustomEvent("sandrun-e2e-leave-result", { detail: "success" }),
        );
        return null;
      });

      await expect(browser).toHaveURL("/");
      await expect(body).toHaveAttribute("data-path-at-organization-read", "/");
    });
  }

  test("refreshes after a dismissed Leave without changing the current route", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(fixture);
    await expect(screen.getByRole("list", "Members")).toBeVisible();
    await browser.evaluate(() => {
      return window.dispatchEvent(
        new CustomEvent("sandrun-e2e-caller", { detail: "resolved" }),
      );
    });
    const leave = screen.getByRole("button", action);
    const dialog = screen.getByRole("alertdialog", "Leave this organization?");
    const body = browser.locator("body");
    await leave.tap();
    await dialog.getByRole("button", action).tap();
    await expect(body).toHaveAttribute("data-leave-requests", "1");
    const historyLength = await browser.evaluate(() => window.history.length);

    await dialog.getByRole("button", "Cancel").tap();
    await expect(dialog).toBeHidden();
    await browser.evaluate(() => {
      return window.dispatchEvent(
        new CustomEvent("sandrun-e2e-leave-result", { detail: "success" }),
      );
    });

    await expect(body).toHaveAttribute("data-organization-reads", "2");
    await expect(body).toHaveAttribute(
      "data-path-at-organization-read",
      membersPath,
    );
    await expect(browser).toHaveURL(membersPath);
    expect(await browser.evaluate(() => window.history.length)).toBe(
      historyLength,
    );
  });
});

describe("organizations", () => {
  useModuleFixture("sandrun");
  test("focuses the invitation field when the signed-in page shows it", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await expect(screen.getByLabel("Invitation link or secret")).toBeFocused();
  });
});

describe("organization creation", () => {
  useModuleFixture("sandrun");
  const name = "New testing org";
  const recoveryNotice =
    "The organization may have been created. Close this dialog and check the organization list before trying again.";

  test("opens the returned organization while the list continuation is held", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(
      ([key, mode]) => {
        sessionStorage.setItem(key, mode);
        return null;
      },
      [ORGANIZATION_CREATION_FIXTURE, OrganizationCreationMode.HoldList],
    );
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await screen.getByRole("button", "Create organization").tap();
    const dialog = screen.getByRole("dialog", "Create an organization");
    await dialog.getByLabel("Organization name").fill(name);
    await dialog.getByRole("button", "Create").tap();

    await expect
      .poll(() =>
        browser.evaluate(
          () =>
            window.sandrunOrganizationCreationFixture!.state
              .continuationPending,
        ),
      )
      .toBe(true);
    const id = await browser.evaluate(
      () => window.sandrunOrganizationCreationFixture!.state.createdId,
    );
    expect(id).toMatch(/^[0-9a-f-]+$/);
    await expect(browser).toHaveURL(`/orgs/${id}`);
    await expect(dialog).toHaveCount(0);
    await expect(screen.getByText("Set up SandRun")).toBeVisible();
    await waitForDialogExit(browser);

    const switcher = screen.getByRole("combobox", "Organization");
    await switcher.tap();
    const option = screen.getByRole("option", name);
    await expect(option).toHaveCount(0);
    await app.screenshot("organization-overview-while-list-is-held");
    await browser.evaluate(() => {
      window.sandrunOrganizationCreationFixture!.releaseContinuation();
      return null;
    });
    await expect(option).toBeVisible();
    await app.screenshot("organization-switcher-after-list-refresh");
  });

  for (const mode of [
    OrganizationCreationMode.MissingOrganization,
    OrganizationCreationMode.EmptyId,
    OrganizationCreationMode.MalformedId,
  ]) {
    test(`keeps the name and refreshes the list for ${mode}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, mode]) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        [ORGANIZATION_CREATION_FIXTURE, mode],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await screen.getByRole("button", "Create organization").tap();
      const dialog = screen.getByRole("dialog", "Create an organization");
      const input = dialog.getByLabel("Organization name");
      await input.fill(name);
      await dialog.getByRole("button", "Create").tap();

      await expect(dialog.getByText(recoveryNotice)).toBeVisible();
      await expect(input).toHaveValue(name);
      await expect(browser).toHaveURL("/");
      await app.screenshot(`organization-create-${mode}`);
      await browser.keyboard.press("Escape");
      await expect(dialog).toHaveCount(0);
      await expect(screen.getByRole("link", `${name} Owner`)).toBeVisible();
      expect(
        await browser.evaluate(
          () => window.sandrunOrganizationCreationFixture!.state.createCalls,
        ),
      ).toBe(1);
      await app.screenshot(`organization-list-${mode}`);
    });
  }

  for (const mode of [
    OrganizationCreationMode.HoldCreate,
    OrganizationCreationMode.HoldCreateMissingOrganization,
  ]) {
    test(`keeps the current route and newer dialog for ${mode}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, mode]) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        [ORGANIZATION_CREATION_FIXTURE, mode],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      const open = screen.getByRole("button", "Create organization");
      const dialog = screen.getByRole("dialog", "Create an organization");
      const input = dialog.getByLabel("Organization name");
      const submit = dialog.getByRole("button", "Create");
      await open.tap();
      await input.fill(name);
      await submit.tap();
      await expect
        .poll(() =>
          browser.evaluate(
            () =>
              window.sandrunOrganizationCreationFixture!.state.createPending,
          ),
        )
        .toBe(true);

      await browser.keyboard.press("Escape");
      await expect(dialog).toHaveCount(0);
      await waitForDialogExit(browser);
      await open.tap();
      await input.fill("Newer draft");
      await browser.evaluate(() => {
        window.sandrunOrganizationCreationFixture!.releaseCreate();
        return null;
      });
      await expect(
        browser.locator('ul[aria-label="Your organizations"]'),
      ).toContainText(name);
      await expect(browser).toHaveURL("/");
      await expect(dialog).toBeVisible();
      await expect(input).toHaveValue("Newer draft");
      await expect(submit).toBeEnabled();
      await expect(dialog.getByText(recoveryNotice)).toHaveCount(0);
      await app.screenshot(`newer-dialog-after-${mode}`);
    });
  }

  test("shows a create error and allows retry in the same dialog", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(
      ([key, mode]) => {
        sessionStorage.setItem(key, mode);
        return null;
      },
      [ORGANIZATION_CREATION_FIXTURE, OrganizationCreationMode.FailCreate],
    );
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await screen.getByRole("button", "Create organization").tap();
    const dialog = screen.getByRole("dialog", "Create an organization");
    const input = dialog.getByLabel("Organization name");
    const submit = dialog.getByRole("button", "Create");
    await input.fill(name);
    await submit.tap();

    await expect(
      dialog.getByText("Something went wrong. Try again."),
    ).toBeVisible();
    await expect(input).toHaveValue(name);
    await expect(submit).toBeEnabled();
    await expect(browser).toHaveURL("/");
    await app.screenshot("organization-create-error-before-retry");

    await submit.tap();
    await expect(screen.getByText("Set up SandRun")).toBeVisible();
    const id = await browser.evaluate(
      () => window.sandrunOrganizationCreationFixture!.state.createdId,
    );
    await expect(browser).toHaveURL(`/orgs/${id}`);
    await expect(dialog).toHaveCount(0);
    await app.screenshot("organization-overview-after-retry");
  });
});

describe("organizations", () => {
  useModuleFixture("sandrun");
  test("loads seeded Requests from lowercase, uppercase and mixed-case UUID routes", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();

    for (const [spelling, organizationId] of [
      ["lowercase", ACME],
      ["uppercase", ACME.toUpperCase()],
      ["mixed-case", ACME_UUID_SPELLINGS.mixed],
    ]) {
      const path = `/orgs/${organizationId}/requests`;
      await app.open(path);
      await expect(screen.getByRole("combobox", "Organization")).toContainText(
        "Acme Robotics",
      );
      await expect(screen.getByRole("table", "Requests")).toContainText(
        "acme-robotics/firmware · build (ubuntu)",
      );
      await expect(browser).toHaveURL(path);
      await app.screenshot(`organization-requests-${spelling}`);
    }
  });

  test("recovers from an empty organization response on load and refresh", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "true");
      return null;
    }, OMIT_ORGANIZATION_FIXTURE);
    await app.open(`/orgs/${ACME}/requests`);

    const failure = screen.getByText("Something went wrong. Try again.");
    const retry = screen.getByRole("button", "Try again");
    const requests = screen.getByRole("table", "Requests");
    const refreshFailure = screen.getByText("The last refresh failed", {
      exact: false,
    });
    await expect(failure).toBeVisible();
    await expect(screen.getByRole("combobox", "Organization")).toContainText(
      "Acme Robotics",
    );
    await app.screenshot("organization-missing-on-load");

    await browser.evaluate((key) => {
      sessionStorage.removeItem(key);
      return null;
    }, OMIT_ORGANIZATION_FIXTURE);
    await retry.tap();
    await expect(requests).toBeVisible();

    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "true");
      // Age the cached organization and trigger the normal tab-focus refresh.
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
    }, OMIT_ORGANIZATION_FIXTURE);
    await expect(refreshFailure).toBeVisible();
    await expect(requests).toContainText(
      "acme-robotics/firmware · build (ubuntu)",
    );
    await app.screenshot("organization-missing-on-refresh");

    await browser.evaluate((key) => {
      sessionStorage.removeItem(key);
      return null;
    }, OMIT_ORGANIZATION_FIXTURE);
    await retry.tap();
    await expect(refreshFailure).toBeHidden();
    await expect(requests).toBeVisible();
    await app.screenshot("organization-after-retry");
  });

  test("shows the full error when the organization cannot load", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${UNKNOWN_ORG.toUpperCase()}/requests`);

    await expect(
      screen.getByText(
        "This item was not found, or you no longer have access to it.",
      ),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Try again")).toBeVisible();
    await expect(screen.getByRole("navigation", "Organization")).toBeHidden();
    await expect(
      screen.getByText("The last refresh failed", { exact: false }),
    ).toBeHidden();
  });

  test("offers retry when the organization cannot be found", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${UNKNOWN_ORG}`);

    await expect(
      screen.getByText(
        "This item was not found, or you no longer have access to it.",
      ),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Try again")).toBeVisible();
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeHidden();
    await expect(
      screen.getByText(
        "Sign-in did not start. Check your connection and try again.",
      ),
    ).toBeHidden();
  });

  test("fits organization names and role badges in their home list rows", async ({
    app,
    browser,
    screen,
  }) => {
    const longName = "W".repeat(100);
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("button", "Create organization").tap();
    await browser.keyboard.type(longName);
    await screen.getByRole("button", "Create").tap();
    await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+$/);
    await waitForDialogExit(browser);
    const createdPath = await browser.evaluate(() => location.pathname);
    await screen.getByRole("link", "SandRun").tap();

    const list = screen.getByRole("list", "Your organizations");
    const acme = list.getByRole("link", "Acme Robotics Owner");
    const created = list.getByRole("link", `${longName} Owner`);
    const measureRow = (name: string) =>
      browser.evaluate((name) => {
        const list = document.querySelector(
          'ul[aria-label="Your organizations"]',
        );
        const title = Array.from(
          list?.querySelectorAll(".list-title") ?? [],
        ).find((title) => title.textContent === name);
        const row = title?.closest("li");
        const badge = row?.querySelector(".dui-badge");
        if (!list || !title || !row || !badge) {
          throw new Error(`Missing organization row for ${name}`);
        }

        const rowBounds = row.getBoundingClientRect();
        const listBounds = list.getBoundingClientRect();
        const fits = (rect: DOMRect) =>
          [rowBounds, listBounds].every(
            (bounds) =>
              rect.width > 0 &&
              rect.height > 0 &&
              rect.left >= bounds.left &&
              rect.right <= bounds.right &&
              rect.top >= bounds.top &&
              rect.bottom <= bounds.bottom,
          );
        const range = document.createRange();
        range.selectNodeContents(title);
        const fragments = Array.from(range.getClientRects());
        const root = document.documentElement;
        return {
          lines: fragments.length,
          titleFits: fragments.every(fits),
          badgeFits: fits(badge.getBoundingClientRect()),
          documentFits: root.scrollWidth === root.clientWidth,
        };
      }, name);

    for (const width of [1024, 320]) {
      await browser.setViewport({ width, height: 844 });
      await expect(acme.getByText("Owner")).toBeVisible();
      await expect(acme).toHaveAttribute("href", `/orgs/${ACME}`);
      const layout = await measureRow("Acme Robotics");
      expect(layout.lines, `${width}px Acme title`).toBe(1);
      expect(layout.titleFits, `${width}px Acme title fits`).toBe(true);
      expect(layout.badgeFits, `${width}px Acme role fits`).toBe(true);
    }

    await expect(created.getByText("Owner")).toBeVisible();
    const layout = await measureRow(longName);
    expect(layout.lines, "320px long title wraps").toBeGreaterThan(1);
    expect(layout.titleFits, "320px long title fits").toBe(true);
    expect(layout.badgeFits, "320px long title role fits").toBe(true);
    expect(layout.documentFits, "320px document fits").toBe(true);
    await created.tap();
    await expect(browser).toHaveURL(createdPath);
  });
});

function measureOrganizationHeading() {
  const navigation = document.querySelector(
    '[aria-label="Organization"].sidenav',
  );
  const header = navigation?.querySelector(".dui-sidebar-context-header");
  const heading = header?.querySelector(".dui-sidebar-context-subtitle");
  const name = heading?.firstChild;
  const role = header?.querySelector(".dui-badge");
  if (!navigation || !name || !role) {
    throw new Error("Missing organization name or role in the navigation");
  }

  const range = document.createRange();
  range.selectNodeContents(name);
  const nameRects = Array.from(range.getClientRects());
  range.selectNodeContents(role);
  const roleRects = Array.from(range.getClientRects());
  const bounds = navigation.getBoundingClientRect();
  const fits = (rects: DOMRect[]) =>
    rects.length > 0 &&
    rects.every(
      (rect) => rect.left >= bounds.left && rect.right <= bounds.right,
    );
  const lines = (rects: DOMRect[]) =>
    new Set(rects.map((rect) => rect.top)).size;
  const root = document.documentElement;

  return {
    nameLines: lines(nameRects),
    roleLines: lines(roleRects),
    nameFits: fits(nameRects),
    roleFits: fits(roleRects),
    documentFits: root.scrollWidth === root.clientWidth,
  };
}

describe("display name validation", () => {
  useModuleFixture("sandrun");
  for (const scenario of [
    {
      method: "CreateOrganization",
      path: "/",
      button: "Create organization",
      dialog: "Create an organization",
      label: "Organization name",
      submit: "Create",
    },
    {
      method: "CreateApiKey",
      path: `/orgs/${ACME}/api-keys`,
      button: "Create API key",
      dialog: "Create a personal API key",
      label: "Name",
      submit: "Create key",
    },
  ]) {
    test(`${scenario.method} blocks a control character and sends a trimmed correction`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "true");
        return null;
      }, DISPLAY_NAME_FIXTURE);
      await app.open(scenario.path);
      const actions = screen;
      await actions.getByRole("button", scenario.button).tap();
      const dialog = screen.getByRole("dialog", scenario.dialog);
      const input = dialog.getByLabel(scenario.label, { exact: true });
      const submit = dialog.getByRole("button", scenario.submit, {
        exact: true,
      });
      const writes = () =>
        browser.evaluate(() => window.sandrunDisplayNameWrites ?? null);
      const invalid = "Demo\u0085Team";

      await input.fill(invalid);
      await submit.tap();
      await expect(input).toHaveValue(invalid);
      await expect(input).toHaveAttribute("aria-invalid", "true");
      await expect(
        dialog.getByText("Remove control characters from the name."),
      ).toBeVisible();
      expect(await writes()).toEqual([]);

      await input.fill(" Demo Team ");
      await submit.tap();
      await expect(dialog).toBeHidden();
      expect(await writes()).toEqual([
        { method: scenario.method, name: "Demo Team" },
      ]);
    });
  }
});

describe("organization layout", () => {
  useModuleFixture("sandrun");
  test("keeps the translated top bar within the page width", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    // German has some of the longest top bar labels; a stored selection
    // applies on the next load.
    await browser.evaluate(() => {
      localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang: "de", generation: 1 }),
      );
      return null;
    });
    await app.open(`/orgs/${ACME}/members`);
    await expect(screen.getByRole("button", "Abmelden")).toBeVisible();

    for (const width of [320, 760, 761, 800, 1024, 1280]) {
      await browser.setViewport({ width, height: 844 });
      const fits = await browser.evaluate(
        () =>
          document.documentElement.scrollWidth ===
          document.documentElement.clientWidth,
      );
      expect(fits, `${width}px document fits`).toBe(true);
    }
  });

  test("wraps a long unbroken organization name inside the navigation", async ({
    app,
    browser,
    screen,
  }) => {
    const name = "W".repeat(100);
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("button", "Create organization").tap();
    await browser.keyboard.type(name);
    await screen.getByRole("button", "Create").tap();
    await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+$/);
    await waitForDialogExit(browser);

    const navigation = screen.getByRole("navigation", "Organization");
    const members = navigation.getByRole("link", "Members");
    await members.tap();
    await expect(members).toHaveAttribute("aria-current", "page");
    await expect(
      screen.getByRole("heading", "Members", { level: 1 }),
    ).toBeVisible();
    await expect(navigation.getByText(name, { exact: false })).toBeVisible();
    await expect(navigation.getByText("Owner", { exact: false })).toBeVisible();

    for (const width of [320, 760, 761, 1024]) {
      await browser.setViewport({ width, height: 844 });
      const layout = await browser.evaluate(measureOrganizationHeading);
      expect(layout.nameLines, `${width}px name wraps`).toBeGreaterThan(1);
      expect(layout.nameFits, `${width}px name fits`).toBe(true);
      expect(layout.roleFits, `${width}px role fits`).toBe(true);
      expect(layout.documentFits, `${width}px document fits`).toBe(true);
    }
  });

  test("fits the document and scrolls the section list at narrow widths", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/members`);
    await expect(
      screen.getByRole("heading", "Members", { level: 1 }),
    ).toBeVisible();

    for (const width of [320, 390, 760]) {
      await browser.setViewport({ width, height: 844 });
      const layout = await browser.evaluate(() => {
        const list = document.querySelector(".sidenav .dui-sidebar-groups");
        if (!list) throw new Error("Missing organization section list");
        const root = document.documentElement;
        return {
          documentWidth: root.clientWidth,
          documentScrollWidth: root.scrollWidth,
          listWidth: list.clientWidth,
          listScrollWidth: list.scrollWidth,
          listOverflowX: getComputedStyle(list).overflowX,
        };
      });

      expect(layout.documentScrollWidth, `${width}px document`).toBe(
        layout.documentWidth,
      );
      expect(layout.listScrollWidth, `${width}px section list`).toBeGreaterThan(
        layout.listWidth,
      );
      expect(layout.listOverflowX, `${width}px section list overflow`).toBe(
        "auto",
      );
      const heading = await browser.evaluate(measureOrganizationHeading);
      expect(heading.nameLines, `${width}px short name`).toBe(1);
      expect(heading.roleLines, `${width}px role badge`).toBe(1);
      expect(
        heading.nameFits && heading.roleFits,
        `${width}px heading fits`,
      ).toBe(true);
    }
  });

  test("keeps the 240 px vertical navigation column at desktop widths", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/members`);
    await expect(
      screen.getByRole("heading", "Members", { level: 1 }),
    ).toBeVisible();

    for (const width of [761, 1024]) {
      await browser.setViewport({ width, height: 844 });
      const layout = await browser.evaluate(() => {
        const navigation = document.querySelector(".sidenav");
        const first = navigation?.querySelector("li");
        const second = first?.nextElementSibling;
        if (!navigation || !first || !second) {
          throw new Error("Missing organization section links");
        }
        return {
          columnWidth: navigation.getBoundingClientRect().width,
          firstBottom: first.getBoundingClientRect().bottom,
          secondTop: second.getBoundingClientRect().top,
        };
      });

      expect(layout.columnWidth, `${width}px navigation column`).toBe(240);
      expect(
        layout.secondTop,
        `${width}px section list`,
      ).toBeGreaterThanOrEqual(layout.firstBottom);
      const heading = await browser.evaluate(measureOrganizationHeading);
      expect(heading.nameLines, `${width}px short name`).toBe(1);
      expect(heading.roleLines, `${width}px role badge`).toBe(1);
      expect(
        heading.nameFits && heading.roleFits,
        `${width}px heading fits`,
      ).toBe(true);
    }

    const navigation = screen.getByRole("navigation", "Organization");
    const members = navigation.getByRole("link", "Members");
    const audit = navigation.getByRole("link", "Audit events");
    await expect(members).toHaveAttribute("aria-current", "page");

    await audit.tap();

    await expect(browser).toHaveURL(`/orgs/${ACME}/audit`);
    await expect(audit).toHaveAttribute("aria-current", "page");
    expect(
      await browser.evaluate(() =>
        Array.from(
          document.querySelectorAll('.sidenav a[aria-current="page"]'),
          (link) => link.textContent,
        ),
      ),
    ).toEqual(["Audit events"]);
  });
});

describe("organization settings", () => {
  useModuleFixture("sandrun");
  test("disables Save when a step restores the saved limit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-settings-limit", "1");
      return null;
    });
    await app.open(`/orgs/${GLOBEX}/settings`);

    const limit = screen.getByRole("region", "Dev sessions per user");
    const input = limit.getByLabel("Limit per user");
    const save = limit.getByRole("button", "Save limit");
    const updates = () =>
      browser.evaluate(() => window.sandrunSettingsUpdates ?? null);

    await expect(input).toHaveValue("1");
    for (const method of ["button", "keyboard"]) {
      await input.fill("0");
      await expect(save).toBeEnabled();
      if (method === "button") {
        await limit.getByRole("button", "Increase").tap();
      } else {
        await browser.keyboard.press("ArrowUp");
      }
      await expect(input).toHaveValue("1");
      await expect(save).toBeDisabled();
      await browser.evaluate(() => {
        const form = document
          .getElementById("limit-title")
          ?.parentElement?.querySelector("form");
        if (!(form instanceof HTMLFormElement)) {
          throw new Error("Expected the dev session limit form");
        }
        form.querySelector<HTMLButtonElement>("button[type=submit]")?.click();
        form.requestSubmit();
        form.querySelector("input")?.focus();
        return null;
      });
      await browser.keyboard.press("Enter");
      expect(await updates()).toEqual([]);
      await app.screenshot(`settings-saved-limit-restored-by-${method}`);
    }
  });

  for (const [stored, invalid] of [
    [5, "0"],
    [5, "1.5"],
    [1, "0"],
    [1, "1.5"],
  ] as const) {
    test(`keeps invalid draft ${invalid} when the saved limit is ${stored}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();
      await browser.evaluate((initial) => {
        sessionStorage.setItem("sandrun-e2e-settings-limit", String(initial));
        return null;
      }, stored);
      await app.open(`/orgs/${GLOBEX}/settings`);

      const input = screen.getByLabel("Limit per user");
      const save = screen.getByRole("button", "Save limit");
      const error = screen
        .getByRole("region", "Dev sessions per user")
        .getByText(
          "Enter a whole number from 1 to 2,147,483,647, or clear the field for no limit.",
        );
      const updates = () =>
        browser.evaluate(() => window.sandrunSettingsUpdates ?? null);
      await expect(input).toHaveValue(String(stored));
      await input.fill(invalid);
      await browser.keyboard.press("Tab");
      await expect(input).toHaveValue(invalid);
      await save.tap();
      await expect(error).toBeVisible();
      expect(await updates()).toEqual([]);
      await app.screenshot(`settings-${stored}-invalid-${invalid}-after-tab`);

      await input.fill("4");
      await expect(error).toBeHidden();
      await input.fill(invalid);
      await browser.keyboard.press("Enter");
      await expect(input).toHaveValue(invalid);
      await expect(error).toBeVisible();
      expect(await updates()).toEqual([]);
      await app.screenshot(`settings-${stored}-invalid-${invalid}-after-enter`);

      await input.fill("4");
      await expect(error).toBeHidden();
      await expect(save).toBeEnabled();
      await save.tap();
      await expect(save).toBeDisabled();
      await expect(input).toHaveValue("4");

      await input.fill("");
      await save.tap();
      await expect(save).toBeDisabled();
      await expect(input).toHaveValue("");
      expect(await updates()).toEqual([
        {
          settings: { maxDevSessionsPerUser: 4 },
          paths: ["max_dev_sessions_per_user"],
        },
        { settings: {}, paths: ["max_dev_sessions_per_user"] },
      ]);
    });
  }

  for (const [action, value, notice] of [
    ["save", "4", "La limite de sessions de développement a été enregistrée."],
    [
      "clear",
      "",
      "Il n’y a plus de limite de sessions de développement par utilisateur.",
    ],
  ] as const) {
    test(`localizes the delayed limit ${action} success notice`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();
      await browser.evaluate((holdKey) => {
        sessionStorage.setItem("sandrun-e2e-settings-limit", "5");
        sessionStorage.setItem(holdKey, "true");
        return null;
      }, HOLD_SETTINGS_UPDATE);
      await app.open(`/orgs/${GLOBEX}/settings`);

      const input = screen.getByLabel("Limit per user");
      const save = screen.getByRole("button", "Save limit");
      await expect(input).toHaveValue("5");
      await input.fill(value);
      await expect(save).toBeEnabled();
      await save.tap();
      await expect(save).toBeDisabled();

      await screen.getByRole("combobox", "Language").tap();
      await screen.getByRole("option", "Français").tap();
      await expect(
        screen.getByRole("button", "Enregistrer la limite"),
      ).toBeDisabled();
      await browser.evaluate(() => {
        if (!window.sandrunReleaseSettingsUpdate) {
          throw new Error("Expected a pending settings update.");
        }
        window.sandrunReleaseSettingsUpdate();
        return null;
      });
      await expect(screen.getByText(notice, { exact: true })).toBeVisible();
      await expect(screen.getByLabel("Limite par utilisateur")).toHaveValue(
        value,
      );
      await app.screenshot(
        `organization-settings-delayed-limit-${action}-french`,
      );
    });
  }

  test("localizes the delayed limit save success notice after leaving Settings", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();
    await browser.evaluate((holdKey) => {
      sessionStorage.setItem("sandrun-e2e-settings-limit", "5");
      sessionStorage.setItem(holdKey, "true");
      return null;
    }, HOLD_SETTINGS_UPDATE);
    await app.open(`/orgs/${GLOBEX}/settings`);

    const input = screen.getByLabel("Limit per user");
    const save = screen.getByRole("button", "Save limit");
    await expect(input).toHaveValue("5");
    await input.fill("4");
    await save.tap();
    await expect(save).toBeDisabled();

    // Leave Settings in the console, so the language provider and the
    // notification region stay mounted while the save is pending.
    await screen.getByRole("link", "Overview").tap();
    await expect(
      screen.getByRole("heading", "Overview", { level: 1 }),
    ).toBeVisible();
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Français").tap();
    await expect(
      screen.getByRole("heading", "Vue d’ensemble", { level: 1 }),
    ).toBeVisible();
    await browser.evaluate(() => {
      if (!window.sandrunReleaseSettingsUpdate) {
        throw new Error("Expected a pending settings update.");
      }
      window.sandrunReleaseSettingsUpdate();
      return null;
    });
    // The locator matches one element, so it also fails on a second notice.
    await expect(
      screen.getByText(
        "La limite de sessions de développement a été enregistrée.",
        { exact: true },
      ),
    ).toBeVisible();
    await expect(
      screen.getByText("Dev session limit saved.", { exact: true }),
    ).toBeHidden();
    await app.screenshot(
      "organization-settings-delayed-limit-save-after-leaving",
    );
  });

  test("keeps the saved limit when the read after the save is older", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();
    await browser.evaluate((staleKey) => {
      sessionStorage.setItem("sandrun-e2e-settings-limit", "5");
      sessionStorage.setItem(staleKey, "true");
      return null;
    }, STALE_READ_AFTER_SETTINGS_UPDATE);
    await app.open(`/orgs/${GLOBEX}/settings`);

    const input = screen.getByLabel("Limit per user");
    const save = screen.getByRole("button", "Save limit");
    await expect(input).toHaveValue("5");
    await input.fill("4");
    await expect(save).toBeEnabled();
    await save.tap();
    await expect(
      screen
        .getByRole("region", "Notifications")
        .getByText("Dev session limit saved."),
    ).toBeVisible();
    // The read that follows the save answered before the save committed.
    await expect(input).toHaveValue("4");
    await expect(save).toBeDisabled();
    await app.screenshot("organization-settings-limit-kept-after-older-read");
  });

  test("keeps the increment control clear of Save in French at narrow widths", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-settings-limit", "5");
      return null;
    });
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Français").tap();
    await app.open(`/orgs/${GLOBEX}/settings`);

    const input = screen.getByLabel("Limite par utilisateur");
    const save = screen.getByRole("button", "Enregistrer la limite");
    const updates = () =>
      browser.evaluate(() => window.sandrunSettingsUpdates ?? null);
    await expect(input).toHaveValue("5");

    for (const width of [320, 360, 375, 390]) {
      await browser.setViewport({ width, height: 568 });
      await input.fill("4");
      await expect(save).toBeEnabled();
      const layout = await browser.evaluate(() => {
        const form = document
          .getElementById("limit-title")
          ?.parentElement?.querySelector("form");
        if (!(form instanceof HTMLFormElement)) {
          throw new Error("Expected the dev session limit form");
        }
        const group = form.querySelector(".dui-number-input-group");
        const increment = form.querySelector('button[aria-label="Augmenter"]');
        const saveButton = form.querySelector('button[type="submit"]');
        if (
          !(group instanceof Element) ||
          !(increment instanceof Element) ||
          !(saveButton instanceof Element)
        ) {
          throw new Error("Missing the dev session limit controls");
        }
        increment.scrollIntoView({ block: "center", inline: "center" });
        const groupRect = group.getBoundingClientRect();
        const incrementRect = increment.getBoundingClientRect();
        const saveRect = saveButton.getBoundingClientRect();
        const x = incrementRect.left + incrementRect.width / 2;
        const y = incrementRect.top + incrementRect.height / 2;
        const hit = document.elementFromPoint(x, y);
        return {
          x,
          y,
          hitsIncrement:
            hit !== null && (hit === increment || increment.contains(hit)),
          overlapsSave: !(
            saveRect.left >= groupRect.right ||
            saveRect.right <= groupRect.left ||
            saveRect.top >= groupRect.bottom ||
            saveRect.bottom <= groupRect.top
          ),
          saveBelowControl: saveRect.top >= groupRect.bottom,
          viewportWidth: document.documentElement.clientWidth,
          documentWidth: document.documentElement.scrollWidth,
        };
      });
      expect(layout.viewportWidth, `${width}px viewport`).toBe(width);
      expect(layout.documentWidth, `${width}px horizontal overflow`).toBe(
        layout.viewportWidth,
      );
      expect(layout.overlapsSave, `${width}px Save overlaps control`).toBe(
        false,
      );
      expect(
        layout.hitsIncrement,
        `${width}px increment center hits increment`,
      ).toBe(true);
      if (width <= 375) {
        expect(
          layout.saveBelowControl,
          `${width}px Save wraps below the control`,
        ).toBe(true);
      }
      await browser.mouse.move(layout.x, layout.y);
      await browser.mouse.down();
      await browser.mouse.up();
      await expect(input).toHaveValue("5");
      expect(await updates()).toEqual([]);
    }
  });
});

describe("organization switcher UUIDs", () => {
  useModuleFixture("sandrun");
  beforeEach(async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  });

  for (const [spelling, organizationId] of Object.entries(
    ACME_UUID_SPELLINGS,
  )) {
    test(`selects Acme by name from the ${spelling} Members URL`, async ({
      app,
      browser,
      screen,
    }) => {
      const path = `/orgs/${organizationId}/members`;
      await app.open(path);

      const members = screen.getByRole("heading", "Members", { level: 1 });
      await expect(members).toBeVisible();
      const switcher = screen.getByRole("combobox", "Organization");
      await expect(switcher).toContainText("Acme Robotics");
      await switcher.tap();
      await expect(screen.getByRole("option", "Acme Robotics")).toHaveAttribute(
        "aria-selected",
        "true",
      );
      await expect(browser).toHaveURL(path);
      await app.screenshot(`organization-switcher-${spelling}-uuid`);
    });
  }

  test("keeps Members active when switching from a mixed-case URL", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`/orgs/${ACME_UUID_SPELLINGS.mixed}/members`);
    const members = screen.getByRole("heading", "Members", { level: 1 });
    await expect(members).toBeVisible();
    const switcher = screen.getByRole("combobox", "Organization");
    await switcher.tap();
    await screen.getByRole("option", "Northwind Labs").tap();

    await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/members`);
    await expect(switcher).toContainText("Northwind Labs");
    await expect(members).toBeVisible();
    await app.screenshot("organization-switcher-after-switch");
  });
});

describe("organization member pagination", () => {
  useModuleFixture("sandrun");
  test("keeps loaded members visible and transfers ownership to a member from the next page", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${ACME}/members`);
    await expect(
      screen.getByText("Some members are not shown yet."),
    ).toBeVisible();
    await expect(screen.getByText("Mina Kim", { exact: false })).toBeVisible();

    await screen.getByRole("link", "Settings").tap();
    await expect(
      screen.getByText("Some members are not shown yet."),
    ).toBeVisible();
    await screen.getByRole("button", "Try again").tap();
    await expect(
      screen.getByText("Some members are not shown yet."),
    ).toBeHidden();

    const picker = screen.getByRole("combobox", "New owner");
    await picker.tap();
    await expect(
      screen.getByRole("option", "Mina Kim (mock-user-owner)"),
    ).toBeHidden();
    await screen
      .getByRole("option", "Nora Lee (mock-user-nora)", { exact: true })
      .tap();
    const transfer = screen.getByRole("button", "Transfer");
    const confirmation = screen.getByRole(
      "alertdialog",
      "Make Nora Lee (mock-user-nora) the owner?",
    );
    await transfer.tap();
    await expect(confirmation).toBeVisible();
    await confirmation.getByRole("button", "Cancel").tap();
    await expect(confirmation).toBeHidden();
    await waitForDialogExit(browser);

    await transfer.tap();
    await expect(confirmation).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(confirmation).toBeHidden();
    await waitForDialogExit(browser);

    await transfer.tap();
    await confirmation.getByRole("button", "Transfer ownership").tap();
    await expect(
      screen.getByRole("heading", "Transfer ownership"),
    ).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Members").tap();
    await expect(browser).toHaveURL(`/orgs/${ACME}/members`);
    await expect(screen.getByText("Nora Lee")).toBeVisible();
    const role = await browser.evaluate(
      () =>
        Array.from(
          document.querySelectorAll('[aria-label="Members"] .list-row'),
        )
          .find(
            (row) =>
              row.querySelector(".list-title")?.textContent === "Nora Lee",
          )
          ?.querySelector(".role")?.textContent ?? null,
    );
    expect(role).toBe("Owner");
  });
});

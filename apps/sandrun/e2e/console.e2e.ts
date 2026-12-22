// SPDX-License-Identifier: Apache-2.0
import {
  beforeEach,
  type Browser,
  describe,
  test,
  type WebFixtures,
} from "@e2e-dev/web";
import { expect, type TestFixtures } from "e2e";
import {
  API_KEY_COLLISION_FIXTURE,
  API_KEY_FIXTURE_TIME,
  API_KEY_REVOKE_FIXTURE,
  DISTINCT_KEY_ID,
  EXPIRED_KEY_ID,
  SHARED_PREFIX_KEY_ID,
} from "./api-key-revoke-fixture.ts";
import { Code } from "@connectrpc/connect";
import { AuditAction } from "@delino/sandrun-protos/v1/audit_pb";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { isUuidV7 } from "sandrun-sdk";
import {
  DELETION_RUNNER_ID,
  DELETION_SESSION_LABEL,
  DEV_SESSION_DELETION_FIXTURE,
} from "./dev-session-deletion-fixture.ts";
import {
  DEV_SESSION_REFRESH_CASES,
  DEV_SESSION_READ_MODES,
  DEV_SESSION_REFRESH_FIXTURE,
  type DevSessionRefreshMode,
} from "./dev-session-refresh-fixture.ts";
import {
  INTEGRATION_PERMISSION_FIXTURE,
  integrationOpenings,
} from "./integration-permission-fixture.ts";
import {
  MEMBERSHIP_INVITATION_FIXTURE,
  MEMBERSHIP_INVITATION_ID,
  MEMBERSHIP_INVITATION_SECRET,
} from "./membership-invitation-fixture.ts";
import { GITHUB_UNLINK_FRESHNESS_FIXTURE } from "./github-unlink-fixture.ts";
import {
  MEMBER_REMOVAL_FIXTURE,
  MEMBER_SESSION_LABEL,
  REMOVED_MEMBER_ID,
  REMOVED_MEMBER_KEY_ID,
} from "./member-removal-fixture.ts";
import {
  DELETING_RUNNER_ID,
  OWNSAND_REMOVAL_FIXTURE,
} from "./ownsand-removal-fixture.ts";
import {
  ORGANIZATION_CREATION_FIXTURE,
  OrganizationCreationMode,
} from "./organization-creation-fixture.ts";
import { OMIT_ORGANIZATION_FIXTURE } from "./organization-response-fixture.ts";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import {
  PROFILE_DELETION_CASES,
  PROFILE_DELETION_FIXTURE,
  PROFILE_DELETION_PENDING_RUNNERS,
  PROFILE_DELETION_READ_ERROR,
  PROFILE_DELETION_WRITE_ERROR,
} from "./profile-deletion-fixture.ts";
import { CONTRASTING_RUNNER_FIXTURE } from "./profile-filter-fixture.ts";
import { PROFILE_SAVE_FIXTURE } from "./profile-integration-fixture.ts";
import { REQUEST_CANCELLATION_FIXTURE } from "./request-cancellation-fixture.ts";
import {
  NEWER_ENDED_REQUEST_SOURCE,
  REQUEST_HISTORY_ORDER_FIXTURE,
} from "./request-history-order-fixture.ts";
import { DISPLAY_NAME_FIXTURE } from "./display-name-fixture.ts";
import { waitForDialogExit } from "./dialog-exit.ts";
import {
  OWN_SAND_CAPACITY_FIXTURE,
  REPLACEMENT_DEVICE,
  REPLACEMENT_ORG,
} from "./ownsand-capacity-fixture.ts";
import { ACME_UUID_SPELLINGS } from "./organization-switcher-fixture.ts";
import {
  HOLD_SETTINGS_UPDATE,
  STALE_READ_AFTER_SETTINGS_UPDATE,
} from "./settings-mock.ts";
import {
  SETUP_GUIDANCE_FIXTURE,
  SetupGitHubRefresh,
} from "./setup-guidance-fixture.ts";

import {
  editProfile,
  ownSessionDelete,
  runnerDelete,
  type WorkListMode,
  WORK_DIALOG_PERMISSION_FIXTURE,
  workDialogOpenings,
} from "./work-dialog-permission-fixture.ts";

// The suite runs the development server with PUBLIC_SANDRUN_MOCK_API=true (see
// e2e.config.ts): an in-browser fake control plane and a fake signed-in
// user. These IDs and the secret come from src/mock/mock-api.ts.
const ACME = "0193b00c-0000-7000-8000-000000000001";
const NORTHWIND = "0193b000-0000-7000-8000-000000000002";
const CONTOSO = "0193b000-0000-7000-8000-000000000003";
const GLOBEX = "0193b000-0000-7000-8000-000000000004";
const UNKNOWN_ORG = "0193b000-0000-7000-8000-0000000000ff";
const INVITATION_SECRET = "sri_mock_contoso_invitation";
const SEEDED_KEY_REVOKE = "Revoke claude-on-laptop (sandrun_k3Jd…)";

async function enableProfileSaveRecorder(browser: Browser) {
  await browser.evaluate((key) => {
    sessionStorage.setItem(key, "enabled");
    return null;
  }, PROFILE_SAVE_FIXTURE);
}

function profileSaveAttempts(browser: Browser) {
  return browser.evaluate(() => {
    const fixture = window.sandrunProfileSaveFixture;
    if (!fixture) throw new Error("Expected the runner profile save recorder");
    const counts = (profile: (typeof fixture.creates)[number]["profile"]) => {
      const resources = profile?.resources;
      return resources
        ? {
            vcpuCount: resources.vcpuCount,
            memoryMib: String(resources.memoryMib),
            diskGib: String(resources.diskGib),
          }
        : null;
    };
    const duration = (value?: { seconds: bigint; nanos: number }) =>
      value ? { seconds: String(value.seconds), nanos: value.nanos } : null;
    return {
      creates: fixture.creates.map((request) => ({
        ...counts(request.profile),
        idleTtl: duration(request.profile?.idleTtl),
        maxTtl: duration(request.profile?.maxTtl),
      })),
      updates: fixture.updates.map((request) => ({
        resources: counts(request.profile),
        mask: request.updateMask?.paths ?? null,
      })),
    };
  });
}

describe("sign-in", () => {
  for (const { url, cleanPath, notice } of [
    {
      url: `/invitations/accept?source=fixture#secret=${INVITATION_SECRET}`,
      cleanPath: "/invitations/accept?source=fixture",
      notice: "Sign in, then open the invitation link again.",
    },
    {
      url: "/github/setup?installation_id=51000001&code=gh_code&state=mock-state#return",
      cleanPath: "/github/setup#return",
      notice:
        "Sign in, then start the GitHub installation again from the integrations of your organization.",
    },
  ]) {
    test(`cleans ${cleanPath} before sign-in`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(url);

      await expect(screen.getByText(notice)).toBeVisible();
      await expect(browser).toHaveURL(cleanPath);
    });
  }

  for (const slashes of [1, 2, 3]) {
    test(`clears a replacement invitation fragment while signed out with ${slashes} leading slashes`, async ({
      app,
      browser,
      screen,
    }) => {
      const path = `${app.baseUrl}${"/".repeat(slashes)}invitations/accept?source=fixture`;
      const notice = screen.getByText(
        "Sign in, then open the invitation link again.",
      );
      await app.open(`${path}#secret=${INVITATION_SECRET}`);
      await expect(notice).toBeVisible();
      await expect(browser).toHaveURL(path);

      const historyLength = await browser.evaluate(async () => {
        const length = window.history.length;
        const changed = new Promise<void>((resolve) => {
          window.addEventListener("hashchange", () => resolve(), {
            once: true,
          });
        });
        window.location.replace("#secret=sri_replacement_fixture");
        await changed;
        return length;
      });

      await expect(browser).toHaveURL(path);
      await expect(notice).toBeVisible();
      expect(
        await browser.evaluate(() => ({
          historyLength: window.history.length,
          historyState: window.history.state,
          localStorageLength: window.localStorage.length,
          sessionStorageLength: window.sessionStorage.length,
        })),
      ).toEqual({
        historyLength,
        historyState: null,
        localStorageLength: 0,
        sessionStorageLength: 0,
      });
      await app.screenshot("signed-out-invitation-fragment-cleared");
    });
  }

  test("returns to sign-in from a direct mock callback visit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/callback");

    await expect(browser).toHaveURL(/\/$/);
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    await expect(
      screen.getByText(
        "Sign-in did not start. Check your connection and try again.",
      ),
    ).toBeHidden();
  });

  test("signs in and lists the mock organizations in resolved development mode", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await expect(screen.getByRole("link", "Account settings")).toHaveAttribute(
      "href",
      "https://accounts.delino.io",
    );
    await expect(screen.getByRole("link", "OwnSand console")).toHaveAttribute(
      "href",
      "https://ownsand.delino.io",
    );
  });
});

describe("capacity after changing the OwnSand link", () => {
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
        `https://ownsand.delino.io/orgs/${REPLACEMENT_ORG}/devices`,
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
        const retry = pool.getByRole("button", "Try again");
        await expect(retry).toBeVisible();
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
    await expect(pool.getByRole("button", "Try again")).toHaveCount(0);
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

describe("organization creation", () => {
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

  test("opens the same organization from lowercase and uppercase UUID routes", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();

    for (const [spelling, organizationId] of [
      ["lowercase", GLOBEX],
      ["uppercase", GLOBEX.toUpperCase()],
    ]) {
      const path = `/orgs/${organizationId}/settings`;
      await app.open(path);
      await expect(
        screen.getByRole("navigation", "Organization"),
      ).toContainText("Globex");
      await expect(
        screen.getByRole("navigation", "Organization"),
      ).toContainText("Admin");
      await expect(
        screen.getByRole("heading", "Settings", { level: 1 }),
      ).toBeVisible();
      await expect(browser).toHaveURL(path);
      await app.screenshot(`organization-${spelling}-uuid`);
    }
  });

  test("keeps the Requests section when switching organizations", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${ACME}/requests`);
    const requests = screen.getByRole("heading", "Requests", { level: 1 });
    await expect(requests).toBeVisible();

    const switcher = screen.getByRole("combobox", "Organization");
    await switcher.tap();
    await screen.getByRole("option", "Northwind Labs").tap();

    await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/requests`);
    await expect(switcher).toContainText("Northwind Labs");
    await expect(requests).toBeVisible();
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
      screen.getByText("It was not found, or you no longer have access to it."),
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
      screen.getByText("It was not found, or you no longer have access to it."),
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

  test("creates an organization with a full Unicode name from the focused dialog", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("button", "Create organization").tap();

    await expect(screen.getByLabel("Organization name")).toBeFocused();
    const name = "🧪".repeat(100);
    await browser.keyboard.type(` ${name} `);
    await screen.getByRole("button", "Create").tap();

    await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+$/);
    await expect(screen.getByText("Set up SandRun")).toBeVisible();
    await waitForDialogExit(browser);
    await expect(screen.getByRole("combobox", "Organization")).toContainText(
      name,
    );

    const organizationPath = await browser.evaluate(() => location.pathname);
    const setup = screen.getByRole("region", "Set up SandRun");
    await setup.getByRole("link", "Link OwnSand").tap();

    await expect(
      screen.getByRole("heading", "Integrations", { level: 1 }),
    ).toBeVisible();
    expect(await browser.evaluate(() => location.pathname)).toBe(
      `${organizationPath}/integrations`,
    );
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

  for (const { section, action, title, removed, remaining } of [
    {
      section: `/orgs/${NORTHWIND}/members`,
      action: "Leave organization",
      title: "Leave this organization?",
      removed: "Northwind Labs Member",
      remaining: "Acme Robotics Owner",
    },
    {
      section: `/orgs/${ACME}/settings`,
      action: "Delete organization",
      title: "Delete Acme Robotics?",
      removed: "Acme Robotics Owner",
      remaining: "Northwind Labs Member",
    },
  ]) {
    test(`returns home after confirming ${action.toLowerCase()}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("link", removed)).toBeVisible();
      await app.open(section);
      await screen.getByRole("button", action).tap();
      const confirmation = screen.getByRole("alertdialog", title);
      await expect(confirmation).toBeVisible();
      await confirmation.getByRole("button", action).tap();

      await expect(browser).toHaveURL("/");
      await expect(
        screen.getByRole("heading", "Organizations", { level: 1 }),
      ).toBeVisible();
      await expect(screen.getByRole("link", remaining)).toBeVisible();
      await expect(screen.getByRole("link", removed)).toBeHidden();
    });
  }
});

function measureOrganizationHeading() {
  const navigation = document.querySelector(
    '[aria-label="Organization"].sidenav',
  );
  const header = navigation?.querySelector(".sidenav-org-header");
  const heading = header?.querySelector(".sidenav-org");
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
    {
      method: "CreateAgentIntegration",
      path: `/orgs/${GLOBEX}/integrations`,
      button: "Create agent integration",
      dialog: "Create an agent integration",
      label: "Name",
      submit: "Create integration",
    },
    {
      method: "UpdateAgentIntegration",
      path: `/orgs/${ACME}/integrations`,
      button: "Edit",
      row: "claude-team · Claude Code",
      dialog: "Edit claude-team",
      label: "Name",
      submit: "Save changes",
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

      const actions = scenario.row
        ? screen.getByRole("listitem").filter({ hasText: scenario.row })
        : screen;
      await actions.getByRole("button", scenario.button).tap();
      const dialog = screen.getByRole("dialog", scenario.dialog);
      if (scenario.method === "CreateAgentIntegration") {
        await dialog
          .getByLabel("Environment key", { exact: true })
          .fill("fixture-key");
      }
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
      localStorage.setItem("delino.language", "de");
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
      screen.getByText("The dev session limit is saved.", { exact: true }),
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
        .getByText("The dev session limit is saved."),
    ).toBeVisible();
    // The read that follows the save answered before the save committed.
    await expect(input).toHaveValue("4");
    await expect(save).toBeDisabled();
    await app.screenshot("organization-settings-limit-kept-after-older-read");
  });

  test("audits setting and clearing the limit for a signed-in admin", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Globex Admin")).toBeVisible();
    await app.open(`/orgs/${GLOBEX}/settings`);

    const input = screen.getByLabel("Limit per user");
    const save = screen.getByRole("button", "Save limit");
    await expect(input).toBeFocused();
    await expect(save).toBeDisabled();
    await browser.keyboard.press("Enter");
    await expect(save).toBeDisabled();

    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("4");
    await expect(save).toBeEnabled();
    await save.tap();
    await expect(
      screen
        .getByRole("region", "Notifications")
        .getByText("The dev session limit is saved."),
    ).toBeVisible();
    await expect(screen.getByRole("region", "Notifications")).toHaveCount(1);
    await expect(input).toHaveValue("4");
    await expect(save).toBeDisabled();
    await input.fill("4");
    await browser.keyboard.press("Enter");
    await expect(save).toBeDisabled();
    await app.screenshot("organization-settings-limit-set");

    await input.fill("");
    await expect(save).toBeEnabled();
    await save.tap();
    await expect(save).toBeDisabled();
    await expect(input).toHaveValue("");
    await app.screenshot("organization-settings-limit-cleared");

    await screen.getByRole("link", "Audit events").tap();
    await expect(browser).toHaveURL(`/orgs/${GLOBEX}/audit`);
    await expect(
      screen.getByText("Organization settings changed", { exact: true }),
    ).toHaveCount(2);
    await app.screenshot("organization-settings-audit-events");
  });
});

describe("organization switcher UUIDs", () => {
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

describe("overview", () => {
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
    const confirm = screen.getByRole("alertdialog", "Remove the OwnSand link?");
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

  test("shows the live queue and the device pool", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}`);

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
    expect(waitingKinds).toEqual([
      "GitHub job",
      "Agent session",
      "Dev session",
    ]);
    await expect(screen.getByRole("table", "Devices")).toContainText(
      "build-box",
    );
  });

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
    const dialog = screen.getByRole("alertdialog", "Cancel this request?");
    await dialog.getByRole("button", "Cancel request").tap();
    await expect(dialog).toBeHidden();
    await expect(job).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Overview").tap();
    await expect(browser).toHaveURL(path);
    await expect(status).toContainText("Live");
    await expect(queue).toContainText("Agent session");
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
      "Dispatch has stopped",
    );
    await expect(
      screen.getByRole("link", "Go to integrations"),
    ).toHaveAttribute("href", `/orgs/${NORTHWIND}/integrations`);
  });
});

describe("setup with an invalid OwnSand link", () => {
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
        screen.getByText("Runners start for waiting requests", {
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
  const organizationPath = `/orgs/${ACME}`;
  const workSource = "Connect GitHub or create an agent integration";
  const runnerProfile = "Create a runner profile";

  for (const [mode, nextAction, destination] of [
    ["inactive-github", workSource, "integrations"],
    ["inactive-github-with-profile", workSource, "integrations"],
    ["active-github-continuation", runnerProfile, "profiles"],
    ["failed-github-continuation", undefined, undefined],
    ["failed-github-continuation-with-agent", runnerProfile, "profiles"],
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
      await screen.getByRole("button", "Sign in with Delino").tap();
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
          screen.getByText("Runners start for waiting requests", {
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
    { method: "ListAgentIntegrations", name: "agents" },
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
            ? "Connect GitHub or create an agent integration"
            : "Create a runner profile";
        // A terminal error makes its lookup unknown. The guidance stays only
        // when another lookup still confirms the work source and the profile
        // lookup is known. A transient error keeps the last result.
        const hidden =
          failure.name === "terminal" &&
          // The work-source step in Empty mode does not depend on profiles.
          ((lookup.method === "ListRunnerProfiles" &&
            mode !== SetupGitHubRefresh.Empty) ||
            (lookup.method === "ListGitHubInstallations" &&
              mode !== SetupGitHubRefresh.Agent) ||
            (lookup.method === "ListAgentIntegrations" &&
              mode !== SetupGitHubRefresh.Active));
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
          await screen.getByRole("button", "Sign in with Delino").tap();
          await app.open(`/orgs/${ACME}`);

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
          await app.screenshot(
            `setup-${mode}-${lookup.name}-${failure.name}-overview`,
          );

          await screen.getByRole("link", "Runners").tap();
          const emptyAction = screen.getByRole("link", action);
          if (hidden) {
            await expect(
              screen.getByText("Runners start for waiting requests", {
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

describe("requests", () => {
  test("reflects explicit states in Show ended requests", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/requests`);

    const state = screen.getByRole("combobox", "State");
    const showEnded = screen.getByRole("checkbox", "Show ended requests");
    const requests = screen.getByRole("table", "Requests");
    const running = requests.getByRole("cell", "Running", { exact: true });
    const ended = requests.getByRole("cell", "Ended", { exact: true });

    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(running).toBeVisible();
    await expect(ended).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "Ended", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(ended).toBeVisible();
    await expect(running).toBeHidden();
    await app.screenshot("requests-filter-ended");

    await state.tap();
    await screen.getByRole("option", "Running", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(running).toBeVisible();
    await expect(ended).toBeHidden();
    await app.screenshot("requests-filter-running");

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await showEnded.tap();
    await expect(ended).toBeVisible();

    await state.tap();
    await screen.getByRole("option", "Running", { exact: true }).tap();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(ended).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(running).toBeVisible();
    await expect(ended).toBeVisible();
    await app.screenshot("requests-filter-all-states");
  });
});

describe("runners", () => {
  test("reflects explicit states in Show ended runners", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/runners`);

    const state = screen.getByRole("combobox", "State");
    const showEnded = screen.getByRole("checkbox", "Show ended runners");
    const runners = screen.getByRole("table", "Runners");
    const busy = runners.getByRole("cell", "Busy", { exact: true });
    const warm = runners.getByRole("cell", "Warm", { exact: true });
    const deleted = runners.getByRole("cell", "Deleted", { exact: true });

    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(busy).toBeVisible();
    await expect(warm).toBeVisible();
    await expect(deleted).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "Deleted", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(deleted).toBeVisible();
    await expect(busy).toBeHidden();
    await expect(warm).toBeHidden();
    await app.screenshot("runners-filter-deleted");

    await state.tap();
    await screen.getByRole("option", "Busy", { exact: true }).tap();
    await expect(showEnded).toBeDisabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(busy).toBeVisible();
    await expect(warm).toBeHidden();
    await expect(deleted).toBeHidden();
    await app.screenshot("runners-filter-busy");

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await showEnded.tap();
    await expect(warm).toBeVisible();
    await expect(deleted).toBeVisible();

    await state.tap();
    await screen.getByRole("option", "Busy", { exact: true }).tap();
    await expect(showEnded).toHaveAttribute("aria-checked", "false");
    await expect(busy).toBeVisible();
    await expect(warm).toBeHidden();
    await expect(deleted).toBeHidden();

    await state.tap();
    await screen.getByRole("option", "All states", { exact: true }).tap();
    await expect(showEnded).toBeEnabled();
    await expect(showEnded).toHaveAttribute("aria-checked", "true");
    await expect(busy).toBeVisible();
    await expect(warm).toBeVisible();
    await expect(deleted).toBeVisible();
    await app.screenshot("runners-filter-all-states");
  });

  test("attributes runner deletion to the user in Simplified Chinese", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/runners`);
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "简体中文").tap();

    const runners = screen.getByRole("table", "运行器", { exact: true });
    const warm = runners.getByRole("row").filter({ hasText: "0193b000…00f2" });
    await warm.getByRole("button", "删除", { exact: true }).tap();
    const dialog = screen.getByRole("alertdialog", "删除此运行器？");
    await dialog.getByRole("button", "删除运行器").tap();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("checkbox", "显示已结束的运行器").tap();
    await expect(
      warm.getByRole("cell", "由用户删除", { exact: true }),
    ).toBeVisible();
    await app.screenshot("runner-deleted-by-user-zh-hans");
  });

  test("shows the new and existing outcomes after deleting a warm runner", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/runners`);

    const runners = screen.getByRole("table", "Runners");
    const warm = runners.getByRole("row").filter({ hasText: "0193b000…00f2" });
    const completed = runners
      .getByRole("row")
      .filter({ hasText: "0193b000…00f3" });
    await screen.getByRole("checkbox", "Show ended runners").tap();
    await expect(warm.getByRole("cell", "Warm")).toBeVisible();
    await expect(completed.getByRole("cell", "Work done")).toBeVisible();

    await warm.getByRole("button", "Delete").tap();
    const dialog = screen.getByRole("alertdialog", "Delete this runner?");
    await dialog.getByRole("button", "Delete runner").tap();

    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await expect(warm.getByRole("cell", "Deleted by user")).toBeVisible();
    await expect(completed.getByRole("cell", "Work done")).toBeVisible();
    await screen.getByRole("link", "Audit events").tap();
    await expect(screen.getByRole("cell", "Runner deleted")).toBeVisible();
    const deletions = await browser.evaluate(
      () =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Audit events"] tbody td',
          ),
        ).filter((cell) => cell.textContent === "Runner deleted").length,
    );
    expect(deletions).toBe(1);
  });
});

describe("audit", () => {
  function auditRows(browser: WebFixtures["browser"]) {
    return browser.evaluate(() =>
      Array.from(
        document.querySelectorAll('table[aria-label="Audit events"] tbody tr'),
        (row) => ({
          action: row.querySelector("td:nth-child(2)")?.textContent ?? null,
          targetId:
            row.querySelector("td:nth-child(4) code")?.getAttribute("title") ??
            null,
        }),
      ),
    );
  }

  const seededRows = [
    { action: "Dev session created", targetId: MOCK_IDS.queuedDev },
    { action: "Dev session created", targetId: MOCK_IDS.devSessionOther },
    { action: "OwnSand link set", targetId: MOCK_IDS.ownsandAcmeLink },
  ];

  test("loads each older audit event once when a new event arrives", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.audit-pagination", "enabled");
      return null;
    });
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    await screen.getByRole("link", "Audit events").tap();

    const audit = screen.getByRole("table", "Audit events");
    const showMore = screen.getByRole("button", "Show more");
    await expect(audit.getByRole("row")).toHaveCount(2);
    await showMore.tap();
    await expect(audit.getByRole("row")).toHaveCount(3);
    expect(await auditRows(browser)).toEqual(seededRows.slice(0, 2));
    expect(
      await browser.evaluate(() => window.sandrunAuditPaginationHead ?? null),
    ).toEqual({
      action: AuditAction.REQUEST_CANCELED,
      targetId: MOCK_IDS.queuedJob,
    });
    await showMore.tap();
    await expect(audit.getByRole("row")).toHaveCount(4);
    // The full last page returns a token, so one more request reads the empty
    // terminal page, adds no row and then hides "Show more".
    await expect(showMore).toBeVisible();
    await showMore.tap();
    await expect(showMore).toBeHidden();
    await expect(audit.getByRole("row")).toHaveCount(4);
    await app.screenshot("audit-paginated-order");
    expect(await auditRows(browser)).toEqual(seededRows);
  });

  test("shows the newest event first", async ({ app, browser, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/audit`);

    await expect(screen.getByRole("table", "Audit events")).toBeVisible();
    await app.screenshot("audit-single-page-order");
    expect(await auditRows(browser)).toEqual(seededRows);
  });
});

describe("Dev session deletion", () => {
  test("moves the paired runner from the active list to history", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key: string) => {
      sessionStorage.setItem(key, "running");
      return null;
    }, DEV_SESSION_DELETION_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();

    const runnersLink = screen.getByRole("link", "Runners");
    const runner = screen
      .getByRole("table", "Runners")
      .getByRole("row")
      .filter({ hasText: DELETION_RUNNER_ID });
    await runnersLink.tap();
    await expect(runner.getByRole("cell", "Busy")).toBeVisible();

    await screen.getByRole("link", "Dev sessions").tap();
    const session = screen
      .getByRole("table", "Dev sessions")
      .getByRole("row")
      .filter({ hasText: DELETION_SESSION_LABEL });
    await session.getByRole("button", "Delete").tap();
    const dialog = screen.getByRole("alertdialog", "Delete this dev session?");
    await dialog.getByRole("button", "Delete dev session").tap();
    await expect(dialog).toBeHidden();
    await expect(session).toHaveCount(0);
    await waitForDialogExit(browser);

    await runnersLink.tap();
    await expect(runner).toHaveCount(0);
    await screen.getByRole("checkbox", "Show ended runners").tap();
    await expect(runner.getByRole("cell", "Deleted by user")).toBeVisible();
  });
});

describe("OwnSand removal and work lists", () => {
  const lists = [
    {
      name: "Requests",
      row: "0193b000…00e3",
      active: "Queued",
      ended: "Canceled",
      action: "Cancel",
      loading: "Loading requests",
      empty: "No requests match",
      history: "Show ended requests",
    },
    {
      name: "Runners",
      row: DELETION_RUNNER_ID,
      active: "Busy",
      ended: "Deleted",
      action: "Delete",
      loading: "Loading runners",
      empty: "No runners match",
      history: "Show ended runners",
    },
    {
      name: "Dev sessions",
      row: DELETION_SESSION_LABEL,
      active: "Running",
      ended: "Ended",
      action: "Delete",
      loading: "Loading dev sessions",
      empty: "No dev sessions",
      history: "Show ended dev sessions",
    },
  ] as const;

  for (const mode of ["success", "rejected"] as const) {
    test(`refreshes work after OwnSand removal only on success (${mode})`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, value]) => {
          sessionStorage.setItem(key, value);
          return null;
        },
        [OWNSAND_REMOVAL_FIXTURE, mode],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await screen.getByRole("link", "Acme Robotics Owner").tap();

      const switcher = screen.getByRole("combobox", "Organization");
      const requests = screen.getByRole("link", "Requests");
      const reads = () =>
        browser.evaluate(() => window.sandrunOwnSandRemovalFixture!.reads);
      const pendingReads = () =>
        browser.evaluate(() =>
          window.sandrunOwnSandRemovalFixture!.pendingReads(),
        );
      const waitForRead = async (list: string) => {
        await expect
          .poll(async () => (await pendingReads()).map(({ key }) => key))
          .toEqual([list]);
        const [read] = await pendingReads();
        return read!;
      };
      const workRow = (list: (typeof lists)[number]) =>
        screen.getByRole("table", list.name).getByRole("row").filter({
          hasText: list.row,
        });
      const finishRead = (list: string, fail = false) =>
        browser.evaluate(
          ([name, failed]) => {
            window.sandrunOwnSandRemovalFixture!.finishRead(name, failed);
            return null;
          },
          [list, fail] as const,
        );

      await requests.tap();
      await switcher.tap();
      await screen.getByRole("option", "Northwind Labs").tap();
      await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/requests`);
      await expect(screen.getByText("No requests match")).toBeVisible();
      await switcher.tap();
      await screen.getByRole("option", "Acme Robotics").tap();

      for (const list of lists) {
        await screen.getByRole("link", list.name).tap();
        const row = workRow(list);
        await expect(row.getByRole("cell", list.active)).toBeVisible();
        await expect(row.getByRole("button", list.action)).toBeVisible();
        await screen.getByRole("checkbox", list.history).tap();
        await expect(row.getByRole("cell", list.active)).toBeVisible();
        await expect(row.getByRole("button", list.action)).toBeVisible();
      }
      const before = await reads();
      for (const list of lists) {
        const filters = before
          .filter(
            (read) => read.list === list.name && read.organizationId === ACME,
          )
          .map((read) => read.includeEnded);
        expect(filters).toContain(false);
        expect(filters).toContain(true);
      }

      await screen.getByRole("link", "Integrations").tap();
      await screen.getByRole("button", "Remove link", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        "Remove the OwnSand link?",
      );
      await dialog.getByRole("button", "Remove link").tap();

      if (mode === "rejected") {
        await expect(
          dialog.getByText("Fixture rejected link removal."),
        ).toBeVisible();
        await app.screenshot("ownsand-removal-rejected");
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        for (const list of lists) {
          await screen.getByRole("link", list.name).tap();
          await expect(
            workRow(list).getByRole("button", list.action),
          ).toBeVisible();
        }
        expect(await reads()).toEqual(before);
        return;
      }

      await expect(screen.getByText("OwnSand is not linked")).toBeVisible();
      await waitForDialogExit(browser);
      await switcher.tap();
      await screen.getByRole("option", "Northwind Labs").tap();
      await requests.tap();
      await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/requests`);
      await expect(screen.getByText("No requests match")).toBeVisible();
      expect(
        (await reads()).filter((read) => read.organizationId === NORTHWIND),
      ).toEqual(before.filter((read) => read.organizationId === NORTHWIND));
      await switcher.tap();
      await screen.getByRole("option", "Acme Robotics").tap();
      await expect(browser).toHaveURL(`/orgs/${ACME}/requests`);

      for (const list of lists) {
        const listLink = screen.getByRole("link", list.name);
        await listLink.tap();
        const loading = screen.getByRole("status", list.loading);
        await expect(loading).toBeVisible();
        const first = await waitForRead(list.name);
        await screen.getByRole("link", "Integrations").tap();
        await expect.poll(pendingReads).toEqual([]);
        await listLink.tap();
        await expect(loading).toBeVisible();
        const replacement = await waitForRead(list.name);
        expect(replacement.id).not.toBe(first.id);
        await expect(workRow(list)).toHaveCount(0);
        await expect(
          screen.getByRole("button", list.action, { exact: true }),
        ).toHaveCount(0);
        if (list.name === "Requests") {
          await app.screenshot("ownsand-removal-requests-pending");
          await finishRead(list.name, true);
          await expect(
            screen.getByText("Fixture rejected the work read."),
          ).toBeVisible();
          await expect(workRow(list)).toHaveCount(0);
          await expect(
            screen.getByRole("button", list.action, { exact: true }),
          ).toHaveCount(0);
          await app.screenshot("ownsand-removal-requests-error");
          await screen.getByRole("button", "Try again").tap();
          await expect(loading).toBeVisible();
          await waitForRead(list.name);
        }
        await finishRead(list.name);
        await expect(screen.getByText(list.empty)).toBeVisible();
        expect(await pendingReads()).toEqual([]);

        await screen.getByRole("checkbox", list.history).tap();
        const row = workRow(list);
        await expect(row.getByRole("cell", list.ended)).toBeVisible();
        await expect(row.getByRole("button", list.action)).toHaveCount(0);
        if (list.name === "Runners") {
          await expect(row.getByRole("cell", "Clean up")).toBeVisible();
          const deletingRunner = screen
            .getByRole("table", "Runners")
            .getByRole("row")
            .filter({ hasText: DELETING_RUNNER_ID });
          await expect(
            deletingRunner.getByRole("cell", "Deleted", { exact: true }),
          ).toBeVisible();
          await expect(
            deletingRunner.getByRole("cell", "Deleted by user"),
          ).toBeVisible();
        }
        expect(
          (await reads())
            .slice(before.length)
            .some(
              (read) =>
                read.list === list.name &&
                read.organizationId === ACME &&
                read.includeEnded,
            ),
        ).toBe(true);
        await app.screenshot(
          `ownsand-removal-${list.name.toLowerCase().replaceAll(" ", "-")}-history`,
        );
      }
    });
  }
});

describe("Dev Sessions after profile rename", () => {
  test("reloads dev session rows with the renamed profile", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.dev-session-profile-rename", "enabled");
      return null;
    });
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();

    await screen.getByRole("link", "Runner profiles").tap();
    const windows = screen
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" });
    await windows.getByRole("button", "Edit").tap();
    const edit = screen.getByRole("dialog", "Edit windows-dev");
    await edit.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("windows-dev-renamed");
    // The seeded profile is a legacy Windows profile, which the API rejects
    // unless the save also moves it to a supported guest OS.
    await edit.getByRole("combobox", "Guest OS").tap();
    await screen.getByRole("option", "Linux", { exact: true }).tap();
    await edit.getByLabel("Workspace path").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("/work");
    await edit.getByRole("button", "Save changes").tap();
    await waitForDialogExit(browser);
    await expect(
      screen.getByText("windows-dev-renamed ·", { exact: false }),
    ).toBeVisible();

    await screen.getByRole("link", "Dev sessions").tap();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    const rows = screen.getByRole("table", "Dev sessions").getByRole("row");
    for (const label of ["msvc build", "compiler check"]) {
      const row = rows.filter({ hasText: label });
      await expect(
        row.getByRole("cell", "windows-dev-renamed", { exact: true }),
      ).toBeVisible();
    }
    const other = rows.filter({ hasText: "other profile session" });
    await expect(
      other.getByRole("cell", "linux-build", { exact: true }),
    ).toBeVisible();
    await app.screenshot("dev-sessions-after-profile-rename");
  });
});

describe("Dev Sessions after member removal", () => {
  for (const outcome of ["confirmed", "dismissed", "rejected"] as const) {
    test(`refreshes Dev Sessions after a ${outcome} member removal`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, value]) => {
          sessionStorage.setItem(key, value);
          return null;
        },
        [
          MEMBER_REMOVAL_FIXTURE,
          outcome === "rejected" ? "rejected" : "success",
        ],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await screen.getByRole("link", "Acme Robotics Owner").tap();

      const sessions = screen.getByRole("link", "Dev sessions");
      const switcher = screen.getByRole("combobox", "Organization");
      const showEnded = screen.getByRole("checkbox", "Show ended dev sessions");
      const table = screen.getByRole("table", "Dev sessions");
      const row = table
        .getByRole("row")
        .filter({ hasText: MEMBER_SESSION_LABEL });
      const member = screen
        .getByRole("listitem")
        .filter({ hasText: REMOVED_MEMBER_ID });
      const loading = screen.getByRole("status", "Loading dev sessions");
      const reads = () =>
        browser.evaluate(() => window.sandrunMemberRemovalFixture!.reads);
      const readPending = () =>
        browser.evaluate(
          () => window.sandrunMemberRemovalFixture!.state.readPending,
        );
      const changeOrg = async (name: string) => {
        await switcher.tap();
        await screen.getByRole("option", name).tap();
      };

      await sessions.tap();
      await changeOrg("Northwind Labs");
      await expect(
        screen.getByText("No dev sessions", { exact: true }),
      ).toBeVisible();
      await changeOrg("Acme Robotics");
      await expect(row.getByRole("cell", "Queued")).toBeVisible();
      await expect(row.getByRole("button", "Delete")).toBeVisible();
      await showEnded.tap();
      await expect(table).toContainText("compiler check");
      const primed = await reads();
      expect(
        primed
          .filter((read) => read.organizationId === ACME)
          .map((read) => read.includeEnded),
      ).toContain(false);
      expect(
        primed
          .filter((read) => read.organizationId === ACME)
          .map((read) => read.includeEnded),
      ).toContain(true);
      expect(
        primed
          .filter((read) => read.organizationId === NORTHWIND)
          .map((read) => read.includeEnded),
      ).toContain(false);

      await screen.getByRole("link", "Members").tap();
      await member.getByRole("button", "Remove", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Remove ${REMOVED_MEMBER_ID}?`,
      );
      const confirm = dialog.getByRole("button", "Remove member");
      await confirm.tap();

      if (outcome === "rejected") {
        await expect(
          dialog.getByText("Fixture rejected member removal."),
        ).toBeVisible();
        await expect(confirm).toBeEnabled();
        await app.screenshot("member-removal-rejected");
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await browser.back();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        expect(await reads()).toEqual(primed);
        return;
      }

      await expect
        .poll(() =>
          browser.evaluate(
            () => window.sandrunMemberRemovalFixture!.state.removalPending,
          ),
        )
        .toBe(true);
      if (outcome === "dismissed") {
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await expect(dialog).toBeHidden();
        await browser.back();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        expect(await reads()).toEqual(primed);
      }
      await browser.evaluate(() => {
        window.sandrunMemberRemovalFixture!.finishRemoval();
        return null;
      });
      if (outcome === "confirmed") {
        await expect(dialog).toBeHidden();
        await expect(member).toHaveCount(0);
        await browser.back();
      }

      await expect.poll(readPending).toBe(true);
      await expect(browser).toHaveURL(`/orgs/${ACME}/dev-sessions`);
      await expect(loading).toBeVisible();
      await expect(row).toHaveCount(0);
      await expect(
        screen.getByRole("button", "Delete", { exact: true }),
      ).toHaveCount(0);
      await app.screenshot(`member-removal-${outcome}-pending`);
      const failRead = outcome === "dismissed";
      await browser.evaluate((fail) => {
        window.sandrunMemberRemovalFixture!.finishRead(fail);
        return null;
      }, failRead);
      if (failRead) {
        await expect(
          screen.getByText("Fixture rejected the session read."),
        ).toBeVisible();
        await expect(row).toHaveCount(0);
        await expect(
          screen.getByRole("button", "Delete", { exact: true }),
        ).toHaveCount(0);
        await app.screenshot("member-removal-read-error");
        await screen.getByRole("button", "Try again").tap();
      }
      await expect(table).toContainText("msvc build");
      await expect(row).toHaveCount(0);

      await changeOrg("Northwind Labs");
      await expect(
        screen.getByText("No dev sessions", { exact: true }),
      ).toBeVisible();
      expect(
        (await reads()).filter((read) => read.organizationId === NORTHWIND),
      ).toEqual(primed.filter((read) => read.organizationId === NORTHWIND));
      await changeOrg("Acme Robotics");
      await expect(table).toContainText("msvc build");
      await showEnded.tap();
      await expect(row.getByRole("cell", "Canceled")).toBeVisible();
      await expect(row.getByRole("cell", "Member removed")).toBeVisible();
      await expect(row.getByRole("button", "Delete")).toHaveCount(0);
      expect(
        (await reads())
          .slice(primed.length)
          .some(
            ({ organizationId, includeEnded }) =>
              organizationId === ACME && includeEnded,
          ),
      ).toBe(true);
      await app.screenshot(`member-removal-${outcome}-history`);
      if (outcome === "confirmed") {
        await screen.getByRole("link", "Audit events").tap();
        const audit = screen.getByRole("table", "Audit events");
        const revocations = audit.getByRole("row").filter({
          hasText: "API key revoked",
        });
        await expect(revocations).toHaveCount(1);
        await expect(
          revocations.getByRole("cell", REMOVED_MEMBER_ID, { exact: true }),
        ).toBeVisible();
        expect(
          await browser.evaluate(
            () =>
              Array.from(
                document.querySelectorAll<HTMLTableRowElement>(
                  'table[aria-label="Audit events"] tbody tr',
                ),
              )
                .find((row) => row.cells[1]?.textContent === "API key revoked")
                ?.querySelector("code")?.title ?? null,
          ),
        ).toBe(REMOVED_MEMBER_KEY_ID);
        const removal = audit
          .getByRole("row")
          .filter({ has: screen.getByRole("cell", "Member removed") });
        await expect(
          removal.getByRole("cell", REMOVED_MEMBER_ID, { exact: true }),
        ).toBeVisible();
        const membershipId = await browser.evaluate(
          () =>
            Array.from(
              document.querySelectorAll<HTMLTableRowElement>(
                'table[aria-label="Audit events"] tbody tr',
              ),
            )
              .find((row) => row.cells[1]?.textContent === "Member removed")
              ?.cells[3]?.querySelector("code")?.title ?? "",
        );
        expect(isUuidV7(membershipId)).toBe(true);
        await app.screenshot("member-removal-audit");
        await screen.getByRole("link", "API keys").tap();
        await expect(
          screen.getByText("claude-on-laptop · Active"),
        ).toBeVisible();
      }
    });
  }
});

describe("Dev session refresh from work", () => {
  for (const scenario of DEV_SESSION_REFRESH_CASES) {
    for (const mode of ["success", scenario.failureMode] as const) {
      test(`refreshes Dev Sessions after ${scenario.page} (${mode})`, async ({
        app,
        browser,
        screen,
      }) => {
        await app.open("/");
        await browser.evaluate(
          ([key, mode]: [string, DevSessionRefreshMode]) => {
            sessionStorage.setItem(key, mode);
            return null;
          },
          [DEV_SESSION_REFRESH_FIXTURE, mode],
        );
        await screen.getByRole("button", "Sign in with Delino").tap();
        await screen.getByRole("link", "Acme Robotics Owner").tap();
        const devSessions = screen.getByRole("link", "Dev sessions");
        const showEnded = screen.getByRole(
          "checkbox",
          "Show ended dev sessions",
        );
        const table = screen.getByRole("table", "Dev sessions");
        const row = table
          .getByRole("row")
          .filter({ hasText: scenario.session });
        const reads = () =>
          browser.evaluate(() => window.sandrunDevSessionReads ?? []);

        await devSessions.tap();
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        await showEnded.tap();
        await expect(table).toContainText("compiler check");
        const primedReads = await reads();
        expect(primedReads).toContain(false);
        expect(primedReads).toContain(true);

        await screen.getByRole("link", scenario.page).tap();
        const workRow = screen
          .getByRole("table", scenario.page)
          .getByRole("row")
          .filter({ hasText: scenario.workRow });
        await workRow.getByRole("button", scenario.action).tap();
        const dialog = screen.getByRole("alertdialog", scenario.dialog);
        await dialog.getByRole("button", scenario.confirm).tap();

        if (mode !== "success") {
          await expect(dialog.getByText(scenario.error)).toBeVisible();
          await expect(
            dialog.getByRole("button", scenario.confirm),
          ).toBeEnabled();
          await app.screenshot(`${scenario.screenshot}-failure`);
          await dialog.getByRole("button", "Cancel", { exact: true }).tap();
          await expect(dialog).toBeHidden();
          await waitForDialogExit(browser);
          await expect(workRow).toBeVisible();
          await devSessions.tap();
          await expect(
            row.getByRole("cell", scenario.activeState),
          ).toBeVisible();
          await expect(row.getByRole("button", "Delete")).toBeVisible();
          expect(await reads()).toEqual(primedReads);
          return;
        }

        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        await expect(workRow).toBeHidden();
        await devSessions.tap();
        await expect(row).toHaveCount(0);
        const defaultRefresh = await reads();
        expect(defaultRefresh.slice(primedReads.length)).toContain(false);
        await app.screenshot(`${scenario.screenshot}-default`);

        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        expect((await reads()).slice(defaultRefresh.length)).toContain(true);
        await app.screenshot(`${scenario.screenshot}-ended`);
      });
    }
  }
});

describe("Dev session actions while the refresh from work is pending or failing", () => {
  for (const scenario of DEV_SESSION_REFRESH_CASES) {
    for (const mode of DEV_SESSION_READ_MODES) {
      test(`hides the ended session in every warmed filter after ${scenario.page} while the read is ${
        mode === "hold-read" ? "pending" : "failing"
      }`, async ({ app, browser, screen }) => {
        await app.open("/");
        await browser.evaluate(
          ([key, mode]: [string, DevSessionRefreshMode]) => {
            sessionStorage.setItem(key, mode);
            return null;
          },
          [DEV_SESSION_REFRESH_FIXTURE, mode],
        );
        await screen.getByRole("button", "Sign in with Delino").tap();
        await screen.getByRole("link", "Acme Robotics Owner").tap();
        const devSessions = screen.getByRole("link", "Dev sessions");
        const showEnded = screen.getByRole(
          "checkbox",
          "Show ended dev sessions",
        );
        const owner = screen.getByRole("combobox", "Owner");
        const table = screen.getByRole("table", "Dev sessions");
        const row = table
          .getByRole("row")
          .filter({ hasText: scenario.session });
        // The other seeded dev session of the case list that the work
        // mutation does not touch.
        const other = DEV_SESSION_REFRESH_CASES.find(
          (candidate) => candidate !== scenario,
        )!;
        const otherRow = table
          .getByRole("row")
          .filter({ hasText: other.session });
        const pendingReads = () =>
          browser.evaluate(
            () => window.sandrunDevSessionRefresh!.pendingReads().length,
          );
        const selectOwner = async (name: "Everyone" | "Only mine") => {
          await owner.tap();
          await screen.getByRole("option", name, { exact: true }).tap();
        };

        // Warm Everyone and Only mine, each with and without ended sessions.
        await devSessions.tap();
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await showEnded.tap();
        await expect(table).toContainText("compiler check");
        await selectOwner("Only mine");
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.activeState)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toBeVisible();

        await screen.getByRole("link", scenario.page).tap();
        const workRow = screen
          .getByRole("table", scenario.page)
          .getByRole("row")
          .filter({ hasText: scenario.workRow });
        await workRow.getByRole("button", scenario.action).tap();
        const dialog = screen.getByRole("alertdialog", scenario.dialog);
        await dialog.getByRole("button", scenario.confirm).tap();
        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        await expect(workRow).toBeHidden();

        // Everyone, without ended sessions: the read is pending or failing,
        // and the cache has dropped the ended session but not the other one.
        await devSessions.tap();
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await expect(row).toHaveCount(0);
        await expect(table.getByRole("button", "Delete")).toHaveCount(1);
        if (mode === "hold-read") {
          await expect.poll(pendingReads).toBeGreaterThan(0);
        } else {
          await expect(
            screen.getByRole("button", "Try again", { exact: true }),
          ).toBeVisible();
          await expect(row).toHaveCount(0);
        }
        await app.screenshot(`${scenario.screenshot}-${mode}-everyone-default`);

        // Everyone, with ended sessions: terminal and without Delete, while
        // the other cached rows stay.
        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("cell", scenario.activeState)).toHaveCount(
          0,
        );
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await expect(table).toContainText("compiler check");
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await app.screenshot(`${scenario.screenshot}-${mode}-everyone-ended`);

        // Only mine, with ended sessions.
        await selectOwner("Only mine");
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await app.screenshot(`${scenario.screenshot}-${mode}-mine-ended`);

        // Only mine, without ended sessions.
        await showEnded.tap();
        await expect(row).toHaveCount(0);
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await app.screenshot(`${scenario.screenshot}-${mode}-mine-default`);

        // The replacement reads succeed: the lists show the terminal result.
        await browser.evaluate(() => {
          window.sandrunDevSessionRefresh!.settleReads();
          return null;
        });
        // Opening a list that failed to refresh reads it again.
        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await selectOwner("Everyone");
        await expect(row.getByRole("cell", scenario.endedState)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toHaveCount(0);
        await showEnded.tap();
        await expect(row).toHaveCount(0);
        await expect(
          otherRow.getByRole("cell", other.activeState),
        ).toBeVisible();
        await app.screenshot(`${scenario.screenshot}-${mode}-settled`);
      });
    }
  }
});

describe("Dev session deletion while the refresh is pending or failing", () => {
  const label = DEV_SESSION_REFRESH_CASES[1].session;

  for (const mode of [...DEV_SESSION_READ_MODES, "fail-delete"] as const) {
    test(`shows the Delete result on Dev sessions (${mode})`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, mode]: [string, DevSessionRefreshMode]) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        [DEV_SESSION_REFRESH_FIXTURE, mode],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await screen.getByRole("link", "Acme Robotics Owner").tap();
      await screen.getByRole("link", "Dev sessions").tap();
      const showEnded = screen.getByRole("checkbox", "Show ended dev sessions");
      const table = screen.getByRole("table", "Dev sessions");
      const row = table.getByRole("row").filter({ hasText: label });
      await expect(row.getByRole("button", "Delete")).toBeVisible();
      await showEnded.tap();
      await expect(table).toContainText("compiler check");
      await showEnded.tap();

      await row.getByRole("button", "Delete").tap();
      const dialog = screen.getByRole(
        "alertdialog",
        "Delete this dev session?",
      );
      await dialog.getByRole("button", "Delete dev session").tap();

      if (mode === "fail-delete") {
        await expect(
          dialog.getByText("Fixture rejected deletion."),
        ).toBeVisible();
        await app.screenshot("dev-session-delete-rejected");
        await dialog.getByRole("button", "Cancel", { exact: true }).tap();
        await expect(row.getByRole("cell", "Running")).toBeVisible();
        await expect(row.getByRole("button", "Delete")).toBeVisible();
        return;
      }

      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(row).toHaveCount(0);
      await app.screenshot(`dev-session-delete-${mode}-default`);
      await showEnded.tap();
      await expect(row.getByRole("cell", "Ended")).toBeVisible();
      await expect(row.getByRole("cell", "Session deleted")).toBeVisible();
      await expect(row.getByRole("button", "Delete")).toHaveCount(0);
      await app.screenshot(`dev-session-delete-${mode}-ended`);
    });
  }
});

describe("member names in Audit and Dev Sessions", () => {
  test("keeps fallback labels on a roster error and uses names from the recovered roster", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/audit`);

    const audit = screen.getByRole("table", "Audit events");
    await expect(audit).toContainText("Mina Kim");
    await expect(audit).toContainText("mock-user-nora");

    await screen.getByRole("link", "Members").tap();
    await expect(
      screen.getByText("Some members are not shown yet."),
    ).toBeVisible();
    await screen.getByRole("button", "Try again").tap();
    await expect(screen.getByText("Nora Lee")).toBeVisible();

    await screen.getByRole("link", "Audit events").tap();
    await expect(audit).toContainText("Nora Lee");
    await expect(screen.getByText("mock-user-nora")).toBeHidden();

    await screen.getByRole("link", "Dev sessions").tap();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    await expect(screen.getByRole("table", "Dev sessions")).toContainText(
      "Mina Kim (you)",
    );
    await expect(screen.getByRole("cell", "Nora Lee")).toBeVisible();
  });
});

describe("keyboard scrolling in tables", () => {
  const workTables = [
    {
      path: "/requests",
      tableName: "Requests",
      state: "Ended",
      action: "Cancel",
      empty: "No requests match",
    },
    {
      path: "/runners",
      tableName: "Runners",
      state: "Deleted",
      action: "Delete",
      empty: "No runners match",
    },
    {
      path: "/dev-sessions",
      tableName: "Dev sessions",
      state: "Canceled",
      action: "Delete",
      empty: "No dev sessions",
    },
  ];

  async function tabToTableRegion(
    {
      browser,
      screen,
    }: Pick<WebFixtures, "browser"> & Pick<TestFixtures, "screen">,
    regionName: string,
  ) {
    const region = screen.getByRole("region", regionName, { exact: true });
    // Tab from the page to the region without focusing it programmatically.
    for (let stop = 0; stop < 40; stop += 1) {
      await browser.keyboard.press("Tab");
      const label = await browser.evaluate(
        () => document.activeElement?.getAttribute("aria-label") ?? null,
      );
      if (label === regionName) break;
    }
    await expect(region).toBeFocused();
  }

  for (const scenario of [
    { path: "", tableName: "Waiting requests", lastColumn: "Waiting" },
    { path: "", tableName: "Devices", lastColumn: "SandRun runners" },
    { path: "/audit", tableName: "Audit events", lastColumn: "Affected user" },
    ...workTables.map((table) => ({ ...table, lastColumn: "Actions" })),
  ]) {
    const { path, tableName, lastColumn } = scenario;
    test(`scrolls the ${tableName} table with the arrow keys at 320 px`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.setViewport({ width: 320, height: 844 });
      await app.open(`/orgs/${ACME}${path}`);

      const table = screen.getByRole("table", tableName, { exact: true });
      if ("state" in scenario) {
        if (path === "/dev-sessions") {
          await table.getByRole("button", "Delete", { exact: true }).tap();
          const dialog = screen.getByRole(
            "alertdialog",
            "Delete this dev session?",
          );
          await dialog.getByRole("button", "Delete dev session").tap();
          await expect(dialog).toBeHidden();
          await expect(screen.getByText(scenario.empty)).toBeVisible();
          await waitForDialogExit(browser);
          await screen.getByRole("checkbox", "Show ended dev sessions").tap();
        } else {
          await screen.getByRole("combobox", "State").tap();
          await screen
            .getByRole("option", scenario.state, { exact: true })
            .tap();
        }
        await expect(
          table.getByRole("cell", scenario.state, { exact: true }),
        ).toBeVisible();
        await expect(table.getByRole("button")).toHaveCount(0);
      }

      const regionName = `${tableName} table`;
      const region = screen.getByRole("region", regionName, { exact: true });
      await expect(region).toHaveAttribute("tabindex", "0");
      await expect(
        region
          .getByRole("table", tableName, { exact: true })
          .getByRole("columnheader", lastColumn),
      ).toBeVisible();

      await tabToTableRegion({ browser, screen }, regionName);
      const focusedLabel = () =>
        browser.evaluate(
          () => document.activeElement?.getAttribute("aria-label") ?? null,
        );

      const metrics = await browser.evaluate(() => {
        const region = document.activeElement!;
        const style = getComputedStyle(region);
        return {
          overflow: region.scrollWidth - region.clientWidth,
          ring: `${style.outlineStyle} ${style.outlineWidth}`,
          scrollLeft: region.scrollLeft,
        };
      });
      expect(metrics.overflow).toBeGreaterThan(0);
      expect(metrics.ring).toBe("solid 2px");
      expect(metrics.scrollLeft).toBe(0);

      const scrollLeft = () =>
        browser.evaluate(() => document.activeElement?.scrollLeft ?? 0);
      // Wait for the first native scroll animation to finish before reversing it.
      await browser.evaluate(() => {
        const region = document.activeElement!;
        region.addEventListener(
          "scrollend",
          () => region.setAttribute("data-test-scroll-ended", ""),
          { once: true },
        );
        return null;
      });
      await browser.keyboard.press("ArrowRight");
      await expect(region).toHaveAttribute("data-test-scroll-ended", "");
      expect(await scrollLeft()).toBeGreaterThan(10);
      await browser.keyboard.press("ArrowLeft");
      await expect.poll(scrollLeft).toBe(0);
      await expect(region).toBeFocused();

      await browser.keyboard.press("Tab");
      expect(await focusedLabel()).not.toBe(regionName);
      await browser.keyboard.press("Shift+Tab");
      await expect(region).toBeFocused();
      await browser.keyboard.press("Shift+Tab");
      expect(await focusedLabel()).not.toBe(regionName);
    });
  }

  for (const { path, tableName, action, empty } of workTables) {
    test(`tabs from the ${tableName} region to its first row action`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.setViewport({ width: 320, height: 844 });
      await app.open(`/orgs/${ACME}${path}`);

      const regionName = `${tableName} table`;
      const region = screen.getByRole("region", regionName, { exact: true });
      const firstAction = region
        .getByRole("button", action, { exact: true })
        .first();
      await expect(firstAction).toBeVisible();
      await tabToTableRegion({ browser, screen }, regionName);
      await browser.keyboard.press("Tab");
      await expect(firstAction).toBeFocused();
    });

    test(`omits the ${tableName} region from the empty view`, async ({
      app,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${GLOBEX}${path}`);

      await expect(screen.getByText(empty, { exact: true })).toBeVisible();
      await expect(
        screen.getByRole("region", `${tableName} table`, { exact: true }),
      ).toHaveCount(0);
    });
  }

  test("omits the table regions on empty overview and audit pages", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}`);

    await expect(screen.getByRole("status", "Queue updates")).toContainText(
      "Live",
    );
    await expect(screen.getByText("No request is waiting")).toBeVisible();
    await expect(screen.getByRole("status", "Loading the queue")).toBeHidden();
    await expect(
      screen.getByRole("status", "Loading the runners"),
    ).toBeHidden();
    await expect(
      screen.getByText("OwnSand link required", { exact: true }),
    ).toBeVisible();
    await expect(
      screen.getByRole("region", "Waiting requests table"),
    ).toBeHidden();
    await expect(screen.getByRole("region", "Devices table")).toBeHidden();

    await app.open(`/orgs/${GLOBEX}/audit`);
    await expect(screen.getByText("No audit events")).toBeVisible();
    await expect(screen.getByRole("region", "Audit events table")).toBeHidden();
  });
});

describe("requests", () => {
  test("shows both remaining requests after Show more", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.request-pagination", "enabled");
      return null;
    });
    await app.open(`/orgs/${NORTHWIND}/requests`);

    const table = screen.getByRole("table", "Requests");
    const showMore = screen.getByRole("button", "Show more");
    await expect(table.getByText("request-50", { exact: true })).toBeVisible();
    await expect(table.getByText("request-51", { exact: true })).toBeHidden();
    await showMore.tap();

    await expect(table.getByText("request-51", { exact: true })).toBeVisible();
    await expect(table.getByText("request-52", { exact: true })).toBeVisible();
    await expect(showMore).toBeHidden();
  });

  test("shows the terminal state of a repeated request in its original row", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.request-pagination", "terminal-overlap");
      return null;
    });
    await app.open(`/orgs/${GLOBEX}/requests`);

    const table = screen.getByRole("table", "Requests");
    const showMore = screen.getByRole("button", "Show more");
    const queued = table.getByRole("row").filter({
      has: screen.getByText("request-49", { exact: true }),
    });
    const terminal = table.getByRole("row").filter({
      has: screen.getByText("request-25", { exact: true }),
    });
    const sources = () =>
      browser.evaluate(() =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Requests"] tbody td:nth-child(4)',
          ),
          (cell) => cell.textContent,
        ),
      );
    const firstPage = Array.from({ length: 50 }, (_, i) => `request-${i + 1}`);

    await expect(terminal.getByRole("button", "Cancel")).toBeVisible();
    await screen.getByRole("checkbox", "Show ended requests").tap();
    await showMore.tap();

    await expect(
      terminal.getByRole("cell", "Expired", { exact: true }),
    ).toBeVisible();
    await expect(
      terminal.getByRole("cell", "Maximum queue wait reached"),
    ).toBeVisible();
    await expect(
      terminal.getByRole("cell", "2 min", { exact: true }),
    ).toBeVisible();
    await expect(terminal.getByRole("button", "Cancel")).toBeHidden();
    await expect(queued.getByRole("button", "Cancel")).toBeVisible();
    expect(await sources()).toEqual(firstPage);

    await showMore.tap();
    await expect(table.getByText("request-51", { exact: true })).toBeVisible();
    await expect(showMore).toBeHidden();
    await expect(queued.getByRole("button", "Cancel")).toBeVisible();
    await expect(
      terminal.getByRole("cell", "Expired", { exact: true }),
    ).toBeVisible();
    await expect(terminal.getByRole("button", "Cancel")).toBeHidden();
    expect(await sources()).toEqual([...firstPage, "request-51"]);
  });

  test("shows only requests that match the selected kind and state", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/requests`);

    const requests = screen.getByRole("table", "Requests");
    const requestIds = () =>
      browser.evaluate(() =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Requests"] tbody td:first-child code[title]',
          ),
          (code) => code.getAttribute("title"),
        ),
      );
    await expect(requests).toContainText("sess_codex_4711");
    await expect(requests).toContainText("build (ubuntu)");
    await expect
      .poll(requestIds)
      .toEqual([
        MOCK_IDS.runningJob,
        MOCK_IDS.queuedJob,
        MOCK_IDS.queuedAgent,
        MOCK_IDS.queuedDev,
      ]);

    await screen.getByRole("combobox", "Kind").tap();
    await screen.getByRole("option", "GitHub job").tap();
    await expect
      .poll(requestIds)
      .toEqual([MOCK_IDS.runningJob, MOCK_IDS.queuedJob]);

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "Queued").tap();
    await expect.poll(requestIds).toEqual([MOCK_IDS.queuedJob]);
  });

  test("shows active requests in queue order before ended requests", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1280, height: 900 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, REQUEST_HISTORY_ORDER_FIXTURE);
    await app.open(`/orgs/${ACME}/requests`);

    await expect(
      screen.getByText(
        "Each request is one GitHub Actions job, agent session or dev session. Active requests appear by priority, highest first, then by queue time, oldest first. When shown, ended requests follow, most recently ended first.",
        { exact: true },
      ),
    ).toBeVisible();

    const table = screen.getByRole("table", "Requests");
    const endedRequest = screen.getByText("acme-robotics/site · deploy", {
      exact: true,
    });
    const newerEndedRequest = screen.getByText(NEWER_ENDED_REQUEST_SOURCE, {
      exact: true,
    });
    const sources = () =>
      browser.evaluate(() =>
        Array.from(
          document.querySelectorAll(
            'table[aria-label="Requests"] tbody td:nth-child(4)',
          ),
          (cell) => cell.textContent,
        ),
      );
    const activeSources = [
      "acme-robotics/firmware · build (ubuntu)",
      "acme-robotics/firmware · test (ubuntu)",
      "sess_codex_4711",
      "—",
    ];
    await expect(table).toContainText("build (ubuntu)");
    await expect(endedRequest).toBeHidden();
    await expect(newerEndedRequest).toBeHidden();
    expect(await sources()).toEqual(activeSources);
    await app.screenshot("requests-active-order");
    await screen.getByRole("checkbox", "Show ended requests").tap();
    await expect(table).toContainText("deploy");
    const queuedJob = table
      .getByRole("row")
      .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
    await expect(queuedJob.getByRole("button", "Cancel")).toBeVisible();
    await expect(endedRequest).toBeVisible();
    await expect(newerEndedRequest).toBeVisible();
    const runningJob = table.getByRole("row").filter({
      hasText: "acme-robotics/firmware · build (ubuntu)",
    });
    const endedJob = table.getByRole("row").filter({ has: endedRequest });
    await expect(
      runningJob.getByRole("cell", "1 min", { exact: true }),
    ).toBeVisible();
    await expect(
      endedJob.getByRole("cell", "3 min", { exact: true }),
    ).toBeVisible();
    expect(await sources()).toEqual([
      ...activeSources,
      NEWER_ENDED_REQUEST_SOURCE,
      "acme-robotics/site · deploy",
    ]);
    await app.screenshot("requests-active-and-ended-order");
    await screen.getByRole("checkbox", "Show ended requests").tap();
    await expect(table).toContainText("build (ubuntu)");
    await expect(endedRequest).toBeHidden();
    await expect(newerEndedRequest).toBeHidden();
    expect(await sources()).toEqual(activeSources);
  });
});

describe("work management dialogs and organization role refresh", () => {
  function focusTab() {
    // Age cached data before triggering the normal tab-focus refresh.
    const now = Date.now;
    Date.now = () => now() + 10_001;
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "hidden",
    });
    window.dispatchEvent(new Event("visibilitychange"));
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
    window.dispatchEvent(new Event("visibilitychange"));
    return null;
  }

  async function openWorkDialog(
    { app, browser, screen }: WebFixtures & Pick<TestFixtures, "screen">,
    opening: (typeof workDialogOpenings)[number],
  ) {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, WORK_DIALOG_PERMISSION_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    const path = `/orgs/${ACME}/${opening.page}`;
    await app.open(path);

    const row = screen
      .getByRole(opening.rowRole)
      .filter({ hasText: opening.row });
    const opener = (
      opening.opener === "Create runner profile" ? screen : row
    ).getByRole("button", opening.opener, { exact: true });
    const dialog = screen.getByRole(opening.role, opening.title);
    await opener.tap();
    await expect(dialog).toBeVisible();

    const refreshRole = async (role: Role) => {
      const readCount = await browser.evaluate((next) => {
        const fixture = window.sandrunWorkDialogPermissionFixture!;
        const count = fixture.organizationReads.length;
        fixture.setRole(next);
        return count;
      }, role);
      await browser.evaluate(focusTab);
      await expect
        .poll(() =>
          browser.evaluate(
            (previous) =>
              window.sandrunWorkDialogPermissionFixture!.organizationReads.slice(
                previous,
              ),
            readCount,
          ),
        )
        .toEqual([role]);
    };
    const mutations = () =>
      browser.evaluate(() =>
        window.sandrunWorkDialogPermissionFixture!.mutations.map(
          ({ method }) => method,
        ),
      );
    return { path, row, opener, dialog, refreshRole, mutations };
  }

  for (const opening of workDialogOpenings) {
    test(`dismisses ${opening.title} on downgrade and requires a new opening`, async ({
      app,
      browser,
      screen,
    }) => {
      const { path, row, opener, dialog, refreshRole, mutations } =
        await openWorkDialog({ app, browser, screen }, opening);
      const name = dialog.getByLabel("Name", { exact: true });
      if (opening.draftDefault !== undefined) await name.fill("unsent-draft");

      await refreshRole(Role.MEMBER);
      await expect(dialog).toHaveCount(0);
      await expect(opener).toHaveCount(0);
      await expect(row).toBeVisible();
      await expect(browser).toHaveURL(path);
      expect(await mutations()).toEqual([]);
      await app.screenshot(
        `work-dialog-member-${opening.page}-${opening.opener.toLowerCase().replaceAll(" ", "-")}`,
      );

      await refreshRole(Role.ADMIN);
      await expect(opener).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await waitForDialogExit(browser);
      await opener.tap();
      await expect(dialog).toBeVisible();
      if (opening.draftDefault !== undefined) {
        await expect(name).toHaveValue(opening.draftDefault);
      }
      expect(await mutations()).toEqual([]);
    });
  }

  async function refreshWorkList(
    browser: WebFixtures["browser"],
    mode: WorkListMode,
  ) {
    const before = await browser.evaluate((next) => {
      const fixture = window.sandrunWorkDialogPermissionFixture!;
      fixture.setWorkListMode(next);
      return fixture.workListReads.length;
    }, mode);
    await browser.evaluate(focusTab);
    await expect
      .poll(() =>
        browser.evaluate(
          (count) =>
            window.sandrunWorkDialogPermissionFixture!.workListReads.slice(
              count,
            ),
          before,
        ),
      )
      .toContain(mode);
  }

  for (const { opening, method, modes } of [
    {
      opening: runnerDelete,
      method: "DeleteRunner",
      modes: ["ended", "missing", "deleting"],
    },
    {
      opening: ownSessionDelete,
      method: "DeleteDevSession",
      modes: ["ended", "missing"],
    },
  ] as const) {
    for (const mode of modes) {
      test(`withdraws the ${opening.page} deletion confirmation when the row is ${mode}`, async ({
        app,
        browser,
        screen,
      }) => {
        const { dialog, row, opener, mutations } = await openWorkDialog(
          { app, browser, screen },
          opening,
        );
        await app.screenshot(`${opening.page}-delete-before-${mode}`);
        // Keep the original button to attempt submission after its dialog closes.
        await browser.evaluate((name) => {
          const button = Array.from(
            document.querySelectorAll<HTMLButtonElement>(
              '[role="alertdialog"] button',
            ),
          ).find((element) => element.textContent?.trim() === name);
          if (!button) throw new Error("Missing delete confirmation button");
          document.addEventListener(
            "attempt-stale-delete",
            () => button.click(),
            { once: true },
          );
          return null;
        }, opening.action);
        await refreshWorkList(browser, mode);

        await expect(dialog).toHaveCount(0);
        await expect(opener).toHaveCount(0);
        if (mode === "missing") {
          await expect(row).toHaveCount(0);
        } else {
          await expect(row).toBeVisible();
        }
        await browser.evaluate(() =>
          document.dispatchEvent(new Event("attempt-stale-delete")),
        );
        expect(await mutations()).toEqual([]);
        await app.screenshot(`${opening.page}-delete-after-${mode}`);
      });
    }

    for (const mode of ["active", "unavailable"] as const) {
      const outcome =
        mode === "active"
          ? "a refresh that keeps the row active"
          : "a transient refresh failure";
      test(`keeps the ${opening.page} deletion confirmation after ${outcome}`, async ({
        app,
        browser,
        screen,
      }) => {
        const { dialog, mutations } = await openWorkDialog(
          { app, browser, screen },
          opening,
        );
        await refreshWorkList(browser, mode);
        if (mode === "unavailable") {
          await expect(
            screen.getByText(/The last refresh failed/),
          ).toBeVisible();
          await browser.evaluate(() => {
            window.sandrunWorkDialogPermissionFixture!.setWorkListMode(
              "active",
            );
            return null;
          });
        }
        await expect(dialog).toBeVisible();
        await app.screenshot(`${opening.page}-delete-after-${mode}`);
        await dialog.getByRole("button", opening.action).tap();
        await expect.poll(mutations).toEqual([method]);
      });
    }
  }

  test("keeps a profile draft across a refresh that preserves permission", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, refreshRole, mutations } = await openWorkDialog(
      { app, browser, screen },
      editProfile,
    );
    const name = dialog.getByLabel("Name", { exact: true });
    await name.fill("linux-build-updated");

    await refreshRole(Role.ADMIN);
    await expect(dialog).toBeVisible();
    await expect(name).toHaveValue("linux-build-updated");
    await app.screenshot("work-dialog-admin-profile-draft");
    await dialog.getByRole("button", editProfile.action).tap();
    await expect.poll(mutations).toEqual(["UpdateRunnerProfile"]);
  });

  test("keeps the caller's dev session confirmation on downgrade", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, refreshRole, mutations } = await openWorkDialog(
      { app, browser, screen },
      ownSessionDelete,
    );

    await refreshRole(Role.MEMBER);
    await expect(dialog).toBeVisible();
    await app.screenshot("work-dialog-member-own-dev-session");
    await dialog.getByRole("button", ownSessionDelete.action).tap();
    await expect.poll(mutations).toEqual(["DeleteDevSession"]);
  });

  test("replays dev session deletion through the mock without a second audit event", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, row } = await openWorkDialog(
      { app, browser, screen },
      ownSessionDelete,
    );
    await dialog.getByRole("button", ownSessionDelete.action).tap();
    await expect(dialog).toBeHidden();
    await browser.evaluate(async () => {
      await window.sandrunWorkDialogPermissionFixture!.replayOwnSessionDeletion();
      return null;
    });
    await waitForDialogExit(browser);

    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    await expect(
      row.getByRole("cell", "Canceled", { exact: true }),
    ).toBeVisible();
    await expect(row.getByRole("cell", "Canceled by user")).toBeVisible();
    await app.screenshot("dev-session-after-deletion-replay");

    await screen.getByRole("link", "Audit events").tap();
    const audit = screen.getByRole("table", "Audit events");
    const deletions = audit.getByRole("cell", "Dev session deleted");
    await expect(deletions).toHaveCount(1);
    await expect(deletions).toBeVisible();
    await app.screenshot("audit-after-dev-session-deletion-replay");
  });
});

describe("request cancellation", () => {
  async function openRequests({
    app,
    browser,
    screen,
  }: WebFixtures & Pick<TestFixtures, "screen">) {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, REQUEST_CANCELLATION_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/requests`);
    const table = screen.getByRole("table", "Requests");
    const job = table
      .getByRole("row")
      .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
    const agent = table.getByRole("row").filter({ hasText: "sess_codex_4711" });
    const cancel = job.getByRole("button", "Cancel", { exact: true });
    const dialog = screen.getByRole("alertdialog", "Cancel this request?");
    const confirm = dialog.getByRole("button", "Cancel request");
    const notice = screen.getByText("The request is no longer queued.");
    const cancellations = () =>
      browser.evaluate(
        () => window.sandrunRequestCancellationFixture!.state.cancellations,
      );
    const refreshCalls = () =>
      browser.evaluate(
        () => window.sandrunRequestCancellationFixture!.state.refreshCalls,
      );

    await cancel.tap();
    await confirm.tap();
    await expect.poll(cancellations).toEqual([MOCK_IDS.queuedJob]);
    return {
      job,
      agent,
      cancel,
      dialog,
      confirm,
      notice,
      cancellations,
      refreshCalls,
    };
  }

  test("retires Cancel when the request leaves the queue during confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, cancel, dialog, notice, cancellations, refreshCalls } =
      await openRequests({ app, browser, screen });
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeCancellation("running");
      return null;
    });
    await expect.poll(refreshCalls).toBe(1);
    await expect(dialog).toHaveCount(0);
    await expect(notice).toBeVisible();
    await expect(
      job.getByRole("cell", "Queued", { exact: true }),
    ).toBeVisible();
    await expect(cancel).toHaveCount(0);
    await app.screenshot("request-cancellation-rejected-during-refresh");

    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeRefresh();
      return null;
    });
    await expect(
      job.getByRole("cell", "Running", { exact: true }),
    ).toBeVisible();
    await expect(cancel).toHaveCount(0);
    expect(await cancellations()).toEqual([MOCK_IDS.queuedJob]);
    await app.screenshot("request-cancellation-refreshed-to-running");
  });

  test("keeps a stale cancellation hidden and allows a failed list refresh to be retried", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, cancel, dialog, notice } = await openRequests({
      app,
      browser,
      screen,
    });
    await browser.evaluate(() => {
      const fixture = window.sandrunRequestCancellationFixture!;
      fixture.completeCancellation("ended");
      fixture.completeRefresh(true);
      return null;
    });
    const retry = screen.getByRole("button", "Try again", { exact: true });
    await expect(retry).toBeEnabled();
    await expect(dialog).toHaveCount(0);
    await expect(notice).toBeVisible();
    await expect(job).toBeVisible();
    await expect(cancel).toHaveCount(0);
    await app.screenshot("request-cancellation-list-recovery-available");

    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeRefresh();
      return null;
    });
    await waitForDialogExit(browser);
    await retry.tap();
    await expect(job).toHaveCount(0);
  });

  for (const [outcome, destination] of [
    ["running", "Running"],
    ["ended", "Ended"],
  ] as const) {
    test(`finds the transitioned request with the ${destination} filter`, async ({
      app,
      browser,
      screen,
    }) => {
      const { job, agent, notice } = await openRequests({
        app,
        browser,
        screen,
      });
      await browser.evaluate((outcome) => {
        const fixture = window.sandrunRequestCancellationFixture!;
        fixture.completeCancellation(outcome);
        fixture.completeRefresh();
        return null;
      }, outcome);
      await expect(notice).toBeVisible();
      await waitForDialogExit(browser);

      if (outcome === "ended") {
        await screen.getByRole("checkbox", "Show ended requests").tap();
      }
      const stateFilter = screen.getByRole("combobox", "State");
      await stateFilter.tap();
      await screen.getByRole("option", destination, { exact: true }).tap();
      await expect(
        job.getByRole("cell", destination, { exact: true }),
      ).toBeVisible();
      await expect(
        job.getByRole("button", "Cancel", { exact: true }),
      ).toBeHidden();
      await app.screenshot(`request-cancellation-filter-${outcome}`);

      await stateFilter.tap();
      await screen.getByRole("option", "Queued", { exact: true }).tap();
      await expect(agent).toBeVisible();
      await expect(job).toHaveCount(0);
      await app.screenshot(`request-cancellation-queued-after-${outcome}`);
    });
  }

  test("allows cancellation again after the request returns to the queue", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, cancel, dialog, confirm, cancellations, refreshCalls } =
      await openRequests({ app, browser, screen });
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeCancellation(
        "requeued",
      );
      return null;
    });
    await expect.poll(refreshCalls).toBe(1);
    await expect(dialog).toHaveCount(0);
    await expect(cancel).toHaveCount(0);
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeRefresh();
      return null;
    });

    await expect(cancel).toBeVisible();
    await waitForDialogExit(browser);
    await cancel.tap();
    await confirm.tap();
    await expect(job).toHaveCount(0);
    expect(await cancellations()).toEqual([
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedJob,
    ]);
    // The first confirmation targeted attempt 0; after the requeue to attempt
    // 1 the fresh confirmation must carry the new count.
    expect(
      await browser.evaluate(
        () =>
          window.sandrunRequestCancellationFixture!.state.expectedStartAttempts,
      ),
    ).toEqual([0, 1]);
  });

  test("refreshes the list after a late rejection and preserves the next confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, agent, dialog, confirm, notice, cancellations, refreshCalls } =
      await openRequests({ app, browser, screen });
    await browser.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await waitForDialogExit(browser);
    await agent.getByRole("button", "Cancel", { exact: true }).tap();
    await expect(dialog).toBeVisible();
    await browser.evaluate(() => {
      const fixture = window.sandrunRequestCancellationFixture!;
      fixture.completeCancellation("running");
      fixture.completeRefresh();
      return null;
    });
    await expect.poll(refreshCalls).toBe(1);
    await expect(job.getByText("Running", { exact: true })).toBeVisible();
    await expect(notice).toHaveCount(0);
    await expect(confirm).toBeEnabled();
    await app.screenshot(
      "request-cancellation-next-confirmation-after-late-rejection",
    );

    await confirm.tap();
    await expect(dialog).toHaveCount(0);
    await expect(agent).toHaveCount(0);
    expect(await cancellations()).toEqual([
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedAgent,
    ]);
  });

  test("retries transient cancellation failures and refreshes after success", async ({
    app,
    browser,
    screen,
  }) => {
    const { job, dialog, confirm, cancellations } = await openRequests({
      app,
      browser,
      screen,
    });
    await browser.evaluate(() => {
      window.sandrunRequestCancellationFixture!.completeCancellation(
        "unavailable",
      );
      return null;
    });
    await expect(
      dialog.getByText(
        "SandRun is not available right now. Try again in a moment.",
      ),
    ).toBeVisible();
    await expect(confirm).toBeEnabled();
    await app.screenshot("request-cancellation-transient-retry");

    await confirm.tap();
    await expect(dialog).toHaveCount(0);
    await expect(job).toHaveCount(0);
    expect(await cancellations()).toEqual([
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedJob,
    ]);
    await app.screenshot("request-cancellation-list-after-success");
  });
});

describe("integrations", () => {
  for (const opening of integrationOpenings) {
    test(`closes ${opening.title} when the organization role becomes member`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate(
        ({ key, mode }) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        {
          key: INTEGRATION_PERMISSION_FIXTURE,
          mode: opening.opener === "Link OwnSand" ? "unlinked" : "linked",
        },
      );
      const path = `/orgs/${ACME}/integrations`;
      await app.open(path);

      const scope = opening.row
        ? screen.getByRole("listitem").filter({ hasText: opening.row })
        : screen;
      const opener = scope.getByRole("button", opening.opener);
      const dialog = screen.getByRole(opening.role, opening.title);
      await opener.tap();
      await expect(dialog).toBeVisible();
      if (opening.draftField) {
        await dialog
          .getByLabel(opening.draftField, { exact: true })
          .fill("unsent-draft");
      }
      if (opening.credential) {
        await dialog
          .getByLabel(opening.credential, { exact: true })
          .fill("synthetic-unsent-key");
      }
      if (opening.opener === "Change runner group") {
        await expect(
          dialog.getByRole("combobox", "Runner group"),
        ).toBeVisible();
      }

      const refreshRole = async (role: Role) => {
        const readCount = await browser.evaluate((next) => {
          const fixture = window.sandrunIntegrationPermissionFixture!;
          const count = fixture.organizationReads.length;
          fixture.setRole(next);
          // Make the cached role stale and exercise React Query's tab-focus refresh.
          const now = Date.now;
          Date.now = () => now() + 10_001;
          Object.defineProperty(document, "visibilityState", {
            configurable: true,
            value: "hidden",
          });
          window.dispatchEvent(new Event("visibilitychange"));
          Reflect.deleteProperty(document, "visibilityState");
          window.dispatchEvent(new Event("visibilitychange"));
          return count;
        }, role);
        await expect
          .poll(() =>
            browser.evaluate(
              (previous) =>
                window.sandrunIntegrationPermissionFixture!.organizationReads.slice(
                  previous,
                ),
              readCount,
            ),
          )
          .toEqual([role]);
      };

      if (opening.opener === "Replace API key") {
        await refreshRole(Role.ADMIN);
        await expect(dialog).toBeVisible();
        await app.screenshot("integration-admin-refresh-retains-draft");
      }

      await refreshRole(Role.MEMBER);
      await expect(dialog).toBeHidden();
      await expect(opener).toBeHidden();
      await expect(browser).toHaveURL(path);
      await expect(
        screen.getByRole("heading", "Integrations", { level: 1 }),
      ).toBeVisible();
      // The opener of an agent integration form is gone, so the heading takes
      // the focus.
      if (
        opening.mutation === "CreateAgentIntegration" ||
        opening.mutation === "UpdateAgentIntegration"
      ) {
        await expect(
          screen.getByRole("heading", "Integrations", { level: 1 }),
        ).toBeFocused();
      }
      await expect(screen.getByText("acme-robotics · Active")).toBeVisible();
      await expect(screen.getByText("claude-team · Claude Code")).toBeVisible();
      await app.screenshot(`integration-member-${opening.mutation}`);

      await refreshRole(Role.ADMIN);
      await expect(opener).toBeVisible();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await opener.tap();
      await expect(dialog).toBeVisible();
      if (opening.draftField) {
        await expect(
          dialog.getByLabel(opening.draftField, { exact: true }),
        ).toHaveValue("");
      }
      if (opening.opener === "Replace API key") {
        await app.screenshot("integration-admin-reopen-empty");
      }
      expect(
        await browser.evaluate(
          () => window.sandrunIntegrationPermissionFixture!.mutations,
        ),
      ).toEqual([]);
    });
  }

  test("offers a newly created integration in the runner profile form", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/integrations`);
    await expect(screen.getByText("No agent integrations")).toBeVisible();

    await screen.getByRole("button", "Create agent integration").tap();
    const integration = screen.getByRole(
      "dialog",
      "Create an agent integration",
    );
    await integration.getByLabel("Name").tap();
    await browser.keyboard.type("first-integration");
    await integration.getByLabel("Environment key", { exact: true }).tap();
    await browser.keyboard.type("fixture-key");
    await integration.getByRole("button", "Create integration").tap();
    await expect(
      screen.getByText("first-integration · Claude Code"),
    ).toBeVisible();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Runner profiles").tap();
    await screen.getByRole("button", "Create runner profile").tap();
    const profile = screen.getByRole("dialog", "Create a runner profile");
    await profile.getByRole("combobox", "Workload kind").tap();
    await screen.getByRole("option", "Agent session").tap();
    await profile.getByRole("combobox", "Agent integration").tap();
    await expect(
      screen.getByRole("option", "first-integration (Claude Code)"),
    ).toBeVisible();
  });

  test("fits agent integration titles and actions on narrow screens", async ({
    app,
    browser,
    screen,
  }) => {
    const longName = "W".repeat(64);
    const list = screen.getByRole("list", "Agent integrations");
    const measureTitle = async (name: string) => {
      const titleText = `${name} · Claude Code`;
      await expect(list.getByText(titleText, { exact: true })).toBeVisible();
      return browser.evaluate(
        ({ name, titleText }) => {
          const list = document.querySelector(
            'ul[aria-label="Agent integrations"]',
          );
          const title = Array.from(
            list?.querySelectorAll(".list-title") ?? [],
          ).find((title) => title.textContent === titleText);
          const column = title?.closest(".list-main");
          const row = title?.closest("li");
          if (!list || !title?.firstChild || !column || !row) {
            throw new Error(`Missing agent integration row for ${name}`);
          }

          const range = document.createRange();
          range.setStart(title.firstChild, 0);
          range.setEnd(title.firstChild, name.length);
          const nameLines = range.getClientRects().length;
          range.selectNodeContents(title);
          const fragments = Array.from(range.getClientRects());
          const actions = Array.from(row.querySelectorAll("button"), (button) =>
            button.getBoundingClientRect(),
          );
          const bounds = [
            list.getBoundingClientRect(),
            column.getBoundingClientRect(),
          ];

          return {
            nameLines,
            titleLines: new Set(fragments.map((rect) => rect.top)).size,
            titleFits: fragments.every((rect) =>
              bounds.every(
                (box) =>
                  rect.width > 0 &&
                  rect.height > 0 &&
                  rect.left >= box.left &&
                  rect.right <= box.right &&
                  rect.top >= box.top &&
                  rect.bottom <= box.bottom,
              ),
            ),
            clearsActions: fragments.every((rect) =>
              actions.every(
                (action) =>
                  rect.right <= action.left ||
                  rect.left >= action.right ||
                  rect.bottom <= action.top ||
                  rect.top >= action.bottom,
              ),
            ),
            actionCount: actions.length,
            // The list clips its overflow, so a button that extends past the
            // row or the list can be cut off even when its center is reachable.
            actionsFit: actions.every((rect) =>
              [row.getBoundingClientRect(), list.getBoundingClientRect()].every(
                (box) =>
                  rect.width > 0 &&
                  rect.height > 0 &&
                  rect.left >= box.left &&
                  rect.right <= box.right &&
                  rect.top >= box.top &&
                  rect.bottom <= box.bottom,
              ),
            ),
            documentFits:
              document.documentElement.scrollWidth ===
              document.documentElement.clientWidth,
          };
        },
        { name, titleText },
      );
    };

    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${ACME}/integrations`);
    const shortRow = list
      .getByRole("listitem")
      .filter({ hasText: "claude-team · Claude Code" });
    await expect(shortRow.getByRole("button", "Edit")).toBeVisible();
    await expect(shortRow.getByRole("button", "Delete")).toBeVisible();
    const short = await measureTitle("claude-team");
    expect(short.titleLines).toBe(1);
    expect(short.titleFits).toBe(true);

    for (const [organizationId, role] of [
      [ACME, "owner"],
      [GLOBEX, "admin"],
    ]) {
      await browser.setViewport({ width: 1024, height: 844 });
      await app.open(`/orgs/${organizationId}/integrations`);
      await screen.getByRole("button", "Create agent integration").tap();
      const create = screen.getByRole("dialog", "Create an agent integration");
      await create.getByLabel("Name", { exact: true }).fill(longName);
      await create
        .getByLabel("Environment key", { exact: true })
        .fill("fixture-key");
      await create.getByRole("button", "Create integration").tap();
      await expect(create).toBeHidden();
      await waitForDialogExit(browser);

      await browser.setViewport({ width: 320, height: 844 });
      const layout = await measureTitle(longName);
      expect(layout.nameLines, `${role}: name wraps`).toBeGreaterThan(1);
      expect(layout.titleFits, `${role}: title fits`).toBe(true);
      expect(layout.clearsActions, `${role}: title clears actions`).toBe(true);
      expect(layout.actionCount, `${role}: Edit and Delete`).toBe(2);
      expect(layout.actionsFit, `${role}: actions fit`).toBe(true);
      expect(layout.documentFits, `${role}: document fits`).toBe(true);

      const row = list
        .getByRole("listitem")
        .filter({ hasText: `${longName} · Claude Code` });
      const edit = screen.getByRole("dialog", `Edit ${longName}`);
      await row.getByRole("button", "Edit", { exact: true }).tap();
      await expect(edit.getByLabel("Name", { exact: true })).toHaveValue(
        longName,
      );
      await browser.keyboard.press("Escape");
      await expect(edit).toBeHidden();
      await waitForDialogExit(browser);

      const remove = screen.getByRole("alertdialog", `Delete ${longName}?`);
      await row.getByRole("button", "Delete", { exact: true }).tap();
      await expect(remove).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(remove).toBeHidden();
    }

    await app.open(`/orgs/${NORTHWIND}/integrations`);
    const member = await measureTitle(longName);
    expect(member.nameLines, "member: name wraps").toBeGreaterThan(1);
    expect(member.titleFits, "member: title fits").toBe(true);
    expect(member.actionCount, "member: no actions").toBe(0);
    expect(member.documentFits, "member: document fits").toBe(true);
    const memberRow = list
      .getByRole("listitem")
      .filter({ hasText: `${longName} · Claude Code` });
    await expect(
      memberRow.getByRole("button", "Edit", { exact: true }),
    ).toHaveCount(0);
    await expect(
      memberRow.getByRole("button", "Delete", { exact: true }),
    ).toHaveCount(0);
  });

  test("removes and audits the OwnSand link only after confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/integrations`);

    const dialog = screen.getByRole("alertdialog", "Remove the OwnSand link?");
    const remove = screen.getByRole("button", "Remove link", { exact: true });
    await remove.tap();
    await expect(dialog).toBeVisible();
    // The warning names every request state that removal ends, including
    // requests without a runner, before the operator confirms.
    await expect(dialog).toContainText(
      "Removing the link ends every queued, starting and running request of this organization, including requests that have no runner.",
    );
    await expect(dialog).toContainText(
      "SandRun also stops dispatch, deletes every runner of this organization and deletes the stored API key.",
    );
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    await remove.tap();
    await dialog.getByRole("button", "Remove link").tap();
    await expect(dialog).toBeHidden();
    await expect(screen.getByText("OwnSand is not linked")).toBeVisible();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Audit events", { exact: true }).tap();
    const audit = screen.getByRole("table", "Audit events");
    const removals = audit.getByRole("row").filter({
      has: screen.getByRole("cell", "OwnSand link removed"),
    });
    await expect(removals).toHaveCount(1);
    await expect(
      removals.filter({
        has: browser.locator(`code[title="${MOCK_IDS.ownsandAcmeLink}"]`),
      }),
    ).toBeVisible();
    await app.screenshot("ownsand-link-removal-audit");
  });

  test("opens management actions for an integration on the next page", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/integrations`);
    const integration = screen
      .getByRole("list", "Agent integrations")
      .getByRole("listitem")
      .filter({ hasText: "claude-team · Claude Code" });

    await integration.getByRole("button", "Edit").tap();
    await expect(screen.getByRole("dialog", "Edit claude-team")).toBeVisible();
    await browser.keyboard.press("Escape");
    await waitForDialogExit(browser);

    await integration.getByRole("button", "Delete").tap();
    await expect(
      screen.getByRole("alertdialog", "Delete claude-team?"),
    ).toBeVisible();
  });

  test("keeps the integration edit dialog open after a duplicate rename", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/integrations`);
    await screen
      .getByRole("listitem")
      .filter({ hasText: "claude-team" })
      .getByRole("button", "Edit")
      .tap();
    await screen.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("codex-prod");
    await screen.getByRole("button", "Save changes").tap();

    await expect(screen.getByRole("dialog", "Edit claude-team")).toBeVisible();
    await expect(
      screen.getByText("an agent integration with this name exists"),
    ).toBeVisible();
    await expect(screen.getByText("codex-prod · OpenAI Codex")).toBeVisible();
    await expect(screen.getByText("claude-team · Claude Code")).toBeVisible();
  });

  test("renames an integration without replacing its credentials", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/integrations`);
    const integrations = screen.getByRole("list", "Agent integrations");
    await integrations
      .getByRole("listitem")
      .filter({ hasText: "claude-team · Claude Code" })
      .getByRole("button", "Edit")
      .tap();
    const dialog = screen.getByRole("dialog", "Edit claude-team");
    await dialog.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("claude-renamed");
    await dialog.getByRole("button", "Save changes").tap();

    await expect(dialog).toBeHidden();
    await expect(
      integrations
        .getByRole("listitem")
        .filter({ hasText: "claude-renamed · Claude Code" }),
    ).toContainText("Environment key: Set at");
  });

  test("clears Cursor settings, credentials, and errors through a vendor without settings", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/integrations`);
    await screen.getByRole("button", "Create agent integration").tap();
    const dialog = screen.getByRole("dialog", "Create an agent integration");
    const name = dialog.getByLabel("Name", { exact: true });
    const vendor = dialog.getByRole("combobox", "Vendor");
    const pool = dialog.getByLabel("Cursor self-hosted pool name");
    const key = dialog.getByLabel("Service account API key");
    const submit = dialog.getByRole("button", "Create integration");

    await name.tap();
    await browser.keyboard.type("vendor-switch-fixture");
    await vendor.tap();
    await screen.getByRole("option", "Cursor").tap();
    await pool.tap();
    await browser.keyboard.type("fixture-pool");
    await key.tap();
    await browser.keyboard.type("synthetic-cursor-key");
    await vendor.tap();
    await screen.getByRole("option", "OpenAI Codex").tap();
    await expect(pool).toBeHidden();
    await submit.tap();
    const codexError = dialog.getByText("Enter the webhook secret.");
    await expect(codexError).toBeVisible();

    await vendor.tap();
    await screen.getByRole("option", "Cursor").tap();
    await expect(codexError).toBeHidden();
    await expect(name).toHaveValue("vendor-switch-fixture");
    await expect(pool).toHaveValue("");
    await submit.tap();
    await expect(
      dialog.getByText("Enter the Cursor self-hosted pool name."),
    ).toBeVisible();
    await expect(
      dialog.getByText("Enter the service account API key."),
    ).toBeVisible();
  });

  test("creates and updates a Cursor integration with a full Unicode name, pool, and credential", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/integrations`);
    await screen.getByRole("button", "Create agent integration").tap();
    await screen.getByRole("combobox", "Vendor").tap();
    await screen.getByRole("option", "Cursor").tap();
    await screen.getByLabel("Name").tap();
    const initialName = "🧪".repeat(64);
    await browser.keyboard.type(` ${initialName} `);
    await screen.getByLabel("Cursor self-hosted pool name").tap();
    await browser.keyboard.type("pool-before");
    await screen.getByLabel("Service account API key").tap();
    await browser.keyboard.type("synthetic-cursor-before");
    await screen.getByRole("button", "Create integration").tap();
    await waitForDialogExit(browser);

    const initialRow = screen
      .getByRole("listitem")
      .filter({ hasText: initialName });
    await initialRow.getByRole("button", "Edit").tap();
    await screen.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    const updatedName = "🧫".repeat(64);
    await browser.keyboard.type(` ${updatedName} `);
    await screen.getByLabel("Cursor self-hosted pool name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("pool-after");
    await screen.getByLabel("Service account API key").tap();
    await browser.keyboard.type("synthetic-cursor-after");
    await screen.getByRole("button", "Save changes").tap();

    const row = screen.getByRole("listitem").filter({ hasText: updatedName });
    await expect(row).toContainText("Cursor self-hosted pool name: pool-after");
    await expect(row).toContainText("Service account API key: Set at");
    await waitForDialogExit(browser);

    // Globex starts with no integrations, so this event belongs to the one created here.
    await screen.getByRole("link", "Audit events").tap();
    await expect(browser).toHaveURL(`/orgs/${GLOBEX}/audit`);
    const audit = screen.getByRole("table", "Audit events");
    await expect(
      audit.getByRole("cell", "Agent integration credentials replaced"),
    ).toBeVisible();
  });

  test("links OwnSand and shows only when the key was set", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/integrations`);
    await screen.getByRole("button", "Link OwnSand").tap();

    await expect(screen.getByLabel("OwnSand organization ID")).toBeFocused();
    await browser.keyboard.type("0193a000-0000-7000-8000-00000000aaaa");
    await screen.getByLabel("OwnSand API key").tap();
    await browser.keyboard.type("osk_e2e_secret");
    await screen.getByRole("button", "Link").tap();

    await expect(screen.getByText("Set at", { exact: false })).toBeVisible();
    await expect(screen.getByText("osk_e2e_secret")).toBeHidden();
  });

  test("replaces the API key for the linked OwnSand organization", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${ACME}/integrations`);

    await screen.getByRole("button", "Replace API key").tap();
    const dialog = screen.getByRole("dialog", "Replace the API key");
    await expect(dialog.getByLabel("OwnSand API key")).toBeFocused();
    await browser.keyboard.type("osk_e2e_replacement");
    await dialog.getByRole("button", "Replace key").tap();

    await expect(dialog).toBeHidden();
    await expect(
      screen.getByText("0193a000-0000-7000-8000-000000000001"),
    ).toBeVisible();
  });

  test("moves the running GitHub job into request history after removing the OwnSand link", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}`);
    await expect(
      screen.getByText("1 request is starting or running."),
    ).toBeVisible();

    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    await screen.getByRole("button", "Remove link").tap();
    const confirm = screen.getByRole("alertdialog", "Remove the OwnSand link?");
    await confirm.getByRole("button", "Remove link").tap();
    await expect(screen.getByRole("button", "Link OwnSand")).toBeVisible();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Requests", { exact: true }).tap();
    await expect(screen.getByText("No requests match")).toBeVisible();
    await screen.getByRole("checkbox", "Show ended requests").tap();
    const job = screen
      .getByRole("row")
      .filter({ hasText: "acme-robotics/firmware · build (ubuntu)" });
    await expect(job.getByRole("cell", "Failed")).toBeVisible();
    await expect(job.getByRole("cell", "Integration removed")).toBeVisible();
  });

  test("refreshes cached requests and runners after unlinking their GitHub installation", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    // Keep the warmed work lists fresh even on slow runs. The flag is read when
    // the mock query client is created, so it must be set before the organization
    // route opens a new document.
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, GITHUB_UNLINK_FRESHNESS_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}`);
    const queue = screen.getByRole("table", "Waiting requests");
    const active = screen.getByText("1 request is starting or running.");
    await expect(active).toBeVisible();
    await expect(queue).toContainText("GitHub job");

    const requestsLink = screen.getByRole("link", "Requests", { exact: true });
    const runnersLink = screen.getByRole("link", "Runners", { exact: true });
    const requests = screen.getByRole("table", "Requests");
    const running = requests.getByRole("row").filter({
      hasText: "acme-robotics/firmware · build (ubuntu)",
    });
    const queued = requests.getByRole("row").filter({
      hasText: "acme-robotics/firmware · test (ubuntu)",
    });
    const cancel = queued.getByRole("button", "Cancel", { exact: true });
    const requestHistory = screen.getByRole("checkbox", "Show ended requests");
    const runners = screen.getByRole("table", "Runners");
    const warm = runners.getByRole("row").filter({ hasText: "0193b000…00f2" });
    const remove = warm.getByRole("button", "Delete", { exact: true });
    const runnerHistory = screen.getByRole("checkbox", "Show ended runners");

    await requestsLink.tap();
    await expect(running.getByRole("cell", "Running")).toBeVisible();
    await expect(cancel).toBeVisible();
    await requestHistory.tap();
    await expect(cancel).toBeVisible();

    await runnersLink.tap();
    await expect(remove).toBeVisible();
    await runnerHistory.tap();
    await expect(warm.getByRole("cell", "Warm", { exact: true })).toBeVisible();
    await expect(remove).toBeVisible();

    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    const installation = screen
      .getByRole("list", "GitHub installations")
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics · Active" });
    await installation.getByRole("button", "Unlink").tap();
    const confirm = screen.getByRole("alertdialog", "Unlink acme-robotics?");
    await expect(confirm).toBeVisible();
    await app.screenshot("github-unlink-confirmation");
    await expect(
      confirm.getByText(
        "SandRun ends this installation's starting and running requests and stops tracking them. Jobs on busy runners can still finish in GitHub.",
        { exact: false },
      ),
    ).toBeVisible();
    await confirm.getByRole("button", "Unlink").tap();
    await expect(installation).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Overview", { exact: true }).tap();
    await expect(queue).toContainText("Agent session");
    await expect(queue).not.toContainText("GitHub job");
    await expect(active).toBeHidden();

    await requestsLink.tap();
    await expect(requests).toContainText("sess_codex_4711");
    await expect(running).toBeHidden();
    await expect(queued).toBeHidden();
    await requestHistory.tap();
    await expect(
      running.getByRole("cell", "Ended", { exact: true }),
    ).toBeVisible();
    await expect(queued.getByRole("cell", "Canceled")).toBeVisible();
    for (const row of [running, queued])
      await expect(row.getByRole("cell", "Integration removed")).toBeVisible();
    await expect(cancel).toBeHidden();
    await app.screenshot("github-unlink-request-history");

    await runnersLink.tap();
    const busy = runners.getByRole("row").filter({ hasText: "0193b000…00f1" });
    await expect(busy.getByRole("cell", "Busy", { exact: true })).toBeVisible();
    await expect(warm).toBeHidden();
    await runnerHistory.tap();
    await expect(
      warm.getByRole("cell", "Deleted", { exact: true }),
    ).toBeVisible();
    await expect(warm.getByRole("cell", "Clean up")).toBeVisible();
    await expect(remove).toBeHidden();
    await app.screenshot("github-unlink-runner-history");
  });

  test("the GitHub callback links the installation and removes code and state", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(
      "/github/setup?installation_id=51000001&code=e2e_code&state=mock-state",
    );

    await expect(browser).toHaveURL("/github/setup");
    const setupHistoryLength = await browser.evaluate(
      () => window.history.length,
    );
    const picker = screen.getByRole("combobox", "SandRun organization");
    const submit = screen.getByRole("button", "Link installation");
    await expect(submit).toBeDisabled();
    await browser.evaluate(() => {
      const form = document.querySelector("main form");
      if (!(form instanceof HTMLFormElement)) {
        throw new Error("Expected the GitHub setup form");
      }
      form.requestSubmit();
      return null;
    });
    await expect(picker).toBeVisible();
    await expect(browser).toHaveURL("/github/setup");

    await picker.tap();
    await screen.getByRole("option", "Globex (admin)").tap();
    await expect(submit).toBeEnabled();
    await submit.tap();

    await expect(browser).toHaveURL(`/orgs/${GLOBEX}/integrations`);
    expect(await browser.evaluate(() => window.history.length)).toBe(
      setupHistoryLength,
    );
    await expect(
      screen.getByText("github-org-51000001", { exact: false }),
    ).toBeVisible();
  });

  test("the GitHub callback recovers from a wrong SandRun organization choice", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/integrations`);
    await browser.evaluate(() => {
      // Return to the same mock API instance that issues the callback state.
      window.navigation.addEventListener(
        "navigate",
        (event) => {
          const destination = new URL(event.destination.url);
          if (destination.origin !== "https://github.com") return;
          event.preventDefault();
          const state = destination.searchParams.get("state");
          if (!state) throw new Error("Expected issued state");
          const query = new URLSearchParams({
            installation_id: "51000001",
            code: "fixture-code",
            state,
          });
          setTimeout(() => {
            window.history.pushState(null, "", `/github/setup?${query}`);
            window.dispatchEvent(new PopStateEvent("popstate"));
          }, 0);
        },
        { once: true },
      );
      return null;
    });
    await screen.getByRole("button", "Connect GitHub").tap();
    await expect(browser).toHaveURL("/github/setup");
    const historyLength = await browser.evaluate(() => window.history.length);
    const picker = screen.getByRole("combobox", "SandRun organization");
    const submit = screen.getByRole("button", "Link installation");
    await picker.tap();
    await screen.getByRole("option", "Acme Robotics (owner)").tap();
    await submit.tap();

    await expect(screen.getByRole("main").getByRole("alert")).toContainText(
      "Choose the SandRun organization where you started the GitHub installation.",
    );
    await expect(browser).toHaveURL("/github/setup");
    await expect(picker).toBeVisible();
    await expect(submit).toBeDisabled();
    await expect(picker).toBeFocused();
    await app.screenshot("github-organization-mismatch-recovery");

    await picker.tap();
    await screen.getByRole("option", "Globex (admin)").tap();
    await submit.tap();
    await expect(browser).toHaveURL(`/orgs/${GLOBEX}/integrations`);
    await expect(
      screen.getByText("github-org-51000001", { exact: false }),
    ).toBeVisible();
    expect(await browser.evaluate(() => window.history.length)).toBe(
      historyLength,
    );
    await app.screenshot("github-organization-recovery-success");
  });

  test("the GitHub callback rejects an installation linked to another organization", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/integrations`);
    await browser.evaluate(() => {
      // Keep the transport that issued the state when GitHub returns.
      window.navigation.addEventListener(
        "navigate",
        (event) => {
          const destination = new URL(event.destination.url);
          if (destination.origin !== "https://github.com") return;
          event.preventDefault();
          const state = destination.searchParams.get("state");
          if (!state) throw new Error("Expected an issued state");
          const query = new URLSearchParams({
            installation_id: "41000001",
            code: "fixture-code",
            state,
          });
          setTimeout(() => {
            window.history.pushState(null, "", `/github/setup?${query}`);
            window.dispatchEvent(new PopStateEvent("popstate"));
          }, 0);
        },
        { once: true },
      );
      return null;
    });
    await screen.getByRole("button", "Connect GitHub").tap();
    await screen.getByRole("combobox", "SandRun organization").tap();
    await screen.getByRole("option", "Globex (admin)").tap();
    await screen.getByRole("button", "Link installation").tap();

    await expect(screen.getByRole("main").getByRole("alert")).toContainText(
      "the installation is already linked",
    );
    await expect(browser).toHaveURL("/github/setup");
    await screen.getByRole("link", "Go to your organizations").tap();
    await screen.getByRole("link", "Globex Admin").tap();
    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    await expect(
      screen.getByText("No GitHub organization is connected"),
    ).toBeVisible();
    await screen.getByRole("link", "Audit events").tap();
    await expect(screen.getByText("No audit events")).toBeVisible();

    await screen.getByRole("link", "SandRun").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    await expect(
      screen
        .getByRole("list", "GitHub installations")
        .getByText("acme-robotics · Active"),
    ).toBeVisible();
  });

  test("the GitHub callback rejects an installation ID above the signed int64 limit", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(
      "/github/setup?installation_id=9223372036854775808&code=e2e_code&state=mock-state",
    );

    await expect(screen.getByRole("main").getByRole("alert")).toContainText(
      "The address has no GitHub installation details.",
    );
    await expect(browser).toHaveURL("/github/setup");
    await expect(
      screen.getByRole("combobox", "SandRun organization"),
    ).toBeHidden();
  });

  test("an owner can change the runner group and unlink an installation on the next page", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/integrations`);

    const list = screen.getByRole("list", "GitHub installations");
    const later = list
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics-201" });
    await expect(later).toBeHidden();
    await screen.getByRole("button", "Show more").tap();
    await expect(later).toBeVisible();
    await expect(list.getByText("acme-robotics · Active")).toBeVisible();
    await expect(screen.getByRole("button", "Show more")).toBeHidden();

    await later.getByRole("button", "Change runner group").tap();
    const runnerGroup = screen.getByRole("dialog", "Change the runner group");
    await runnerGroup.getByRole("combobox", "Runner group").tap();
    await screen.getByRole("option", "sandrun-private · selected").tap();
    await runnerGroup.getByRole("button", "Save").tap();
    await expect(runnerGroup).toBeHidden();
    await waitForDialogExit(browser);
    await expect(later).toContainText("Runner group: sandrun-private");

    await later.getByRole("button", "Unlink").tap();
    const confirm = screen.getByRole(
      "alertdialog",
      "Unlink acme-robotics-201?",
    );
    await confirm.getByRole("button", "Unlink").tap();
    await expect(later).toBeHidden();
    await expect(list.getByText("acme-robotics · Active")).toBeVisible();
  });

  async function runnerGroupFocusFixture({
    app,
    browser,
    screen,
  }: Pick<WebFixtures, "app" | "browser"> & Pick<TestFixtures, "screen">) {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open("/runner-group-fixture.html");
    const trigger = screen
      .getByRole("listitem")
      .filter({ hasText: "acme-robotics · Active" })
      .getByRole("button", "Change runner group");
    const dialog = screen.getByRole("dialog", "Change the runner group");
    await expect(trigger).toBeVisible();
    await browser.evaluate(() => {
      const fixture = window.sandrunRunnerGroupFixture;
      fixture.listHold = fixture.holdLists();
      Array.from(document.querySelectorAll("button"))
        .find((button) => button.textContent === "Change runner group")
        ?.focus();
      return null;
    });
    await expect(trigger).toBeFocused();
    await browser.keyboard.press("Enter");
    const cancel = dialog.getByRole("button", "Cancel");
    await expect(cancel).toBeFocused();
    await expect
      .poll(() =>
        browser.evaluate(() =>
          window.sandrunRunnerGroupFixture.listHold!.hasPendingRequest(),
        ),
      )
      .toBe(true);
    return {
      trigger,
      dialog,
      cancel,
      picker: dialog.getByRole("combobox", "Runner group"),
      async releaseList() {
        await browser.evaluate(async () => {
          await window.sandrunRunnerGroupFixture.listHold!.release();
          // Let the browser run any focus work queued as the requests settled.
          await new Promise<void>((resolve) => {
            requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
          });
          return null;
        });
      },
    };
  }

  test("focuses the runner group picker when the first response arrives and when reopened from cache", async ({
    app,
    browser,
    screen,
  }) => {
    const { trigger, dialog, cancel, picker, releaseList } =
      await runnerGroupFocusFixture({ app, browser, screen });
    await expect(picker).toBeHidden();

    await releaseList();
    await expect(picker).toBeFocused();
    await app.screenshot("runner-group-focus-after-load");
    await browser.keyboard.press("Tab");
    await expect(cancel).toBeFocused();
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(trigger).toBeFocused();
    await waitForDialogExit(browser);

    await browser.keyboard.press("Enter");
    await expect(picker).toBeFocused();
    await app.screenshot("runner-group-focus-from-cache");
  });

  test("keeps focus on Cancel through refreshes that update and remount the runner group picker", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, cancel, picker, releaseList } =
      await runnerGroupFocusFixture({ app, browser, screen });
    await releaseList();
    await expect(picker).toBeFocused();
    await browser.keyboard.press("Tab");
    await expect(cancel).toBeFocused();

    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.holdRefresh()("default-only");
      return null;
    });
    await expect(picker).toBeVisible();
    await expect(cancel).toBeFocused();

    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.holdRefresh()("permission-denied");
      return null;
    });
    await expect(dialog.getByRole("alert")).toBeVisible();
    await expect(picker).toBeHidden();
    await browser.evaluate(async () => {
      await window.sandrunRunnerGroupFixture.holdRefresh()();
      return null;
    });
    await expect(picker).toBeVisible();
    await browser.evaluate(async () => {
      await new Promise<void>((resolve) => {
        requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
      });
      return null;
    });
    await expect(cancel).toBeFocused();
  });

  for (const closeWith of ["Escape", "Cancel"] as const) {
    test(`returns focus to the runner group trigger after ${closeWith} during loading`, async ({
      app,
      browser,
      screen,
    }) => {
      const { trigger, dialog, cancel, picker, releaseList } =
        await runnerGroupFocusFixture({ app, browser, screen });
      await expect(picker).toBeHidden();

      if (closeWith === "Escape") await browser.keyboard.press("Escape");
      else await cancel.tap();
      await expect(dialog).toBeHidden();
      await expect(trigger).toBeFocused();
      await waitForDialogExit(browser);
      await releaseList();
      await expect(dialog).toBeHidden();
      await expect(trigger).toBeFocused();
      await app.screenshot(
        `runner-group-focus-after-${closeWith.toLowerCase()}`,
      );
    });
  }

  for (const { result, name, nextGroup, nextId } of [
    {
      result: "default-only",
      name: "requires a fresh runner group choice after removal",
      nextGroup: "Default (default) · all",
      nextId: "1",
    },
    {
      result: "failure",
      name: "retains the runner group after a transient refresh failure",
      nextGroup: "sandrun-private · selected",
      nextId: "7",
    },
  ] as const) {
    test(name, async ({ app, browser, screen }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open("/runner-group-fixture.html");
      const installation = screen
        .getByRole("list", "GitHub installations")
        .getByRole("listitem")
        .filter({ hasText: "acme-robotics · Active" });
      await installation.getByRole("button", "Change runner group").tap();

      const dialog = screen.getByRole("dialog", "Change the runner group");
      const group = dialog.getByRole("combobox", "Runner group");
      const save = dialog.getByRole("button", "Save");
      await group.tap();
      await screen.getByRole("option", "sandrun-private · selected").tap();

      await browser.evaluate(() => {
        const fixture = window.sandrunRunnerGroupFixture;
        fixture.releaseRefresh = fixture.holdRefresh();
        return null;
      });
      await expect(group).toHaveText("sandrun-private · selected");
      await browser.evaluate(async (result) => {
        await window.sandrunRunnerGroupFixture.releaseRefresh!(result);
        return null;
      }, result);

      if (result === "default-only") {
        await expect(group).toHaveText("Choose a runner group");
        await expect(save).toBeDisabled();
        expect(
          await browser.evaluate(() => {
            const form = document.querySelector<HTMLFormElement>(
              '[role="dialog"] form',
            )!;
            form.dispatchEvent(
              new SubmitEvent("submit", { bubbles: true, cancelable: true }),
            );
            return window.sandrunRunnerGroupFixture.updates.length;
          }),
        ).toBe(0);
        await app.screenshot("runner-group-removed");
        await group.tap();
        await expect(
          screen.getByRole("option", "sandrun-private · selected"),
        ).toBeHidden();
        await screen.getByRole("option", nextGroup).tap();
      } else {
        await expect(dialog.getByRole("alert")).toContainText(
          "The last refresh failed",
        );
        await expect(group).toHaveText(nextGroup);
        await expect(save).toBeEnabled();
        await app.screenshot("runner-group-refresh-failed");
        await dialog.getByRole("button", "Try again").tap();
        await expect(dialog.getByRole("alert")).toBeHidden();
        await expect(group).toHaveText(nextGroup);
      }

      await expect(save).toBeEnabled();
      await save.tap();
      await expect(dialog).toBeHidden();
      expect(
        await browser.evaluate(() =>
          window.sandrunRunnerGroupFixture.updates.map((update) => ({
            organizationId: update.organizationId,
            installationId: update.installationId,
            groupId: String(update.githubRunnerGroupId),
          })),
        ),
      ).toEqual([
        {
          organizationId: ACME,
          installationId: "0193b000-0000-7000-8000-0000000000d1",
          groupId: nextId,
        },
      ]);
    });
  }

  test("a member can read a later page and switch to another organization's list", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${NORTHWIND}/integrations`);

    const list = screen.getByRole("list", "GitHub installations");
    const later = list
      .getByRole("listitem")
      .filter({ hasText: "northwind-201" });
    await screen.getByRole("button", "Show more").tap();
    await expect(later).toBeVisible();
    await expect(later.getByRole("button", "Unlink")).toBeHidden();
    await expect(later.getByRole("button", "Change runner group")).toBeHidden();

    await screen.getByRole("combobox", "Organization").tap();
    await screen.getByRole("option", "Acme Robotics").tap();
    await expect(list.getByText("acme-robotics · Active")).toBeVisible();
    await expect(list.getByText("northwind · Active")).toBeHidden();
    await expect(later).toBeHidden();
    await expect(screen.getByRole("button", "Show more")).toBeVisible();
  });

  test("a GitHub install response cannot redirect a later Integrations visit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/integrations`);
    await expect(screen.getByRole("button", "Connect GitHub")).toBeVisible();

    const redirects = await browser.evaluate(async () => {
      const button = document.querySelector<HTMLButtonElement>(
        "#github-title + button",
      )!;
      const nav = document.querySelector('nav[aria-label="Organization"]')!;
      const members = nav.querySelector<HTMLAnchorElement>(
        'a[href$="/members"]',
      )!;
      const integrations = nav.querySelector<HTMLAnchorElement>(
        'a[href$="/integrations"]',
      )!;
      let redirects = 0;
      const recordRedirect = (event: NavigateEvent) => {
        if (new URL(event.destination.url).origin === "https://github.com") {
          event.preventDefault();
          redirects += 1;
        }
      };
      window.navigation.addEventListener("navigate", recordRedirect);
      try {
        // Both links run before the in-memory API response can resolve.
        button.click();
        members.click();
        integrations.click();
        await new Promise((resolve) => setTimeout(resolve, 0));
        return redirects;
      } finally {
        window.navigation.removeEventListener("navigate", recordRedirect);
      }
    });

    expect(redirects).toBe(0);
    await expect(browser).toHaveURL(`/orgs/${ACME}/integrations`);
  });

  test("an expired GitHub callback stays on setup and shows restart guidance", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/integrations`);

    await browser.evaluate(() => {
      const issuedAt = Date.now();
      Date.now = () => issuedAt;
      // Simulate the GitHub redirect in the same document so the callback
      // uses the in-memory transport that issued the state.
      window.navigation.addEventListener(
        "navigate",
        (event) => {
          const destination = new URL(event.destination.url);
          if (destination.origin !== "https://github.com") return;
          event.preventDefault();
          const state = destination.searchParams.get("state");
          if (!state) throw new Error("Expected an issued state");
          const query = new URLSearchParams({
            installation_id: "51000002",
            code: "fixture-code",
            state,
          });
          Date.now = () => issuedAt + 600_000;
          setTimeout(() => {
            window.history.pushState(null, "", `/github/setup?${query}`);
            window.dispatchEvent(new PopStateEvent("popstate"));
          }, 0);
        },
        { once: true },
      );
      return null;
    });
    await screen.getByRole("button", "Connect GitHub").tap();
    await screen.getByRole("combobox", "SandRun organization").tap();
    await screen.getByRole("option", "Globex (admin)").tap();
    await screen.getByRole("button", "Link installation").tap();

    await expect(
      screen.getByText("Start the installation again from the integrations", {
        exact: false,
      }),
    ).toBeVisible();
    await expect(browser).toHaveURL("/github/setup");
  });
});

function measureProfileTitle(profileName: string) {
  const list = document.querySelector('ul[aria-label="Runner profiles"]');
  const title = Array.from(list?.querySelectorAll(".list-title") ?? []).find(
    (element) => element.textContent?.startsWith(profileName + " ·"),
  );
  const column = title?.closest(".list-main");
  const actions = Array.from(
    title?.closest("li")?.querySelectorAll(".list-actions button") ?? [],
    (button) => button.getBoundingClientRect(),
  );
  const name = title?.firstChild;
  if (!list || !title || !column || !name) {
    throw new Error("Missing runner profile title for " + profileName);
  }

  const range = document.createRange();
  const fragments = () =>
    Array.from(range.getClientRects()).filter((rect) => rect.width > 0);
  range.setStart(name, 0);
  range.setEnd(name, profileName.length);
  const nameLines = new Set(fragments().map((rect) => rect.top)).size;
  range.selectNodeContents(title);
  const titleFragments = fragments();
  const fits = (bounds: DOMRect) =>
    titleFragments.every(
      (rect) =>
        rect.left >= bounds.left &&
        rect.right <= bounds.right &&
        rect.top >= bounds.top &&
        rect.bottom <= bounds.bottom,
    );
  const root = document.documentElement;

  return {
    text: title.textContent,
    nameLines,
    titleLines: new Set(titleFragments.map((rect) => rect.top)).size,
    fitsTextColumn: fits(column.getBoundingClientRect()),
    fitsList: fits(list.getBoundingClientRect()),
    // Compare each button, not the action group, because a button can
    // overflow the group and cover the title. Rows without management actions
    // have no button and pass.
    clearsActions: titleFragments.every((rect) =>
      actions.every(
        (action) =>
          rect.right <= action.left ||
          rect.left >= action.right ||
          rect.bottom <= action.top ||
          rect.top >= action.bottom,
      ),
    ),
    documentFits: root.scrollWidth === root.clientWidth,
  };
}

function measureProfileWorkspace(profileName: string) {
  const list = document.querySelector('ul[aria-label="Runner profiles"]');
  const title = Array.from(list?.querySelectorAll(".list-title") ?? []).find(
    (element) => element.textContent?.startsWith(profileName + " ·"),
  );
  const text = title?.closest(".list-main");
  const code = text?.querySelector("code");
  if (!list || !text || !code) {
    throw new Error("Missing runner profile workspace for " + profileName);
  }

  const range = document.createRange();
  range.selectNodeContents(code);
  const fragments = Array.from(range.getClientRects()).filter(
    (rect) => rect.width > 0 && rect.height > 0,
  );
  const fits = (bounds: DOMRect) =>
    fragments.every(
      (rect) =>
        rect.left >= bounds.left &&
        rect.right <= bounds.right &&
        rect.top >= bounds.top &&
        rect.bottom <= bounds.bottom,
    );
  const root = document.documentElement;

  return {
    path: code.textContent,
    display: getComputedStyle(code).display,
    fragmentCount: fragments.length,
    fitsTextColumn: fits(text.getBoundingClientRect()),
    fitsList: fits(list.getBoundingClientRect()),
    documentFits: root.scrollWidth === root.clientWidth,
  };
}

describe("runner profile deletion refresh", () => {
  for (const scenario of PROFILE_DELETION_CASES) {
    test(`refreshes ${scenario.page} after profile cleanup`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "success");
        return null;
      }, PROFILE_DELETION_FIXTURE);
      await app.open(`/orgs/${ACME}/${scenario.route}`);

      const table = screen.getByRole("table", scenario.page);
      const row = table.getByRole("row").filter({ hasText: scenario.row });
      const busy = table.getByRole("row").filter({ hasText: "0193b000…00f1" });
      const pendingRunners =
        scenario.route === "runners"
          ? PROFILE_DELETION_PENDING_RUNNERS.map(({ runnerId, label }) => ({
              row: table.getByRole("row").filter({ hasText: runnerId }),
              label,
            }))
          : [];
      const showEnded = screen.getByRole(
        "checkbox",
        `Show ended ${scenario.page.toLowerCase()}`,
      );
      const action = row.getByRole("button", scenario.action);
      const listLink = screen.getByRole("link", scenario.page);
      const organization = screen.getByRole("combobox", "Organization");
      await expect(action).toBeVisible();
      if (scenario.route === "runners") {
        await expect(busy.getByRole("cell", "Busy")).toBeVisible();
      }
      for (const pending of pendingRunners) {
        await expect(
          pending.row.getByRole("cell", pending.label),
        ).toBeVisible();
      }
      await showEnded.tap();
      await expect(action).toBeVisible();
      await showEnded.tap();
      await expect(action).toBeVisible();
      if (scenario.route === "requests") {
        await organization.tap();
        await screen.getByRole("option", "Northwind Labs").tap();
        await expect
          .poll(() =>
            browser.evaluate(
              (organizationId) =>
                window.sandrunProfileDeletionFixture?.reads.filter(
                  (read) => read.organizationId === organizationId,
                ).length ?? null,
              NORTHWIND,
            ),
          )
          .toBe(1);
        await organization.tap();
        await screen.getByRole("option", "Acme Robotics").tap();
        await expect(action).toBeVisible();
      }

      await screen.getByRole("link", "Runner profiles").tap();
      const profile = screen
        .getByRole("list", "Runner profiles")
        .getByRole("listitem")
        .filter({ hasText: `${scenario.profile} ·` });
      await profile.getByRole("button", "Delete").tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Delete ${scenario.profile}?`,
      );
      await dialog.getByRole("button", "Delete profile").tap();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(profile).toBeHidden();
      await listLink.tap();
      await expect
        .poll(() =>
          browser.evaluate(
            () => window.sandrunProfileDeletionFixture?.readPending ?? null,
          ),
        )
        .toBe(true);
      await expect(
        screen.getByRole("status", `Loading ${scenario.page.toLowerCase()}`),
      ).toBeVisible();
      await expect(row).toHaveCount(0);
      await expect(action).toHaveCount(0);
      await app.screenshot(`profile-deletion-${scenario.route}-pending`);

      const rejectRead = scenario.route === "requests";
      await browser.evaluate((reject) => {
        window.sandrunProfileDeletionFixture?.releaseRead(reject);
        return null;
      }, rejectRead);
      if (rejectRead) {
        await expect(
          screen.getByText(PROFILE_DELETION_READ_ERROR),
        ).toBeVisible();
        await expect(row).toHaveCount(0);
        await expect(action).toHaveCount(0);
        await screen.getByRole("button", "Try again").tap();
      }
      const defaultContent =
        scenario.route === "dev-sessions"
          ? screen.getByText("No dev sessions")
          : table;
      await expect(defaultContent).toBeVisible();
      await expect(row).toHaveCount(0);
      for (const pending of pendingRunners) {
        await expect(pending.row).toHaveCount(0);
      }
      if (scenario.route === "runners") {
        await expect(busy.getByRole("cell", "Busy")).toBeVisible();
      }

      await showEnded.tap();
      await expect(row.getByRole("cell", scenario.ended)).toBeVisible();
      await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
      await expect(action).toHaveCount(0);
      for (const pending of pendingRunners) {
        await expect(pending.row.getByRole("cell", "Deleted")).toBeVisible();
        await expect(pending.row.getByRole("cell", "Clean up")).toBeVisible();
      }
      await app.screenshot(`profile-deletion-${scenario.route}-history`);
      const acmeReads = await browser.evaluate(
        ({ method, organizationId }) =>
          window.sandrunProfileDeletionFixture?.reads
            .filter(
              (read) =>
                read.method === method &&
                read.organizationId === organizationId,
            )
            .map((read) => read.includeEnded) ?? null,
        { method: scenario.method, organizationId: ACME },
      );
      expect(acmeReads).toEqual(
        rejectRead
          ? [false, true, false, false, true]
          : [false, true, false, true],
      );
      if (scenario.route === "requests") {
        await organization.tap();
        await screen.getByRole("option", "Northwind Labs").tap();
        await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/${scenario.route}`);
        await expect(screen.getByText("No requests match")).toBeVisible();
        const reads = await browser.evaluate(
          (id) =>
            window.sandrunProfileDeletionFixture?.reads.filter(
              (read) => read.organizationId === id,
            ).length ?? null,
          NORTHWIND,
        );
        expect(reads).toBe(1);
      }
    });
  }

  test("keeps the cached list when profile deletion fails", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "reject");
      return null;
    }, PROFILE_DELETION_FIXTURE);
    await app.open(`/orgs/${ACME}/requests`);
    const action = screen
      .getByRole("table", "Requests")
      .getByRole("row")
      .filter({ hasText: "0193b000…00e1" })
      .getByRole("button", "Cancel");
    await expect(action).toBeVisible();
    await screen.getByRole("link", "Runner profiles").tap();
    await screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" })
      .getByRole("button", "Delete")
      .tap();
    const dialog = screen.getByRole("alertdialog", "Delete linux-build?");
    await dialog.getByRole("button", "Delete profile").tap();
    await expect(dialog.getByText(PROFILE_DELETION_WRITE_ERROR)).toBeVisible();
    await dialog.getByRole("button", "Cancel").tap();
    await waitForDialogExit(browser);
    await screen.getByRole("link", "Requests").tap();
    await expect(action).toBeVisible();
    const reads = await browser.evaluate(
      () => window.sandrunProfileDeletionFixture?.reads.length ?? null,
    );
    expect(reads).toBe(1);
  });
});

describe("runner profiles", () => {
  for (const [role, organizationId] of [
    ["owner", ACME],
    ["admin", GLOBEX],
    ["member", NORTHWIND],
  ] as const) {
    test(`wraps a long runner profile name for an organization ${role} at 320 px`, async ({
      app,
      browser,
      screen,
    }) => {
      const name = "w".repeat(40);
      await browser.setViewport({ width: 320, height: 844 });
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${organizationId}/profiles`);

      if (role !== "member") {
        await screen.getByRole("button", "Create runner profile").tap();
        const create = screen.getByRole("dialog", "Create a runner profile");
        await create.getByLabel("Name").tap();
        await browser.keyboard.type(name);
        await create.getByRole("button", "Create profile").tap();
        await expect(create).toBeHidden();
        await waitForDialogExit(browser);
      }

      const row = screen
        .getByRole("list", "Runner profiles")
        .getByRole("listitem")
        .filter({ hasText: name + " ·" });
      await expect(row).toBeVisible();
      const layout = await browser.evaluate(measureProfileTitle, name);
      expect(layout.text).toBe(name + " · GitHub job · Linux");
      expect(layout.nameLines).toBeGreaterThan(1);
      expect(layout.fitsTextColumn).toBe(true);
      expect(layout.fitsList).toBe(true);
      expect(layout.clearsActions).toBe(true);
      expect(layout.documentFits).toBe(true);

      const edit = row.getByRole("button", "Edit");
      const remove = row.getByRole("button", "Delete");
      if (role === "member") {
        await expect(edit).toBeHidden();
        await expect(remove).toBeHidden();
        return;
      }

      await edit.tap();
      const editDialog = screen.getByRole("dialog", "Edit " + name);
      await expect(editDialog).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(editDialog).toBeHidden();
      await waitForDialogExit(browser);

      await remove.tap();
      const deleteDialog = screen.getByRole(
        "alertdialog",
        "Delete " + name + "?",
      );
      await expect(deleteDialog).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(deleteDialog).toBeHidden();
    });
  }

  test("keeps a short runner profile title on one line at 1024 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);

    const row = screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    await expect(row.getByRole("button", "Edit")).toBeVisible();
    await expect(row.getByRole("button", "Delete")).toBeVisible();
    expect(await browser.evaluate(measureProfileTitle, "linux-build")).toEqual({
      text: "linux-build · GitHub job · Linux",
      nameLines: 1,
      titleLines: 1,
      fitsTextColumn: true,
      fitsList: true,
      clearsActions: true,
      documentFits: true,
    });
  });

  test("validates template IDs and saves a corrected template profile", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);
    await screen.getByRole("button", "Create runner profile").tap();
    const create = screen.getByRole("dialog", "Create a runner profile");
    await create.getByLabel("Name").tap();
    await browser.keyboard.type("template-id-check");
    await create.getByRole("combobox", "Source").tap();
    await screen.getByRole("option", "OwnSand template", { exact: true }).tap();
    const createTemplate = create.getByLabel("Template ID");
    await createTemplate.tap();
    await browser.keyboard.type("not-a-uuid");
    await create.getByRole("button", "Create profile").tap();
    const invalid = "Enter a valid UUID v7 for the template ID.";
    await expect(create.getByText(invalid)).toBeVisible();
    await expect(createTemplate).toHaveAttribute("aria-invalid", "true");
    await browser.keyboard.press("Escape");
    await expect(create).toBeHidden();
    await waitForDialogExit(browser);
    await expect(
      screen.getByText("template-id-check · GitHub job · Linux"),
    ).toBeHidden();

    // Saved Windows profiles are rejected by the API, so use a supported
    // profile and switch its source to a template.
    const profile = screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    const openEdit = profile.getByRole("button", "Edit");
    await openEdit.tap();
    const edit = screen.getByRole("dialog", "Edit linux-build");
    await edit.getByRole("combobox", "Source").tap();
    await screen.getByRole("option", "OwnSand template", { exact: true }).tap();
    const editTemplate = edit.getByLabel("Template ID");
    const save = edit.getByRole("button", "Save changes");
    await editTemplate.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("0193a000-0000-7000-4000-0000000000c9");
    await save.tap();
    await expect(edit.getByText(invalid)).toBeVisible();
    await expect(editTemplate).toHaveAttribute("aria-invalid", "true");
    await editTemplate.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type(" 0193A000-0000-7000-8000-0000000000C9 ");
    await save.tap();
    await expect(edit).toBeHidden();
    await waitForDialogExit(browser);
    await openEdit.tap();
    await expect(editTemplate).toHaveValue(
      "0193a000-0000-7000-8000-0000000000c9",
    );
  });

  for (const { organizationId, mode, nextAction, scenario } of [
    {
      organizationId: NORTHWIND,
      mode: "with-work-source",
      nextAction: "Create a runner profile",
      scenario: "member",
    },
    {
      organizationId: ACME,
      mode: "with-work-source",
      nextAction: "Create a runner profile",
      scenario: "owner",
    },
    {
      organizationId: NORTHWIND,
      mode: "without-work-sources",
      nextAction: "Connect GitHub or create an agent integration",
      scenario: "member without a work source",
    },
  ] as const) {
    test(`shows the empty profile state (${scenario})`, async ({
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
      await screen.getByRole("button", "Sign in with Delino").tap();
      const organizationPath = `/orgs/${organizationId}`;
      await app.open(organizationPath);
      await expect(
        screen
          .getByRole("region", "Set up SandRun")
          .getByRole("link", nextAction),
      ).toBeVisible();
      await screen.getByRole("link", "Runner profiles").tap();
      await expect(screen.getByText("No runner profiles")).toBeVisible();

      const create = screen.getByRole("button", "Create runner profile");
      if (scenario === "owner") {
        await create.tap();
        await expect(
          screen.getByRole("dialog", "Create a runner profile"),
        ).toBeVisible();
      } else if (scenario === "member") {
        await expect(
          screen.getByText("Ask an admin to create a runner profile."),
        ).toBeVisible();
        await expect(
          screen.getByText("Next step: create a runner profile.", {
            exact: false,
          }),
        ).toBeHidden();
        await expect(screen.getByRole("link", nextAction)).toBeHidden();
        await expect(create).toBeHidden();
      } else {
        await expect(screen.getByRole("link", nextAction)).toHaveAttribute(
          "href",
          `${organizationPath}/integrations`,
        );
      }
    });
  }
  test("wraps a long dev workspace path for a member at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 844 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${NORTHWIND}/profiles`);

    const row = screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "linux-dev ·" });
    await expect(row).toBeVisible();
    await expect(row.getByRole("button", "Edit")).toBeHidden();
    await expect(row.getByRole("button", "Delete")).toBeHidden();

    const layout = await browser.evaluate(measureProfileWorkspace, "linux-dev");
    expect(layout.path).toBe("/home/dev/" + "x".repeat(180) + "/sentinel");
    expect(layout.fragmentCount).toBeGreaterThan(1);
    expect(layout.fitsTextColumn).toBe(true);
    expect(layout.fitsList).toBe(true);
    expect(layout.documentFits).toBe(true);
  });

  test("keeps a short workspace path inline with owner actions at 1024 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);

    const row = screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" });
    await expect(row.getByRole("button", "Edit")).toBeVisible();
    await expect(row.getByRole("button", "Delete")).toBeVisible();

    expect(
      await browser.evaluate(measureProfileWorkspace, "windows-dev"),
    ).toEqual({
      path: "C:\\work",
      display: "inline",
      fragmentCount: 1,
      fitsTextColumn: true,
      fitsList: true,
      documentFits: true,
    });
  });

  for (const mode of ["create", "edit"] as const) {
    test(`blocks ${mode} when no OpenAI Codex guest OS is verified`, async ({
      app,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/profiles`);
      if (mode === "create") {
        await screen.getByRole("button", "Create runner profile").tap();
        await screen.getByRole("combobox", "Workload kind").tap();
        await screen.getByRole("option", "Agent session").tap();
        await screen.getByRole("combobox", "Agent integration").tap();
        await screen.getByRole("option", "codex-prod (OpenAI Codex)").tap();
      } else {
        await screen
          .getByRole("listitem")
          .filter({ hasText: "codex-linux ·" })
          .getByRole("button", "Edit")
          .tap();
      }

      const dialog = screen.getByRole(
        "dialog",
        mode === "create" ? "Create a runner profile" : "Edit codex-linux",
      );
      await expect(
        dialog.getByText(
          "SandRun has not verified a guest OS for OpenAI Codex. You cannot save this profile yet.",
        ),
      ).toBeVisible();
      await expect(dialog.getByRole("combobox", "Guest OS")).toHaveAttribute(
        "disabled",
        "",
      );
      await expect(
        dialog.getByRole(
          "button",
          mode === "create" ? "Create profile" : "Save changes",
        ),
      ).toHaveAttribute("disabled", "");
    });
  }

  test("uses a later profile across pages and refreshes after profile changes", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, CONTRASTING_RUNNER_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);

    const profiles = screen.getByRole("list", "Runner profiles");
    const laterProfile = profiles.getByRole("listitem").filter({
      hasText: "linux-build ·",
    });
    await expect(laterProfile).toBeVisible();
    await expect(laterProfile.getByRole("button", "Delete")).toBeVisible();
    expect(
      await browser.evaluate(
        () =>
          document.querySelectorAll('ul[aria-label="Runner profiles"] > li')
            .length,
      ),
    ).toBe(201);

    await laterProfile.getByRole("button", "Edit").tap();
    const edit = screen.getByRole("dialog", "Edit linux-build");
    await edit.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("linux-build-renamed");
    await edit.getByRole("button", "Save changes").tap();
    await expect(laterProfile).toBeHidden();
    await waitForDialogExit(browser);

    // The rows of All profiles: the seeded Requests hold two renamed-profile
    // rows next to a codex-linux and a windows-dev row, and the added Runners
    // hold two renamed-profile runners next to a codex-linux one. The header
    // row counts as one row.
    for (const [page, all] of [
      ["Requests", 5],
      ["Runners", 4],
    ] as const) {
      await screen.getByRole("link", page).tap();
      const table = screen.getByRole("table", page);
      const renamed = table.getByRole("cell", "linux-build-renamed", {
        exact: true,
      });
      await expect(renamed).toHaveCount(2);
      await expect(
        table.getByRole("cell", "codex-linux", { exact: true }),
      ).toHaveCount(1);
      await expect(table.getByRole("row")).toHaveCount(all);

      const filter = screen.getByRole("combobox", "Runner profile");
      await filter.tap();
      await screen.getByRole("option", "linux-build-renamed").tap();
      await expect(filter).toContainText("linux-build-renamed");
      await expect(table.getByRole("row")).toHaveCount(3);
      await expect(renamed).toHaveCount(2);
      await expect(
        table.getByRole("cell", "codex-linux", { exact: true }),
      ).toHaveCount(0);
      await expect(
        table.getByRole("cell", "windows-dev", { exact: true }),
      ).toHaveCount(0);
    }
    await screen.getByRole("link", "Overview").tap();
    await expect(screen.getByRole("table", "Waiting requests")).toContainText(
      "linux-build-renamed",
    );

    await screen.getByRole("link", "Runner profiles").tap();
    await screen.getByRole("combobox", "Organization").tap();
    await screen.getByRole("option", "Northwind Labs").tap();
    await expect(profiles).toContainText("mac-build");
    await expect(profiles).not.toContainText("linux-build-renamed");

    await screen.getByRole("combobox", "Organization").tap();
    await screen.getByRole("option", "Acme Robotics").tap();
    const renamedProfile = profiles.getByRole("listitem").filter({
      hasText: "linux-build-renamed ·",
    });
    await renamedProfile.getByRole("button", "Delete").tap();
    await screen
      .getByRole("alertdialog", "Delete linux-build-renamed?")
      .getByRole("button", "Delete profile")
      .tap();
    await expect(renamedProfile).toBeHidden();
    await expect(
      profiles.getByRole("listitem").filter({ hasText: "fixture-linux-197 ·" }),
    ).toBeVisible();
    await waitForDialogExit(browser);

    for (const page of ["Requests", "Runners"]) {
      await screen.getByRole("link", page).tap();
      await expect(browser).toHaveURL(`/orgs/${ACME}/${page.toLowerCase()}`);
      const table = screen.getByRole("table", page);
      await expect(table).toContainText("0193b000…00b1");
      await expect(table).not.toContainText("linux-build-renamed");
      const filter = screen.getByRole("combobox", "Runner profile");
      await expect(filter).toContainText("All profiles");
      await filter.tap();
      await expect(
        screen.getByRole("option", "linux-build-renamed"),
      ).toBeHidden();
      await browser.keyboard.press("Escape");
    }
    await screen.getByRole("link", "Runner profiles").tap();

    await screen.getByRole("button", "Create runner profile").tap();
    const create = screen.getByRole("dialog", "Create a runner profile");
    await create.getByLabel("Name").tap();
    await browser.keyboard.type("new-linux");
    await create.getByRole("button", "Create profile").tap();
    await expect(
      profiles.getByRole("listitem").filter({ hasText: "new-linux ·" }),
    ).toBeVisible();
  });

  test("closes the runner profile editor after an unchanged save", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await enableProfileSaveRecorder(browser);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);

    const profile = screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    await profile.getByRole("button", "Edit").tap();
    const dialog = screen.getByRole("dialog", "Edit linux-build");
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    await expect(profile).toBeVisible();
    await expect((await profileSaveAttempts(browser)).updates).toEqual([]);
    await app.screenshot("runner-profile-unchanged-save");
  });

  test("lets the user retry an edit when a runner profile name already exists", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);

    const profile = screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    await profile.getByRole("button", "Edit").tap();
    const dialog = screen.getByRole("dialog", "Edit linux-build");
    await dialog.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("codex-linux");
    await dialog.getByRole("button", "Save changes").tap();

    await expect(dialog).toBeVisible();
    await expect(
      dialog.getByText("a runner profile with this name exists"),
    ).toBeVisible();
    await expect(profile.getByLabel("runs-on label of linux-build")).toHaveText(
      "sandrun-linux-build",
    );
    await dialog.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("linux-build-retry");
    await dialog.getByLabel("Memory (MiB)").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("12288");
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    await expect(
      screen.getByLabel("runs-on label of linux-build-retry"),
    ).toHaveText("sandrun-linux-build-retry");
    await expect(
      screen.getByRole("listitem").filter({ hasText: "linux-build-retry ·" }),
    ).toContainText("4 vCPU · 12,288 MiB · 64 GiB");
  });

  test("validates whole milliseconds on click and Enter", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const setDuration = async (label: string, value: string) => {
      await dialog.getByLabel(label).tap();
      await browser.keyboard.press("ControlOrMeta+A");
      await browser.keyboard.type(value);
    };
    await dialog.getByLabel("Name").tap();
    await browser.keyboard.type("precise-linux");
    const message = dialog.getByText("Enter a duration in whole milliseconds.");
    await setDuration("Idle TTL (minutes)", "1.000001");
    await dialog.getByRole("button", "Create profile").tap();
    await expect(message).toBeVisible();
    await expect(dialog.getByLabel("Idle TTL (minutes)")).toHaveAttribute(
      "aria-invalid",
      "true",
    );

    // Exponents on either side of the former exponent cutoff still hide a
    // fraction of a millisecond from Number, so each field must reject them.
    for (const label of [
      "Idle TTL (minutes)",
      "Maximum TTL (hours)",
      "Maximum queue wait (minutes)",
    ]) {
      for (const draft of ["1.5e-1000", "1.5e-1001"]) {
        await setDuration(label, draft);
        await dialog.getByRole("button", "Create profile").tap();
        await expect(message).toBeVisible();
        await expect(dialog.getByLabel(label)).toHaveAttribute(
          "aria-invalid",
          "true",
        );
      }
      await setDuration(label, "1");
    }

    await setDuration("Idle TTL (minutes)", "0.005");
    await setDuration("Maximum TTL (hours)", "0.0002");
    await setDuration("Maximum queue wait (minutes)", "1.000001");
    await browser.keyboard.press("Enter");
    await expect(message).toBeVisible();
    await expect(
      dialog.getByLabel("Maximum queue wait (minutes)"),
    ).toHaveAttribute("aria-invalid", "true");

    await setDuration("Maximum queue wait (minutes)", "0.005");
    await browser.keyboard.press("Enter");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await expect(
      screen.getByLabel("runs-on label of precise-linux"),
    ).toHaveText("sandrun-precise-linux");

    const row = screen
      .getByRole("listitem")
      .filter({ hasText: "precise-linux ·" });
    await expect(row).toContainText("queue wait at most 300 ms");
    await app.screenshot("runner-profile-millisecond-duration");
    await row.getByRole("button", "Edit").tap();
    const edit = screen.getByRole("dialog", "Edit precise-linux");
    await expect(edit.getByLabel("Idle TTL (minutes)")).toHaveValue("0.005");
    await expect(edit.getByLabel("Maximum TTL (hours)")).toHaveValue("0.0002");
    await expect(edit.getByLabel("Maximum queue wait (minutes)")).toHaveValue(
      "0.005",
    );
  });

  test("clears the idle TTL error when only the maximum TTL is corrected", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const setDuration = async (label: string, value: string) => {
      await dialog.getByLabel(label).tap();
      await browser.keyboard.press("ControlOrMeta+A");
      await browser.keyboard.type(value);
    };
    const idleError = dialog.getByText(
      "The idle TTL must not be longer than the maximum TTL.",
    );
    // The name stays blank, so an unrelated error must survive the correction.
    const nameError = dialog.getByText("Use 1 to 40 lowercase letters", {
      exact: false,
    });
    await setDuration("Idle TTL (minutes)", "60");
    await setDuration("Maximum TTL (hours)", "0.5");
    await dialog.getByRole("button", "Create profile").tap();
    await expect(idleError).toBeVisible();
    await expect(dialog.getByLabel("Idle TTL (minutes)")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    await expect(nameError).toBeVisible();

    // A value that still breaks the comparison keeps the error.
    await setDuration("Maximum TTL (hours)", "0.75");
    await expect(idleError).toBeVisible();

    await setDuration("Maximum TTL (hours)", "2");
    await expect(idleError).toBeHidden();
    await expect(dialog.getByLabel("Idle TTL (minutes)")).not.toHaveAttribute(
      "aria-invalid",
      "true",
    );
    await expect(nameError).toBeVisible();
    await app.screenshot("runner-profile-idle-ttl-error-cleared");
  });

  for (const mode of ["create", "edit"] as const) {
    test(`rejects invalid warm count drafts in ${mode} mode`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/profiles`);

      const creating = mode === "create";
      const row = screen.getByRole("listitem").filter({
        hasText: creating ? "warm-count-check ·" : "linux-build ·",
      });
      if (creating) {
        await screen.getByRole("button", "Create runner profile").tap();
      } else {
        await row.getByRole("button", "Edit").tap();
      }
      const dialog = screen.getByRole(
        "dialog",
        creating ? "Create a runner profile" : "Edit linux-build",
      );
      if (creating) await dialog.getByLabel("Name").fill("warm-count-check");
      const submit = dialog.getByRole(
        "button",
        creating ? "Create profile" : "Save changes",
      );
      const warmCount = dialog.getByLabel("Warm count");
      const error = dialog.getByText("Enter a warm count from 0 to 10.");

      for (const [draft, action] of [
        ["11", "tab"],
        ["11", "click"],
        ["1.5", "enter"],
        ["", "enter"],
      ] as const) {
        await warmCount.fill(draft);
        if (action === "tab") {
          await browser.keyboard.press("Tab");
          await expect(warmCount).toHaveValue(draft);
        }
        if (action === "enter") {
          await browser.keyboard.press("Enter");
        } else {
          await submit.tap();
        }
        await expect(error).toBeVisible();
        await expect(warmCount).toHaveValue(draft);
        await expect(warmCount).toHaveAttribute("aria-invalid", "true");
      }

      const boundary = creating ? "10" : "0";
      const outwardArrow = creating ? "ArrowUp" : "ArrowDown";
      await warmCount.fill(boundary);
      await browser.keyboard.press(outwardArrow);
      await expect(warmCount).toHaveValue(boundary);
      await dialog
        .getByRole("button", creating ? "Decrease" : "Increase")
        .tap();
      await expect(warmCount).toHaveValue(creating ? "9" : "1");
      await warmCount.tap();
      await browser.keyboard.press(outwardArrow);
      await expect(warmCount).toHaveValue(boundary);
      await expect(error).toBeHidden();

      await submit.tap();
      await expect(dialog).toBeHidden();
      await expect(row).toContainText(`· warm ${boundary} ·`);
    });

    test(`rejects invalid resources and saves corrected values in ${mode} mode`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await enableProfileSaveRecorder(browser);
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/profiles`);

      const creating = mode === "create";
      const row = screen.getByRole("listitem").filter({
        hasText: creating ? "bounds-test ·" : "linux-build ·",
      });
      if (creating) {
        await screen.getByRole("button", "Create runner profile").tap();
      } else {
        await row.getByRole("button", "Edit").tap();
      }
      const dialog = screen.getByRole(
        "dialog",
        creating ? "Create a runner profile" : "Edit linux-build",
      );
      const submit = dialog.getByRole(
        "button",
        creating ? "Create profile" : "Save changes",
      );
      const setField = async (label: string, value: string) => {
        await dialog.getByLabel(label).tap();
        await browser.keyboard.press("ControlOrMeta+A");
        await browser.keyboard.type(value);
      };
      // A diagnostic must render inside the container of the field it
      // describes, so a message that lands on another field fails here.
      const fieldDiagnostic = (label: string, message: string) =>
        browser
          .locator(".dui-text-field")
          .filter({ has: screen.getByLabel(label) })
          .getByText(message, { exact: true });
      if (creating) await setField("Name", "bounds-test");

      const vcpus = dialog.getByLabel("vCPUs");
      await setField("vCPUs", "0");
      await browser.keyboard.press("Tab");
      await submit.tap();
      await expect(
        fieldDiagnostic("vCPUs", "Enter at least 1 vCPU."),
      ).toBeVisible();
      await expect(vcpus).toHaveAttribute("aria-invalid", "true");
      await expect(vcpus).toHaveValue("0");
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });

      await setField("vCPUs", "1.5");
      await browser.keyboard.press("Enter");
      await expect(
        fieldDiagnostic(
          "vCPUs",
          "Enter a whole number of vCPUs from 1 to 1,024.",
        ),
      ).toBeVisible();
      await expect(vcpus).toHaveAttribute("aria-invalid", "true");
      await expect(vcpus).toHaveValue("1.5");
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });

      const resources = [
        [
          "vCPUs",
          "1.0000000000000001",
          "3000000000",
          "1.024e+3",
          "Enter a whole number of vCPUs from 1 to 1,024.",
        ],
        [
          "Memory (MiB)",
          "16777216.000000001",
          "10000000000000000000",
          "16777216.000",
          "Enter a whole number of MiB from 1 to 16,777,216.",
        ],
        [
          "Disk (GiB)",
          "1048576.0000000001",
          "1048577",
          "104857600e-2",
          "Enter a whole number of GiB from 1 to 1,048,576.",
        ],
      ] as const;
      for (const [label, fraction] of resources) {
        await setField(label, fraction);
        await expect(dialog.getByLabel(label)).toHaveValue(fraction);
      }
      await submit.tap();
      for (const [label, fraction, , , message] of resources) {
        await expect(dialog.getByLabel(label)).toHaveValue(fraction);
        await expect(dialog.getByLabel(label)).toHaveAttribute(
          "aria-invalid",
          "true",
        );
        await expect(fieldDiagnostic(label, message)).toBeVisible();
      }
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });
      await app.screenshot(`runner-profile-${mode}-fraction-errors`);

      for (const [label, , oversized] of resources) {
        await setField(label, oversized);
      }
      await submit.tap();
      for (const [label, , , , message] of resources) {
        await expect(dialog.getByLabel(label)).toHaveAttribute(
          "aria-invalid",
          "true",
        );
        await expect(fieldDiagnostic(label, message)).toBeVisible();
      }
      await expect(
        dialog.getByText("Something went wrong. Try again."),
      ).toBeHidden();
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });

      for (const [label, , , maximum] of resources) {
        const value = creating ? maximum : "10e-1";
        await setField(label, value);
        await expect(dialog.getByLabel(label)).toHaveValue(value);
      }
      if (creating) {
        await setField("Idle TTL (minutes)", "60");
        await setField("Maximum TTL (hours)", "1");
      }
      await submit.tap();

      await expect(dialog).toBeHidden();
      await expect(row).toContainText(
        creating
          ? "1,024 vCPU · 16,777,216 MiB · 1,048,576 GiB"
          : "1 vCPU · 1 MiB · 1 GiB",
      );
      await expect(await profileSaveAttempts(browser)).toEqual(
        creating
          ? {
              creates: [
                {
                  vcpuCount: 1024,
                  memoryMib: "16777216",
                  diskGib: "1048576",
                  idleTtl: { seconds: "3600", nanos: 0 },
                  maxTtl: { seconds: "3600", nanos: 0 },
                },
              ],
              updates: [],
            }
          : {
              creates: [],
              updates: [
                {
                  resources: { vcpuCount: 1, memoryMib: "1", diskGib: "1" },
                  mask: [
                    "resources.vcpu_count",
                    "resources.memory_mib",
                    "resources.disk_gib",
                  ],
                },
              ],
            },
      );
      await app.screenshot(`runner-profile-${mode}-resources-saved`);
    });
  }
});

describe("runner profiles", () => {
  test("creates an agent-session profile with an integration on the next page", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/profiles`);
    await expect(
      screen.getByText("Integration: claude-team (Claude Code)"),
    ).toBeVisible();
    await screen.getByRole("button", "Create runner profile").tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    await browser.keyboard.type("claude-later");
    await screen.getByRole("combobox", "Workload kind").tap();
    await screen.getByRole("option", "Agent session").tap();
    await screen.getByRole("combobox", "Agent integration").tap();
    await screen.getByRole("option", "claude-team (Claude Code)").tap();

    await screen.getByRole("combobox", "Guest OS").tap();
    await screen.getByRole("option", "Linux").tap();
    await screen.getByRole("button", "Create profile").tap();
    await expect(
      screen.getByRole("listitem").filter({ hasText: "claude-later" }),
    ).toContainText("Integration: claude-team (Claude Code)");
  });
});

function measureProfileIntegration(integrationName: string) {
  const list = document.querySelector('ul[aria-label="Runner profiles"]');
  const note = Array.from(
    list?.querySelectorAll(".profile-integration") ?? [],
  ).find((element) => element.textContent?.includes(integrationName));
  const column = note?.closest(".list-main");
  const row = note?.closest("li");
  if (!list || !note || !column || !row) {
    throw new Error("Missing runner profile integration " + integrationName);
  }

  const range = document.createRange();
  range.selectNodeContents(note);
  const fragments = Array.from(range.getClientRects()).filter(
    (rect) => rect.width > 0 && rect.height > 0,
  );
  const fits = (bounds: DOMRect) =>
    fragments.every(
      (rect) =>
        rect.left >= bounds.left &&
        rect.right <= bounds.right &&
        rect.top >= bounds.top &&
        rect.bottom <= bounds.bottom,
    );
  const actions = Array.from(row.querySelectorAll("button"), (button) =>
    button.getBoundingClientRect(),
  );
  const listBounds = list.getBoundingClientRect();
  const root = document.documentElement;

  return {
    lines: new Set(fragments.map((rect) => rect.top)).size,
    fitsTextColumn: fits(column.getBoundingClientRect()),
    fitsList: fits(listBounds),
    actionCount: actions.length,
    actionsFit: actions.every(
      (action) =>
        action.width > 0 &&
        action.right <= listBounds.right &&
        action.left >= listBounds.left,
    ),
    clearsActions: fragments.every((rect) =>
      actions.every(
        (action) =>
          rect.right <= action.left ||
          rect.left >= action.right ||
          rect.bottom <= action.top ||
          rect.top >= action.bottom,
      ),
    ),
    documentFits: root.scrollWidth === root.clientWidth,
  };
}

describe("runner profile integration names", () => {
  test("wrap a 64-character agent integration name inside the profile row", async ({
    app,
    browser,
    screen,
  }) => {
    const integrationName = "W".repeat(64);
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/integrations`);
    await screen.getByRole("button", "Create agent integration").tap();
    const integration = screen.getByRole(
      "dialog",
      "Create an agent integration",
    );
    await integration.getByLabel("Name", { exact: true }).fill(integrationName);
    await integration
      .getByLabel("Environment key", { exact: true })
      .fill("fixture-key");
    await integration.getByRole("button", "Create integration").tap();
    await expect(integration).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Runner profiles").tap();
    await screen.getByRole("button", "Create runner profile").tap();
    const profile = screen.getByRole("dialog", "Create a runner profile");
    await profile.getByLabel("Name", { exact: true }).fill("agent-wide-name");
    await profile.getByRole("combobox", "Workload kind").tap();
    await screen.getByRole("option", "Agent session").tap();
    await profile.getByRole("combobox", "Agent integration").tap();
    await screen.getByRole("option", `${integrationName} (Claude Code)`).tap();
    await profile.getByRole("combobox", "Guest OS").tap();
    await screen.getByRole("option", "Linux").tap();
    await profile.getByRole("button", "Create profile").tap();
    await expect(profile).toBeHidden();
    await waitForDialogExit(browser);

    const row = screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "agent-wide-name ·" });
    await expect(row).toContainText(`Integration: ${integrationName}`);

    const wide = await browser.evaluate(
      measureProfileIntegration,
      integrationName,
    );
    expect(wide.fitsTextColumn, "1024px: integration fits column").toBe(true);
    expect(wide.documentFits, "1024px: document fits").toBe(true);
    await app.screenshot("runner-profile-integration-1024");

    await browser.setViewport({ width: 320, height: 844 });
    await expect(row.getByRole("button", "Copy ID")).toBeVisible();
    await expect(row.getByRole("button", "Edit")).toBeVisible();
    await expect(row.getByRole("button", "Delete")).toBeVisible();
    const narrow = await browser.evaluate(
      measureProfileIntegration,
      integrationName,
    );
    expect(narrow.lines, "320px: integration wraps").toBeGreaterThan(1);
    expect(narrow.fitsTextColumn, "320px: integration fits column").toBe(true);
    expect(narrow.fitsList, "320px: integration fits list").toBe(true);
    expect(narrow.actionCount).toBe(3);
    expect(narrow.actionsFit, "320px: actions fit").toBe(true);
    expect(narrow.clearsActions, "320px: integration clears actions").toBe(
      true,
    );
    expect(narrow.documentFits, "320px: document fits").toBe(true);
    await browser.evaluate(() => {
      document
        .querySelector(".profile-integration")
        ?.scrollIntoView({ block: "center" });
      return null;
    });
    await app.screenshot("runner-profile-integration-320");

    // The row actions stay reachable.
    const edit = screen.getByRole("dialog", "Edit agent-wide-name");
    await row.getByRole("button", "Edit").tap();
    await expect(edit).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(edit).toBeHidden();
  });
});

function measureApiKeyTitle(keyName: string) {
  const list = document.querySelector('ul[aria-label="Personal API keys"]');
  const title = Array.from(list?.querySelectorAll(".list-title") ?? []).find(
    (element) => element.textContent === keyName + " · Active",
  );
  const name = title?.firstChild;
  const column = title?.closest(".list-main");
  const revoke = title?.closest("li")?.querySelector("button");
  if (!list || !title || !(name instanceof Text) || !column || !revoke) {
    throw new Error("Missing active API key row for " + keyName);
  }

  const range = document.createRange();
  range.selectNodeContents(title);
  const fragments = Array.from(range.getClientRects()).filter(
    (rect) => rect.width > 0 && rect.height > 0,
  );
  const fits = (bounds: DOMRect) =>
    fragments.every(
      (rect) =>
        rect.left >= bounds.left &&
        rect.right <= bounds.right &&
        rect.top >= bounds.top &&
        rect.bottom <= bounds.bottom,
    );
  const revokeLeft = revoke.getBoundingClientRect().left;
  const titleLines = new Set(fragments.map((rect) => rect.top)).size;

  range.setStart(name, 0);
  range.setEnd(name, keyName.length);
  const nameLines = new Set(
    Array.from(range.getClientRects(), (rect) => rect.top),
  ).size;

  const root = document.documentElement;
  return {
    nameLines,
    titleLines,
    fitsTextColumn: fits(column.getBoundingClientRect()),
    fitsList: fits(list.getBoundingClientRect()),
    clearsRevoke: fragments.every((rect) => rect.right <= revokeLeft),
    viewportWidth: root.clientWidth,
    documentWidth: root.scrollWidth,
  };
}

describe("personal API keys", () => {
  test("wraps a 64-character key name clear of Revoke at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/api-keys`);
    await screen.getByRole("button", "Create API key").tap();
    const name = "W".repeat(64);
    await browser.keyboard.type(name);
    await screen.getByRole("button", "Create key").tap();
    const secret = screen.getByRole("dialog", "Your new personal API key");
    await secret.getByRole("button", "Done").tap();
    await expect(secret).toBeHidden();
    await waitForDialogExit(browser);
    await browser.setViewport({ width: 320, height: 844 });

    const title = screen.getByText(name + " · Active", { exact: true });
    const row = screen.getByRole("listitem").filter({ hasText: name });
    const revoke = row.getByRole("button", /^Revoke /);
    await expect(title).toBeVisible();
    await expect(revoke).toBeVisible();

    const layout = await browser.evaluate(measureApiKeyTitle, name);
    expect(layout.nameLines).toBeGreaterThan(1);
    expect(layout.fitsTextColumn).toBe(true);
    expect(layout.fitsList).toBe(true);
    expect(layout.clearsRevoke).toBe(true);
    expect(layout.viewportWidth).toBe(320);
    expect(layout.documentWidth).toBe(layout.viewportWidth);

    await revoke.tap();
    const confirmation = screen.getByRole(
      "alertdialog",
      new RegExp(`^Revoke ${name} \\(`),
    );
    await expect(confirmation).toBeVisible();
    await confirmation.getByRole("button", "Cancel").tap();
    await expect(confirmation).toBeHidden();
    await expect(title).toBeVisible();
    await expect(revoke).toBeVisible();
  });

  test("keeps a short key title on one line beside Revoke at 1024 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/api-keys`);

    const name = "claude-on-laptop";
    const row = screen.getByRole("listitem").filter({ hasText: name });
    await expect(
      row.getByText(name + " · Active", { exact: true }),
    ).toBeVisible();
    await expect(
      row.getByRole("button", SEEDED_KEY_REVOKE, { exact: true }),
    ).toBeVisible();

    const layout = await browser.evaluate(measureApiKeyTitle, name);
    expect(layout.titleLines).toBe(1);
    expect(layout.clearsRevoke).toBe(true);
  });

  test("shows a new key once and closes the dialog with Escape", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/api-keys`);
    await screen.getByRole("button", "Create API key").tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    const name = "🧪".repeat(64);
    await browser.keyboard.type(` ${name} `);
    await screen.getByRole("button", "Create key").tap();

    const dialog = screen.getByRole("dialog", "Your new personal API key");
    await expect(dialog).toContainText("appears only once");
    await expect(dialog).toContainText("works only for dev sessions");
    await expect(dialog).toContainText("sandrun_");

    // Capture the full synthetic key without printing it: the assertions below
    // only report booleans and the key shape, never the value itself.
    const secret = await browser.evaluate(
      () => document.querySelector('[role="dialog"] code')?.textContent ?? "",
    );
    expect(/^sandrun_[0-9a-f]{48}$/.test(secret)).toBe(true);

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    const stillShown = await browser.evaluate(
      (value) => document.body.textContent?.includes(value) ?? false,
      secret,
    );
    expect(stillShown).toBe(false);
    await expect(screen.getByText(name, { exact: false })).toBeVisible();
    // The row keeps only the abbreviated prefix of the key.
    await expect(
      screen.getByText(`${secret.slice(0, 12)}…`, { exact: false }),
    ).toBeVisible();
  });

  test("shows a key as expired after a fresh list request", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/api-keys`);
    const issuedAt = await browser.evaluate(() => {
      const issuedAt = Date.now();
      Date.now = () => issuedAt;
      return issuedAt;
    });

    await screen.getByRole("button", "Create API key").tap();
    await browser.keyboard.type("expiring-key");
    await screen.getByRole("combobox", "Expires after").tap();
    await screen.getByRole("option", "30 days").tap();
    await screen.getByRole("button", "Create key").tap();
    const dialog = screen.getByRole("dialog", "Your new personal API key");
    await browser.evaluate(() => {
      Date.now = () => new Date().getTime();
      return null;
    });
    await dialog.getByRole("button", "Done").tap();
    await expect(browser.locator('[role="dialog"]')).toBeHidden();
    await waitForDialogExit(browser);

    const row = screen
      .getByRole("listitem")
      .filter({ hasText: "expiring-key" });
    const revoke = row.getByRole("button", /^Revoke expiring-key /);
    await expect(row).toContainText("expiring-key · Active");
    await expect(revoke).toBeVisible();

    await screen.getByRole("link", "Members", { exact: true }).tap();
    await expect(browser).toHaveURL(`/orgs/${ACME}/members`);
    await browser.evaluate(
      (expiresAt) => {
        Date.now = () => expiresAt;
        return null;
      },
      issuedAt + 30 * 24 * 60 * 60 * 1000,
    );
    await screen.getByRole("link", "API keys", { exact: true }).tap();

    await expect(row).toContainText("expiring-key · Expired");
    await expect(revoke).toBeVisible();
  });

  test("creates a key without an expiry when Never is selected", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/api-keys`);
    await screen.getByRole("button", "Create API key").tap();
    await screen.getByLabel("Name").tap();
    await browser.keyboard.type("non-expiring fixture key");
    await screen.getByLabel("Expires after").tap();
    await screen.getByRole("option", "Never").tap();
    await screen.getByRole("button", "Create key").tap();

    const dialog = screen.getByRole("dialog", "Your new personal API key");
    await expect(dialog).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(
      screen
        .getByRole("listitem")
        .filter({ hasText: "non-expiring fixture key" }),
    ).toContainText("does not expire");
  });
});

describe("API key revocation", () => {
  for (const { apiKeyId, prefix, showId, status } of [
    { apiKeyId: DISTINCT_KEY_ID, prefix: "sandrun_2aBc…", status: "Active" },
    {
      apiKeyId: EXPIRED_KEY_ID,
      prefix: "sandrun_9xYz…",
      showId: true,
      status: "Expired",
    },
  ]) {
    test(`revokes only the selected ${status.toLowerCase()} key among same-named keys`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("list", "Your organizations"),
      ).toBeVisible();
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "enabled");
        return null;
      }, API_KEY_REVOKE_FIXTURE);
      await app.open(`/orgs/${ACME}/api-keys`);
      await browser.evaluate((now) => {
        Date.now = () => now;
        return null;
      }, API_KEY_FIXTURE_TIME);

      const list = screen.getByRole("list", "Personal API keys");
      const reference = showId ? `${prefix} · Key ID: ${apiKeyId}` : prefix;
      const keyLabel = `deploy-bot (${reference})`;
      const action = list.getByRole("button", `Revoke ${keyLabel}`, {
        exact: true,
      });
      const row = list
        .getByRole("listitem")
        .filter({ hasText: prefix })
        .filter({ hasText: status });
      const otherActiveKey = list.getByRole(
        "button",
        `Revoke deploy-bot (sandrun_9xYz… · Key ID: ${SHARED_PREFIX_KEY_ID})`,
        { exact: true },
      );
      const revokedKey = list
        .getByRole("listitem")
        .filter({ hasText: "old-deploy · Revoked" });
      await expect(row).toContainText(`deploy-bot · ${status}`);
      if (showId) await expect(row).toContainText(`Key ID: ${apiKeyId}`);
      await expect(action).toBeVisible();
      await expect(otherActiveKey).toBeVisible();
      await expect(revokedKey).toBeVisible();
      await expect(revokedKey.getByRole("button")).toHaveCount(0);

      await action.tap();
      const dialog = screen.getByRole("alertdialog", `Revoke ${keyLabel}?`, {
        exact: true,
      });
      await expect(dialog).toBeVisible();
      await app.screenshot(
        `personal-key-${status.toLowerCase()}-revoke-confirmation`,
      );
      await dialog.getByRole("button", "Revoke key").tap();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(action).toHaveCount(0);
      await expect(
        list.getByRole("listitem").filter({ hasText: "deploy-bot · Revoked" }),
      ).toHaveCount(1);
      await expect(otherActiveKey).toBeVisible();
      await app.screenshot(`personal-key-${status.toLowerCase()}-revoked`);

      await screen.getByRole("link", "Audit events").tap();
      const revocations = screen
        .getByRole("table", "Audit events")
        .getByRole("row")
        .filter({ hasText: "API key revoked" });
      await expect(revocations).toHaveCount(1);
      await expect(
        revocations.filter({
          has: browser.locator(`code[title="${apiKeyId}"]`),
        }),
      ).toBeVisible();
    });
  }

  test("Cancel keeps the key active", async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/api-keys`);
    const revoke = screen.getByRole("button", SEEDED_KEY_REVOKE, {
      exact: true,
    });
    const dialog = screen.getByRole("alertdialog", `${SEEDED_KEY_REVOKE}?`);

    await revoke.tap();
    await dialog.getByRole("button", "Cancel").tap();
    await expect(dialog).toBeHidden();
    await expect(screen.getByText("claude-on-laptop · Active")).toBeVisible();
  });

  test("adds the key ID to an open confirmation when a refresh brings a colliding key", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("list", "Your organizations")).toBeVisible();
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, API_KEY_REVOKE_FIXTURE);
    await app.open(`/orgs/${ACME}/api-keys`);

    const list = screen.getByRole("list", "Personal API keys");
    const uniqueLabel = "deploy-bot (sandrun_2aBc…)";
    const collidingLabel = `deploy-bot (sandrun_2aBc… · Key ID: ${DISTINCT_KEY_ID})`;
    await list
      .getByRole("button", `Revoke ${uniqueLabel}`, { exact: true })
      .tap();
    const uniqueDialog = screen.getByRole(
      "alertdialog",
      `Revoke ${uniqueLabel}?`,
      {
        exact: true,
      },
    );
    await expect(uniqueDialog).toBeVisible();

    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "armed");
      // Age the cached list and trigger the normal tab-focus refresh.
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
    }, API_KEY_COLLISION_FIXTURE);

    const dialog = screen.getByRole(
      "alertdialog",
      `Revoke ${collidingLabel}?`,
      {
        exact: true,
      },
    );
    await expect(dialog).toBeVisible();
    await app.screenshot("personal-key-revoke-confirmation-gains-key-id");
    await dialog.getByRole("button", "Revoke key").tap();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Audit events").tap();
    const revocations = screen
      .getByRole("table", "Audit events")
      .getByRole("row")
      .filter({ hasText: "API key revoked" });
    await expect(revocations).toHaveCount(1);
    await expect(
      revocations.filter({
        has: browser.locator(`code[title="${DISTINCT_KEY_ID}"]`),
      }),
    ).toBeVisible();
  });

  test("revoking a key refreshes the already loaded Audit events", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/audit`);
    await browser.evaluate(() => {
      const now = Date.now();
      Date.now = () => now;
      return null;
    });
    const events = screen.getByRole("table", "Audit events");
    const revoked = events
      .getByRole("row")
      .filter({ hasText: "API key revoked" });
    await expect(events).toBeVisible();
    await expect(revoked).toHaveCount(0);
    await screen.getByRole("link", "API keys").tap();
    await screen.getByRole("button", SEEDED_KEY_REVOKE, { exact: true }).tap();
    const dialog = screen.getByRole("alertdialog", `${SEEDED_KEY_REVOKE}?`);
    await dialog.getByRole("button", "Revoke key").tap();
    await waitForDialogExit(browser);
    await expect(screen.getByText("claude-on-laptop · Revoked")).toBeVisible();

    await screen.getByRole("link", "Audit events").tap();
    await expect(browser).toHaveURL(`/orgs/${ACME}/audit`);
    await expect(revoked).toHaveCount(1);
    await expect(
      revoked.filter({
        has: browser.locator(`code[title="${MOCK_IDS.apiKey}"]`),
      }),
    ).toBeVisible();
    await app.screenshot("audit-shows-revoked-key");
  });
});

describe("invitations", () => {
  const invitationPath = "/invitations/accept";
  const recoveryNotice = "You may have joined the organization.";
  const invalidInvitationNotice =
    "It was not found, or you no longer have access to it.";
  const followUpSecret = "sri_follow_up_invitation";

  for (const { mode, response } of [
    { mode: "missing", response: "an omitted organization" },
    { mode: "empty", response: "an empty organization ID" },
    { mode: "whitespace", response: "a whitespace-only organization ID" },
  ]) {
    test(`offers Organizations after an incomplete invitation response with ${response}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await expect(screen.getByRole("link", "Contoso Member")).toBeHidden();
      await screen
        .getByLabel("Invitation link or secret")
        .fill(INVITATION_SECRET);
      await screen.getByRole("button", "Continue").tap();
      await browser.evaluate((mode) => {
        sessionStorage.setItem("sandrun-e2e-invitation-response", mode);
        return null;
      }, mode);

      const join = screen.getByRole("button", "Join organization");
      await join.tap();

      const alert = screen.getByRole("main").getByRole("alert");
      await expect(alert).toHaveText(recoveryNotice);
      await expect(browser).toHaveURL(invitationPath);
      await expect(join).toHaveCount(0);
      await expect(screen.getByLabel("Invitation link or secret")).toHaveCount(
        0,
      );
      await app.screenshot(`invitation-recovery-${mode}`);

      await screen.getByRole("link", "Go to your organizations").tap();
      await expect(browser).toHaveURL("/");
      await expect(screen.getByRole("link", "Contoso Member")).toBeVisible();
    });
  }

  test("restores the form from a replacement link after invitation recovery", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`${invitationPath}#secret=${INVITATION_SECRET}`);
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-invitation-response", "missing");
      return null;
    });
    const join = screen.getByRole("button", "Join organization");
    await join.tap();
    await expect(screen.getByText(recoveryNotice)).toBeVisible();

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, followUpSecret);

    await expect(browser).toHaveURL(invitationPath);
    await expect(screen.getByText(recoveryNotice)).toHaveCount(0);
    await expect(screen.getByLabel("Invitation link or secret")).toBeFocused();
    await expect(join).toBeEnabled();
    await join.tap();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeVisible();
  });

  test("keeps a reopened invitation pending until its original request settles", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`${invitationPath}#secret=${INVITATION_SECRET}`);
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-invitation-response", "held");
      return null;
    });
    const join = screen.getByRole("button", "Join organization");
    await join.tap();
    await expect
      .poll(() =>
        browser.evaluate(() =>
          sessionStorage.getItem("sandrun-e2e-invitation-held"),
        ),
      )
      .toBe("true");

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, followUpSecret);
    await expect(join).toBeEnabled();
    await join.tap();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeVisible();
    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, INVITATION_SECRET);
    await expect(browser).toHaveURL(invitationPath);
    await expect(join).toBeDisabled();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toHaveCount(0);
    await app.screenshot("reopened-invitation-pending");
    await browser.evaluate(async () => {
      window.dispatchEvent(new Event("sandrun-e2e-release-invitation"));
      // Let the successful response and its cache refresh settle.
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
      return null;
    });

    await expect(browser).toHaveURL(invitationPath);
    await expect(screen.getByText(recoveryNotice)).toHaveCount(0);
    await expect(join).toBeEnabled();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toHaveCount(0);
    await screen.getByRole("link", "SandRun", { exact: true }).tap();
    await expect(screen.getByRole("link", "Contoso Member")).toBeVisible();
  });

  test("revokes an admin's invitation when the owner removes that admin", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, MEMBERSHIP_INVITATION_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    await screen.getByRole("link", "Members").tap();
    await expect(screen.getByText("sri_ada_…")).toBeVisible();

    const admin = screen.getByRole("listitem").filter({ hasText: "Ada Park" });
    await admin.getByRole("button", "Remove", { exact: true }).tap();
    await screen
      .getByRole("alertdialog", "Remove Ada Park (mock-user-ada)?", {
        exact: true,
      })
      .getByRole("button", "Remove member")
      .tap();
    await waitForDialogExit(browser);
    await expect(screen.getByText("No pending invitations")).toBeVisible();
    await app.screenshot("invitations-after-creator-removal");

    await screen.getByRole("link", "Audit events").tap();
    const revocations = screen
      .getByRole("table", "Audit events")
      .getByRole("row")
      .filter({ hasText: "Invitation revoked" });
    await expect(revocations).toHaveCount(1);
    await expect(
      browser.locator(
        `table[aria-label="Audit events"] code[title="${MEMBERSHIP_INVITATION_ID}"]`,
      ),
    ).toBeVisible();
    await app.screenshot("invitation-revocation-audit");
  });

  test("shows the canceled dev session after leaving and rejoining an organization", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, MEMBERSHIP_INVITATION_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    const queue = screen.getByRole("table", "Waiting requests");
    await expect(queue).toContainText("Dev session");
    await screen.getByRole("link", "Members").tap();

    await screen.getByRole("button", "Invite someone").tap();
    await screen.getByRole("button", "Create link").tap();
    const invitation = screen.getByRole("dialog", "Your invitation link");
    await expect(invitation).toBeVisible();
    const link = await browser.evaluate(
      () =>
        document.querySelector('code[aria-label="Invitation link"]')
          ?.textContent ?? "",
    );
    expect(link).toContain("/invitations/accept#secret=");
    await invitation.getByRole("button", "Done").tap();
    await expect(invitation).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Settings").tap();
    await screen.getByRole("combobox", "New owner").tap();
    await screen
      .getByRole("option", "Ada Park (mock-user-ada)", { exact: true })
      .tap();
    await screen.getByRole("button", "Transfer", { exact: true }).tap();
    await screen
      .getByRole("alertdialog", "Make Ada Park (mock-user-ada) the owner?")
      .getByRole("button", "Transfer ownership")
      .tap();
    await expect(
      screen.getByRole("heading", "Transfer ownership"),
    ).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Members").tap();
    await screen.getByRole("button", "Leave organization").tap();
    await screen
      .getByRole("alertdialog", "Leave this organization?")
      .getByRole("button", "Leave organization")
      .tap();
    await expect(browser).toHaveURL("/");
    await expect(
      screen.getByRole("link", "Northwind Labs Member"),
    ).toBeVisible();
    await expect(screen.getByRole("link", /Acme Robotics/)).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByLabel("Invitation link or secret").tap();
    await browser.keyboard.type(link);
    await screen.getByRole("button", "Continue").tap();
    const join = screen.getByRole("button", "Join organization");
    await join.tap();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeVisible();
    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, MEMBERSHIP_INVITATION_SECRET);
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeHidden();
    await join.tap();
    await expect(browser).toHaveURL(`/orgs/${ACME}`);
    await expect(queue).toContainText("GitHub job");
    await expect(queue).not.toContainText("Dev session");
    await app.screenshot("queue-after-membership-rejoin");

    await screen.getByRole("link", "Dev sessions").tap();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    const sessions = screen.getByRole("table", "Dev sessions");
    const canceled = sessions
      .getByRole("row")
      .filter({ hasText: "msvc build" });
    await expect(canceled).toContainText("Canceled");
    await expect(canceled).toContainText("Member removed");
    const ended = sessions
      .getByRole("row")
      .filter({ hasText: "compiler check" });
    await expect(ended).toContainText("Session TTL ended");
    await app.screenshot("dev-sessions-after-membership-rejoin");
  });

  test("creates and revokes an invitation as an admin and hides the controls from members", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${GLOBEX}/members`);
    await expect(screen.getByText("No pending invitations")).toBeVisible();

    await screen.getByRole("button", "Invite someone").tap();
    await screen.getByRole("button", "Create link").tap();
    const link = screen.getByRole("dialog", "Your invitation link");
    await expect(link).toContainText("/invitations/accept#secret=");
    await screen.getByRole("button", "Done").tap();
    await expect(link).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("button", "Revoke").tap();
    await expect(
      screen
        .getByRole("listitem")
        .filter({ hasText: "The invitation is revoked." }),
    ).toBeVisible();
    await expect(screen.getByText("No pending invitations")).toBeVisible();

    await app.open(`/orgs/${NORTHWIND}/members`);
    await expect(
      screen.getByRole("heading", "Members", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Invite someone")).toBeHidden();
  });

  test("accepts the replacement invitation after a fragment-only navigation", async ({
    app,
    screen,
    browser,
  }) => {
    const path = "/invitations/accept?source=fixture";
    const firstSecret = "sri_fixture_a";
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`${path}#secret=${firstSecret}`);

    const join = screen.getByRole("button", "Join organization");
    const invalid = screen.getByText(
      "It was not found, or you no longer have access to it.",
    );
    await expect(browser).toHaveURL(path);
    await join.tap();
    await expect(invalid).toBeVisible();

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, INVITATION_SECRET);

    await expect(browser).toHaveURL(path);
    await expect(invalid).toBeHidden();
    await join.tap();

    await expect(browser).toHaveURL(`/orgs/${CONTOSO}`);
    await expect(screen.getByRole("combobox", "Organization")).toContainText(
      "Contoso",
    );
  });

  test("clears a failed acceptance when the user edits the invitation", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open("/invitations/accept#secret=sri_fixture_a");

    const join = screen.getByRole("button", "Join organization");
    const invalid = screen.getByText(
      "It was not found, or you no longer have access to it.",
    );
    await join.tap();
    await expect(invalid).toBeVisible();
    await expect(join).toBeEnabled();
    await join.tap();
    await expect(invalid).toBeVisible();

    await screen.getByLabel("Invitation link or secret").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type(INVITATION_SECRET);

    await expect(invalid).toBeHidden();
    await join.tap();
    await expect(browser).toHaveURL(`/orgs/${CONTOSO}`);
  });

  test("accepts an invitation link and removes the secret from the address", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    const input = screen.getByLabel("Invitation link or secret");
    const toggle = screen.getByRole("button", "Show invitation");
    const maskedInput = browser.locator('main form input[type="password"]');
    const revealedInput = browser.locator('main form input[type="text"]');
    await expect(maskedInput).toBeVisible();
    await expect(toggle).toHaveAttribute("aria-pressed", "false");

    await input.tap();
    await browser.keyboard.type("not a valid secret");
    await toggle.tap();
    await expect(revealedInput).toBeVisible();
    await expect(toggle).toHaveAttribute("aria-pressed", "true");
    await toggle.tap();
    await expect(maskedInput).toBeVisible();

    await toggle.tap();
    await input.tap();
    await browser.keyboard.press("Enter");
    // The live region can still announce the error after the field clears it.
    const error = screen
      .getByRole("region", "Join with an invitation")
      .getByText("Paste the whole invitation link or the secret.");
    await expect(error).toBeVisible();
    await expect(maskedInput).toBeVisible();
    await expect(toggle).toHaveAttribute("aria-pressed", "false");

    await input.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    await expect(error).toBeHidden();
    await browser.keyboard.type(
      `https://sandrun.delino.io/invitations/accept#secret=${INVITATION_SECRET}`,
    );
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL("/invitations/accept");
    await expect(maskedInput).toBeVisible();
    await screen.getByRole("button", "Join organization").tap();

    await expect(browser).toHaveURL(`/orgs/${CONTOSO}`);
    await expect(screen.getByRole("navigation", "Organization")).toContainText(
      "Contoso",
    );
    await expect(screen.getByRole("combobox", "Organization")).toContainText(
      "Contoso",
    );
    await screen.getByRole("combobox", "Organization").tap();
    await expect(screen.getByRole("option", "Contoso")).toBeVisible();

    await browser.keyboard.press("Escape");
    await screen.getByRole("link", "SandRun", { exact: true }).tap();
    await expect(browser).toHaveURL(/\/$/);
    await expect(screen.getByRole("link", "Contoso Member")).toBeVisible();
  });

  test("an expired invitation link keeps the user on the invitation page", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/invitations/accept#secret=${INVITATION_SECRET}`);
    const join = screen.getByRole("button", "Join organization");
    await expect(join).toBeVisible();

    // Advance the clock after the mock creates its seeded invitation.
    await browser.evaluate(() => {
      const later = Date.now() + 7 * 24 * 60 * 60 * 1000;
      Date.now = () => later;
      return null;
    });
    await join.tap();

    await expect(
      screen.getByText("It was not found, or you no longer have access to it."),
    ).toBeVisible();
    await expect(browser).toHaveURL("/invitations/accept");
  });
});

describe("routing", () => {
  test("shows Page not found for an unknown path", async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open("/orgs/x/unknown");

    await expect(
      screen.getByRole("heading", "Page not found", { level: 1 }),
    ).toBeVisible();
  });
});

describe("stale invitation revoke", () => {
  for (const failRefresh of [false, true]) {
    test(
      failRefresh
        ? "retries the invitation read after a rejected revoke and failed refresh"
        : "refreshes pending invitations from page one after a rejected revoke",
      async ({ app, browser, screen }) => {
        await app.open("/");
        await browser.evaluate(() => {
          sessionStorage.setItem("sandrun-e2e-invitation-revoke", "true");
          return null;
        });
        await screen.getByRole("button", "Sign in with Delino").tap();
        const globex = screen.getByRole("link", "Globex Admin");
        await expect(globex).toBeVisible();
        await app.open(`/orgs/${GLOBEX}`);
        const members = screen.getByRole("link", "Members");
        await expect(members).toBeVisible();
        const staleId = await browser.evaluate(
          (organizationId) =>
            window.sandrunInvitationRevokeFixture!.seed(organizationId),
          GLOBEX,
        );
        await members.tap();
        const list = screen.getByRole("list", "Pending invitations");
        const stale = list
          .getByRole("listitem")
          .filter({ hasText: "Member invitation" });
        const pending = list
          .getByRole("listitem")
          .filter({ hasText: "Admin invitation" });
        await expect(stale).toBeVisible();
        await expect(pending).toBeVisible();

        await browser.evaluate(
          async ({ organizationId, invitationId, failRefresh }) => {
            await window.sandrunInvitationRevokeFixture!.stale(
              organizationId,
              invitationId,
              failRefresh,
            );
            return null;
          },
          { organizationId: GLOBEX, invitationId: staleId, failRefresh },
        );
        await stale.getByRole("button", "Revoke").tap();
        await expect(
          screen
            .getByRole("listitem")
            .filter({ hasText: "only a pending invitation can be revoked" }),
        ).toBeVisible();
        // Wait for the toast to slide into the viewport before capturing it.
        await expect
          .poll(() =>
            browser.evaluate(() => {
              const toast = document.querySelector(".dui-toast");
              return (
                toast != null &&
                toast.getBoundingClientRect().bottom <= window.innerHeight
              );
            }),
          )
          .toBe(true);

        if (failRefresh) {
          const notice = screen.getByText(/The last refresh failed/);
          await expect(notice).toBeVisible();
          await expect(stale).toBeVisible();
          await app.screenshot("stale-invitation-refresh-failed");
          await screen.getByRole("button", "Try again").tap();
          await expect(notice).toBeHidden();
        }
        await expect(stale).toBeHidden();
        await expect(pending).toBeVisible();
        expect(
          await browser.evaluate(() => {
            const { listRequests, revokeRequests } =
              window.sandrunInvitationRevokeFixture!;
            return { listRequests, revokeRequests };
          }),
        ).toEqual({
          listRequests: Array.from({ length: failRefresh ? 2 : 1 }, () => ({
            organizationId: GLOBEX,
            pageToken: "",
          })),
          revokeRequests: [{ organizationId: GLOBEX, invitationId: staleId }],
        });
        await app.screenshot(
          failRefresh
            ? "stale-invitation-read-retried"
            : "stale-invitation-removed",
        );
      },
    );
  }
});

describe("entry URL cleanup", () => {
  beforeEach(async ({ app, browser, screen }) => {
    await browser.addInitScript(() => {
      performance.mark("entry-history", {
        detail: { url: location.href, length: history.length },
      });
    });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  });

  async function expectAddress(
    browser: WebFixtures["browser"],
    url: string,
    initialUrl: string,
  ) {
    const address = await browser.evaluate(() => ({
      url: location.href,
      length: history.length,
      entry: (
        performance.getEntriesByName("entry-history")[0] as PerformanceMark
      ).detail as { url: string; length: number },
    }));
    expect(address.url).toBe(url);
    expect(address.entry).toEqual({
      url: initialUrl,
      length: address.length,
    });
  }

  for (const slashes of [1, 2, 3]) {
    test(`preserves ${slashes} leading slashes in GitHub setup`, async ({
      app,
      browser,
      screen,
    }) => {
      const setup = `${app.baseUrl}${"/".repeat(slashes)}github/setup`;
      const callback = `${setup}?installation_id=51000001&code=e2e_code&state=mock-state#return`;
      await app.open(callback);
      await expect(
        screen.getByRole("combobox", "SandRun organization"),
      ).toBeVisible();
      await expectAddress(browser, `${setup}#return`, callback);
      await app.screenshot("github-setup-query-cleared");
    });

    test(`preserves ${slashes} leading slashes in an invitation`, async ({
      app,
      browser,
      screen,
    }) => {
      const invitation = `${app.baseUrl}${"/".repeat(slashes)}invitations/accept?source=fixture`;
      const initialUrl = `${invitation}#secret=sri_fixture_invalid`;
      await app.open(initialUrl);
      const join = screen.getByRole("button", "Join organization");
      await expect(join).toBeVisible();
      await expectAddress(browser, invitation, initialUrl);
      await join.tap();
      const error = screen.getByText(
        "It was not found, or you no longer have access to it.",
      );
      await expect(error).toBeVisible();
      await app.screenshot("sandrun-before-replacement");
      await browser.evaluate(() => {
        location.replace("#secret=sri_mock_contoso_invitation");
        return null;
      });
      await expect(error).toBeHidden();
      await expectAddress(browser, invitation, initialUrl);
      await app.screenshot("sandrun-after-replacement");
      await join.tap();
      await expect(screen.getByRole("combobox", "Organization")).toContainText(
        "Contoso",
      );
    });
  }
});

describe("focus after closing the profile and integration forms", () => {
  /** Focuses a button inside `scope`, as Tab would. */
  async function focusButton(
    browser: WebFixtures["browser"],
    name: string,
    scope = "main",
  ) {
    await browser.evaluate(
      ({ name, scope }: { name: string; scope: string }) => {
        Array.from(document.querySelectorAll<HTMLElement>(`${scope} button`))
          .find((button) => button.textContent === name)
          ?.focus();
        return null;
      },
      { name, scope },
    );
  }

  for (const form of [
    {
      path: "profiles",
      list: "Runner profiles",
      create: "Create runner profile",
      title: "Create a runner profile",
    },
    {
      path: "integrations",
      list: "Agent integrations",
      create: "Create agent integration",
      title: "Create an agent integration",
    },
  ]) {
    test(`returns focus to the ${form.path} form opener`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/${form.path}`);
      const create = screen.getByRole("button", form.create);
      await expect(create).toBeVisible();
      const createDialog = screen.getByRole("dialog", form.title);

      await focusButton(browser, form.create);
      await browser.keyboard.press("Enter");
      await expect(createDialog).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(createDialog).toBeHidden();
      await expect(create).toBeFocused();
      await app.screenshot(`${form.path}-create-focus-after-escape`);
      await waitForDialogExit(browser);

      const list = screen.getByRole("list", form.list);
      const edit = list
        .getByRole("listitem")
        .first()
        .getByRole("button", "Edit");
      await focusButton(browser, "Edit", `ul[aria-label="${form.list}"]`);
      await expect(edit).toBeFocused();
      await browser.keyboard.press("Enter");
      const editDialog = screen.getByRole("dialog");
      await expect(editDialog).toBeVisible();
      await editDialog.getByRole("button", "Cancel").tap();
      await expect(editDialog).toBeHidden();
      await expect(edit).toBeFocused();
      await waitForDialogExit(browser);

      await browser.keyboard.press("Enter");
      await expect(editDialog).toBeVisible();
      await editDialog.getByRole("button", "Save changes").tap();
      await expect(editDialog).toBeHidden();
      await expect(edit).toBeFocused();
      await app.screenshot(`${form.path}-edit-focus-after-save`);
    });
  }
});

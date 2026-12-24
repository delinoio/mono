// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { AgentVersionPolicyMode } from "@delino/ownsand-protos/v1/common_pb";
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect, type Locator, type Screen } from "e2e";
import { waitForDialogExit } from "./dialog-exit.ts";

// The suite runs the development server with PUBLIC_OWNSAND_MOCK_API=true
// (see e2e.config.ts): an in-browser fake control plane and a fake signed-in
// user. These IDs and the secret come from src/mock/mock-api.ts.
const ACME = "0193a000-0000-7000-8000-000000000001";
const NORTHWIND = "0193a000-0000-7000-8000-000000000002";
const CONTOSO = "0193a000-0000-7000-8000-000000000003";
const BUILD_BOX = "0193a000-0000-7000-8000-0000000000d1";
/**
 * A toast closes itself after five seconds, and five seconds is also the
 * default budget of an assertion. A wait for the toast to close starts after
 * the wait for it to open. It can end together with the toast timer, so a busy
 * runner makes it fail. Allow twice the toast lifetime.
 */
const TOAST_EXPIRY = { timeout: 10_000 };
const INVITATION_SECRET = "osi_mock_contoso_invitation";
// A seeded Acme invitation. The mock user already belongs to Acme, so
// accepting it fails and leaves the invitation unused.
const ACME_INVITATION_SECRET = "osi_7f3a_unused";
const MEMBERSHIP_TEST_TIME = Date.UTC(2026, 10, 20, 12);
const SEED_MEMBERSHIP_TIME = Date.UTC(2026, 9, 21, 12);

async function joinedLabel(browser: Browser, time: number): Promise<string> {
  return browser.evaluate((ms) => {
    const label = new Date(ms).toLocaleString("en-US", {
      dateStyle: "medium",
      timeStyle: "short",
    });
    return `Joined ${label}`;
  }, time);
}

type ResourceWrite = {
  resources?: { vcpuCount: number; memoryMib: string; diskGib: string };
  limits?: {
    vcpuCount: number;
    memoryMib: string;
    diskGib: string;
    vcpuOvercommitPercent: number;
  };
};

function trackResourceMutation(
  browser: Browser,
  method: "CreateSandbox" | "ReplaceDeviceLimits",
) {
  return browser.evaluate((method) => {
    sessionStorage.setItem("ownsand-e2e-tracked-mutation", method);
    return true;
  }, method);
}

function resourceWrites(browser: Browser) {
  return browser.evaluate(() => {
    const calls = sessionStorage.getItem(
      "ownsand-e2e-resource-mutation-inputs",
    );
    return (JSON.parse(calls ?? "[]") as string[]).map(
      (call) => JSON.parse(call) as ResourceWrite,
    );
  });
}

async function failOnWindowFocus({ key, code }: { key: string; code: Code }) {
  sessionStorage.setItem(key, String(code));
  const now = Date.now;
  // Treat the queries as stale when React Query handles the visibility event.
  Date.now = () => now() + 11_000;
  try {
    window.dispatchEvent(new Event("visibilitychange"));
    // React Query checks staleness after resuming paused mutations.
    await Promise.resolve();
  } finally {
    Date.now = now;
  }
  return true;
}

describe("sign-in", () => {
  test("signs in and lists the organizations", async ({ app, screen }) => {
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
  });
});

describe("routing", () => {
  test("opens the same organization and sandbox with UUID case variants", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    const sandboxId = "0193a000-0000-7000-8000-0000000000a1";
    const cases = [
      { organizationId: ACME, sandboxId, screenshot: "sandbox-lowercase-ids" },
      { organizationId: ACME.toUpperCase(), sandboxId },
      { organizationId: ACME, sandboxId: sandboxId.toUpperCase() },
      {
        organizationId: ACME.toUpperCase(),
        sandboxId: sandboxId.toUpperCase(),
        screenshot: "sandbox-uppercase-ids",
      },
    ];
    for (const { organizationId, sandboxId, screenshot } of cases) {
      await app.open(`/orgs/${organizationId}/sandboxes/${sandboxId}`);
      await expect(
        screen.getByRole("navigation", "Organization"),
      ).toContainText("Acme Robotics · Owner");
      await expect(
        screen.getByRole("heading", "Sandbox", { level: 1 }),
      ).toBeVisible();
      await expect(screen.getByText("0193a000…00a1").first()).toBeVisible();
      await expect(screen.getByRole("button", "Pause")).toBeVisible();
      if (screenshot !== undefined) await app.screenshot(screenshot);
    }
  });

  test("shows not found for missing organization and sandbox UUIDs", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    const missingId = "0193A000-0000-7000-8000-0000000000FF";
    const notFound = "It was not found, or you no longer have access to it.";

    await app.open(`/orgs/${missingId}/sandboxes`);
    await expect(
      screen.getByRole("link", "Go to your organizations"),
    ).toBeVisible();
    await expect(screen.getByText(notFound)).toBeVisible();

    await app.open(`/orgs/${ACME}/sandboxes/${missingId}`);
    await expect(screen.getByRole("navigation", "Organization")).toBeVisible();
    await expect(screen.getByText(notFound)).toBeVisible();
  });

  test("shows Page not found for a malformed percent escape and recovers", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();

    // The development server answers a raw malformed URL with 400 before the
    // app loads, so the failure is reachable only through client-side
    // navigation. Push the malformed path and fire popstate, as a history
    // traversal does, so the console parses it in the browser.
    await browser.evaluate(() => {
      window.history.pushState(null, "", "/orgs/%/sandboxes");
      window.dispatchEvent(new PopStateEvent("popstate"));
      return true;
    });

    await expect(
      screen.getByRole("heading", "Page not found", { level: 1 }),
    ).toBeVisible();

    await screen.getByRole("link", "Go to your organizations").tap();

    await expect(browser).toHaveURL("/");
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
  });
});

describe("organizations", () => {
  test("retranslates the invitation link error and keeps the draft", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    const invalidLink = "invalid invitation";
    await screen.getByRole("textbox", "Invitation link").fill(invalidLink);
    await screen.getByRole("button", "Continue").tap();
    // Scope both messages to the join region. The UI SDK also announces a
    // field error through a shared live region outside it, which holds the
    // same text until the next announcement, so an unscoped text lookup can
    // match two nodes.
    const englishError = screen
      .getByRole("region", "Join with an invitation")
      .getByText("Paste the whole invitation link.");
    await expect(englishError).toBeVisible();
    await app.screenshot("invitation-link-error-en");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "한국어").tap();
    const input = screen.getByRole("textbox", "초대 링크");
    const koreanError = screen
      .getByRole("region", "초대로 조직 가입")
      .getByText("초대 링크 전체를 붙여넣으세요.");
    await expect(koreanError).toBeVisible();
    await expect(screen.getByRole("region", "알림")).toHaveCount(0);
    await expect(screen.getByRole("region", "Notifications")).toHaveCount(0);
    await expect(englishError).toBeHidden();
    await expect(input).toHaveValue(invalidLink);
    await app.screenshot("invitation-link-error-ko");

    await input.fill(
      `https://ownsand.delino.io/invitations/accept#secret=${INVITATION_SECRET}`,
    );
    await expect(koreanError).toBeHidden();
    await screen.getByRole("button", "계속").tap();
    await expect(browser).toHaveURL("/invitations/accept");
    await expect(screen.getByRole("button", "초대 수락")).toBeVisible();
  });

  test("creates an organization from a dialog that focuses its only input", async ({
    app,
    screen,
    browser,
  }) => {
    await browser.addInitScript((ms) => {
      Date.now = () => ms;
      sessionStorage.setItem("ownsand-e2e-organization-timestamps", "true");
    }, MEMBERSHIP_TEST_TIME);
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    await expect(
      screen.getByRole("link", "Members", { exact: true }),
    ).toBeVisible();
    expect(
      await browser.evaluate(
        (id) =>
          sessionStorage.getItem(
            `ownsand-e2e-organization-timestamps-GetOrganization-${id}`,
          ),
        ACME,
      ),
    ).toBe(String(Date.UTC(2026, 8, 21, 12)));
    await screen.getByRole("link", "OwnSand", { exact: true }).tap();
    await screen.getByRole("button", "Create organization").tap();

    await expect(screen.getByLabel("Organization name")).toBeFocused();
    await browser.keyboard.type("Fabrikam");
    await screen.getByRole("button", "Create").tap();

    await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+\/sandboxes$/);
    await expect(
      screen.getByText("Fabrikam", { exact: false }).first(),
    ).toBeVisible();
    await screen.getByRole("link", "Members", { exact: true }).tap();
    await expect(
      screen.getByText(await joinedLabel(browser, MEMBERSHIP_TEST_TIME), {
        exact: true,
      }),
    ).toBeVisible();
    const timestamps = await browser.evaluate(() => {
      const organizationId = location.pathname.split("/")[2];
      return ["CreateOrganization", "GetOrganization"].map((method) =>
        sessionStorage.getItem(
          `ownsand-e2e-organization-timestamps-${method}-${organizationId}`,
        ),
      );
    });
    expect(timestamps).toEqual([
      String(MEMBERSHIP_TEST_TIME),
      String(MEMBERSHIP_TEST_TIME),
    ]);
    await app.screenshot("created-organization-owner-join-time");
  });

  test("returns focus to Create organization after Escape closes the dialog", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("button", "Create organization").tap();
    await expect(screen.getByLabel("Organization name")).toBeFocused();

    await browser.keyboard.press("Escape");

    await expect(screen.getByLabel("Organization name")).toBeHidden();
    await expect(
      screen.getByRole("button", "Create organization"),
    ).toBeFocused();
  });
});

describe("binary detail replies", () => {
  function allowDetailReply(key: string) {
    sessionStorage.removeItem(key);
    return true;
  }

  for (const { method, segment, id, heading, action } of [
    {
      method: "GetSandbox",
      segment: "sandboxes",
      id: "0193a000-0000-7000-8000-0000000000a1",
      heading: "Sandbox",
      action: "Pause",
    },
    {
      method: "GetDevice",
      segment: "devices",
      id: BUILD_BOX,
      heading: "build-box-1",
      action: "Remove device",
    },
  ]) {
    test(`offers retry for empty ${method} replies and keeps loaded detail`, async ({
      app,
      browser,
      screen,
    }) => {
      const key = "ownsand-e2e-empty-detail";
      const detail = screen.getByRole("heading", heading, { level: 1 });
      const detailAction = screen.getByRole("button", action);
      const navigation = screen.getByRole("navigation", "Organization");
      const retry = screen.getByRole("button", "Try again");
      const refreshError = screen.getByText(/The last refresh failed/);

      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate(
        ({ key, method }) => {
          sessionStorage.setItem(key, method);
          return true;
        },
        { key, method },
      );
      await app.open(`/orgs/${ACME}/${segment}/${id}`);

      await expect(
        screen.getByText("Something went wrong. Try again."),
      ).toBeVisible();
      await expect(detail).toBeHidden();
      await expect(navigation).toBeVisible();
      await app.screenshot(`${method}-empty-initial`);

      await browser.evaluate(allowDetailReply, key);
      await retry.tap();
      await expect(detail).toBeVisible();
      await expect(retry).toBeHidden();

      await browser.evaluate(
        async ({ key, method }) => {
          sessionStorage.setItem(key, method);
          const now = Date.now;
          // Make the loaded detail stale for the visibility refresh.
          Date.now = () => now() + 11_000;
          try {
            window.dispatchEvent(new Event("visibilitychange"));
            await Promise.resolve();
          } finally {
            Date.now = now;
          }
          return true;
        },
        { key, method },
      );

      await expect(refreshError).toBeVisible();
      await expect(detail).toBeVisible();
      await expect(detailAction).toBeVisible();
      await expect(navigation).toBeVisible();
      await app.screenshot(`${method}-empty-refresh`);

      await browser.evaluate(allowDetailReply, key);
      await retry.tap();
      await expect(refreshError).toBeHidden();
      await expect(detail).toBeVisible();
      await expect(retry).toBeHidden();
      await app.screenshot(`${method}-recovered`);

      await app.open(
        `/orgs/${ACME}/${segment}/0193a000-0000-7000-8000-0000000000ff`,
      );
      await expect(
        screen.getByText(
          "It was not found, or you no longer have access to it.",
        ),
      ).toBeVisible();
      await expect(detail).toBeHidden();
      await expect(retry).toBeHidden();
      await expect(navigation).toBeVisible();
    });
  }
});

describe("organization list errors", () => {
  const refreshNotice = /The last refresh failed/;
  const listName = "Your organizations";

  test("keeps loaded rows while retrying a failed refresh", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    const acme = screen.getByRole("link", "Acme Robotics Owner");
    const northwind = screen.getByRole("link", "Northwind Labs Member");
    await expect(northwind).toBeVisible();

    await browser.evaluate(failOnWindowFocus, {
      key: "ownsand-e2e-organization-list-error",
      code: Code.Unavailable,
    });

    const notice = screen.getByText(refreshNotice);
    await expect(notice).toBeVisible();
    await expect(acme).toBeVisible();
    await expect(northwind).toBeVisible();
    await app.screenshot("organization-refresh-failed");

    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-organization-list-error", "hold");
      return true;
    });
    const retry = screen.getByRole("button", "Try again");
    await retry.tap();
    await expect(retry).toHaveAttribute("disabled", "");
    await expect(acme).toBeVisible();
    await expect(northwind).toBeVisible();
    await app.screenshot("organization-refresh-retrying");

    await browser.evaluate(() => {
      sessionStorage.removeItem("ownsand-e2e-organization-list-error");
      window.dispatchEvent(new Event("ownsand-e2e-release-organization-list"));
      return true;
    });
    await expect(notice).toBeHidden();
    await expect(acme).toBeVisible();
    await expect(northwind).toBeVisible();
    await app.screenshot("organization-refresh-recovered");
  });

  test("replaces the list when the session ends during a refresh", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    const list = screen.getByRole("list", listName);
    await expect(list).toBeVisible();

    await browser.evaluate(failOnWindowFocus, {
      key: "ownsand-e2e-organization-list-error",
      code: Code.Unauthenticated,
    });

    await expect(
      screen.getByText("Your session ended. Sign in again."),
    ).toBeVisible();
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    await expect(list).toBeHidden();
    await expect(screen.getByText(refreshNotice)).toBeHidden();
    await app.screenshot("organization-refresh-ended-session");
  });

  test("shows a full error when the first organization request fails", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((code) => {
      sessionStorage.setItem(
        "ownsand-e2e-organization-list-error",
        String(code),
      );
      return true;
    }, Code.Unavailable);
    await screen.getByRole("button", "Sign in with Delino").tap();

    await expect(
      screen.getByText(
        "OwnSand is not available right now. Try again in a moment.",
      ),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Try again")).toBeVisible();
    await expect(screen.getByRole("list", listName)).toBeHidden();
    await expect(screen.getByText(refreshNotice)).toBeHidden();
    await app.screenshot("organization-first-load-failed");
  });
});

describe("sandboxes", () => {
  test("lists active sandboxes and shows ended ones on request", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/sandboxes`);

    await expect(
      screen.getByRole("heading", "Sandboxes", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByText("Paused")).toBeVisible();
    await expect(screen.getByText("Deleted")).toBeHidden();

    await screen.getByRole("checkbox", "Show ended sandboxes").tap();
    await expect(screen.getByText("Deleted")).toBeVisible();

    await screen.getByRole("checkbox", "Show ended sandboxes").tap();
    await expect(screen.getByText("Deleted")).toBeHidden();
    await expect(screen.getByText("Paused")).toBeVisible();
    await expect(screen.getByRole("button", "Show more")).toBeHidden();
  });

  test("refreshes device allocation after creating and deleting a sandbox", async ({
    app,
    screen,
    browser,
  }) => {
    // Stop the clock that React Query reads, so cached device queries never
    // become stale by age, even on a slow runner. Only an invalidation after
    // a sandbox mutation can then update the allocation.
    await browser.addInitScript(() => {
      const loadedAt = Date.now();
      Date.now = () => loadedAt;
    });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/devices`);

    const checkAllocation = async (
      vcpu: number,
      memory: number,
      disk: number,
      phase: string,
    ) => {
      const table = screen.getByRole("region", "Device list");
      for (const value of [
        `${vcpu} of 24 (16 × 1.5)`,
        `${memory} GiB of 64 GiB`,
        `${disk} of 500 GiB`,
      ]) {
        await expect(
          table.getByRole("cell", value, { exact: true }),
        ).toBeVisible();
      }
      await expect(
        table.getByRole("cell", "20 of 0 GiB", { exact: true }),
      ).toBeVisible();
      await app.screenshot(`device-allocation-list-${phase}`);

      await table.getByRole("link", "build-box-1").tap();
      await expect(
        screen.getByText(`${vcpu} vCPU · ${memory} GiB · ${disk} GiB disk`, {
          exact: true,
        }),
      ).toBeVisible();
      await app.screenshot(`device-allocation-detail-${phase}`);
    };
    await checkAllocation(10, 20, 80, "before-create");

    await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
    await screen.getByRole("button", "Create sandbox").tap();
    const dialog = screen.getByRole("dialog", "Create a sandbox");
    await dialog.getByLabel("vCPUs").fill("3");
    await dialog.getByLabel("Memory (MiB)").fill("2048");
    await dialog.getByLabel("Disk (GiB)").fill("17");
    await dialog.getByRole("combobox", "Device").tap();
    await screen.getByRole("option", /build-box-1/).tap();
    await dialog.getByRole("button", "Create").tap();
    await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
    const sandboxPath = await browser.evaluate(() => location.pathname);

    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await checkAllocation(13, 22, 97, "after-create");
    await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
    await browser.locator(`a[href="${sandboxPath}"]`).tap();
    await screen.getByRole("button", "Delete", { exact: true }).tap();
    await screen
      .getByRole("alertdialog", "Delete this sandbox?")
      .getByRole("button", "Delete sandbox")
      .tap();
    await expect(
      screen.getByText("Deleted by a caller", { exact: true }),
    ).toBeVisible();

    await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await expect(browser).toHaveURL(`/orgs/${ACME}/devices`);
    await checkAllocation(10, 20, 80, "after-delete");
  });

  test("shows a field error when the sandbox disk exceeds 8589934591 GiB", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/sandboxes`);
    await screen.getByRole("button", "Create sandbox").tap();
    await trackResourceMutation(browser, "CreateSandbox");

    const dialog = screen.getByRole("dialog", "Create a sandbox");
    const disk = dialog.getByLabel("Disk (GiB)");
    await disk.fill("8589934592");
    await dialog.getByRole("button", "Create").tap();

    await expect(dialog).toBeVisible();
    await expect(disk).toHaveAttribute("aria-invalid", "true");
    await expect(
      dialog.getByText("Enter a whole number of GiB from 1 to 8589934591."),
    ).toBeVisible();
    expect(await resourceWrites(browser)).toHaveLength(0);
    await app.screenshot("sandbox-create-oversized-disk");

    await disk.fill("8589934591");
    await dialog.getByRole("button", "Create").tap();
    await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
    const writes = await resourceWrites(browser);
    expect(writes).toHaveLength(1);
    expect(writes[0]?.resources?.diskGib).toBe("8589934591");
  });

  for (const [field, name, expected, message] of [
    ["vCPUs", "vcpuCount", 1, "Enter at least 1 vCPU."],
    ["Disk (GiB)", "diskGib", "1", "Enter the disk size in GiB."],
  ] as const) {
    for (const submission of ["Enter", "blur"] as const) {
      test(`rejects zero sandbox ${field} on ${submission}`, async ({
        app,
        screen,
        browser,
      }) => {
        await app.open("/");
        await screen.getByRole("button", "Sign in with Delino").tap();
        await app.open(`/orgs/${ACME}/sandboxes`);
        await screen.getByRole("button", "Create sandbox").tap();

        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const input = dialog.getByLabel(field);
        const create = dialog.getByRole("button", "Create");
        await trackResourceMutation(browser, "CreateSandbox");
        await input.tap();
        await browser.keyboard.press("ControlOrMeta+A");
        await browser.keyboard.type("0");
        if (submission === "Enter") {
          await browser.keyboard.press("Enter");
        } else {
          await browser.keyboard.press("Tab");
          await create.tap();
        }

        await expect(dialog).toBeVisible();
        await expect(input).toHaveValue("0");
        await expect(input).toHaveAttribute("aria-invalid", "true");
        await expect(dialog.getByText(message)).toBeVisible();
        expect(await resourceWrites(browser)).toHaveLength(0);

        if (submission === "Enter") {
          await browser.keyboard.press("ArrowUp");
        } else {
          await input.tap();
          await browser.keyboard.press("ControlOrMeta+A");
          await browser.keyboard.type("1");
        }
        await expect(input).toHaveValue("1");
        expect(await resourceWrites(browser)).toHaveLength(0);
        await create.tap();
        await expect(dialog).toBeHidden();
        await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
        const writes = await resourceWrites(browser);
        expect(writes).toHaveLength(1);
        expect(writes[0]?.resources?.[name]).toBe(expected);
      });
    }
  }

  for (const [field, name, fraction, correction, expected, message] of [
    [
      "vCPUs",
      "vcpuCount",
      "2.5",
      "3",
      3,
      "Enter a whole number of vCPUs from 1 to 2147483647.",
    ],
    [
      "Memory (MiB)",
      "memoryMib",
      "1000.5",
      "1000",
      "1000",
      "Enter a whole number of MiB from 1 to 9007199254740991.",
    ],
    [
      "Disk (GiB)",
      "diskGib",
      "20.5",
      "21",
      "21",
      "Enter a whole number of GiB from 1 to 8589934591.",
    ],
  ] as const) {
    test(`rejects fractional sandbox ${field} on Enter and after blur`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/sandboxes`);
      await screen.getByRole("button", "Create sandbox").tap();

      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const input = dialog.getByLabel(field);
      await trackResourceMutation(browser, "CreateSandbox");
      await input.fill(fraction);
      await browser.keyboard.press("Enter");
      await expect(input).toHaveAttribute("aria-invalid", "true");
      await expect(dialog.getByText(message)).toBeVisible();
      expect(await resourceWrites(browser)).toHaveLength(0);

      const secondFraction = `${fraction}5`;
      await input.fill(secondFraction);
      await browser.keyboard.press("Tab");
      await dialog.getByRole("button", "Create").tap();
      await expect(dialog).toBeVisible();
      await expect(input).toHaveValue(secondFraction);
      await expect(dialog.getByText(message)).toBeVisible();
      expect(await resourceWrites(browser)).toHaveLength(0);
      await app.screenshot(`sandbox-fraction-${name}`);

      await input.fill(correction);
      if (name === "memoryMib") {
        await browser.keyboard.press("Tab");
        await expect(input).toHaveValue("1,000");
        await input.tap();
        await browser.keyboard.press("ArrowUp");
        await expect(input).toHaveValue("1,001");
        await input.fill("1000");
        await browser.keyboard.press("Shift+ArrowUp");
        await expect(input).toHaveValue("1,256");
        await input.fill(correction);
      }
      await dialog.getByRole("button", "Create").tap();
      await expect(dialog).toBeHidden();
      await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
      const writes = await resourceWrites(browser);
      expect(writes).toHaveLength(1);
      expect(writes[0]?.resources?.[name]).toBe(expected);
    });
  }

  test("pauses and resumes a sandbox", async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(
      `/orgs/${ACME}/sandboxes/0193a000-0000-7000-8000-0000000000a1`,
    );

    await screen.getByRole("button", "Pause").tap();
    await expect(screen.getByRole("button", "Resume")).toBeVisible();
    await screen.getByRole("button", "Resume").tap();
    await expect(screen.getByRole("button", "Pause")).toBeVisible();
  });
});

describe("API keys", () => {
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
    await browser.keyboard.type("nightly-ci");
    await screen.getByRole("button", "Create key").tap();

    const dialog = screen.getByRole("dialog", "Your new API key");
    await expect(dialog).toContainText("appears only once");
    await expect(dialog).toContainText("osk_");

    // The focus starts on Copy, so Enter copies and keeps the dialog open;
    // one Tab reaches Done.
    await expect(screen.getByRole("button", "Copy")).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(dialog).toBeVisible();
    await browser.keyboard.press("Tab");
    await expect(screen.getByRole("button", "Done")).toBeFocused();

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    const nightlyRow = screen
      .getByRole("list", "API keys")
      .getByRole("listitem")
      .filter({ hasText: "nightly-ci" });
    await expect(nightlyRow.getByText("Active", { exact: true })).toBeVisible();
    await expect(screen.getByRole("button", "Create API key")).toBeFocused();
  });

  test("shows the revoked key and removes its Revoke action", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/api-keys`);
    const revoke = screen.getByRole("button", /^Revoke API key ci-runner/);
    await revoke.tap();
    await screen
      .getByRole("alertdialog", "Revoke ci-runner?")
      .getByRole("button", "Revoke key")
      .tap();

    const runnerRow = screen
      .getByRole("list", "API keys")
      .getByRole("listitem")
      .filter({ hasText: "ci-runner" });
    await expect(runnerRow.getByText("Revoked", { exact: true })).toBeVisible();
    await expect(revoke).toBeHidden();
  });
});

describe("devices", () => {
  test("retranslates the device limit error and keeps the draft", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);

    const invalidMemory = "-1";
    await screen.getByRole("textbox", "Memory limit (MiB)").fill(invalidMemory);
    await screen.getByRole("button", "Save limits").tap();
    const englishError = screen
      .getByRole("region", "Limits")
      .getByText(
        "Memory limit must be a whole number from 0 to 9223372036854775807.",
      );
    await expect(englishError).toBeVisible();
    await app.screenshot("device-memory-limit-error-en");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "한국어").tap();
    const input = screen.getByRole("textbox", "메모리 한도(MiB)");
    const koreanError = screen
      .getByRole("region", "한도")
      .getByText(
        "메모리 한도는 0부터 9223372036854775807까지의 정수여야 합니다.",
      );
    await expect(koreanError).toBeVisible();
    await expect(englishError).toBeHidden();
    await expect(input).toHaveValue(invalidMemory);
    await app.screenshot("device-memory-limit-error-ko");

    await input.fill("4096");
    await expect(koreanError).toBeHidden();
    await screen.getByRole("button", "한도 저장").tap();
    await expect(
      screen.getByRole("region", "알림").getByText("기기 한도를 저장했습니다."),
    ).toBeVisible();
  });

  test("shows the effective vCPU limit with overcommit", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);

    await expect(
      screen.getByRole("status", "Effective vCPU limit"),
    ).toContainText("24");
    await expect(screen.getByRole("button", "Remove device")).toBeVisible();
  });

  test("keeps the saved vCPU limit when the console language changes", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);

    const englishVcpu = screen.getByLabel("vCPU limit");
    await englishVcpu.fill("1001");
    await screen.getByRole("button", "Save limits").tap();
    await expect(
      screen
        .getByRole("region", "Notifications")
        .getByText("The device limits are saved."),
    ).toBeVisible();
    await expect(englishVcpu).toHaveValue("1,001");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Deutsch").tap();
    const germanVcpu = screen.getByLabel("vCPU-Limit", { exact: true });
    await expect(germanVcpu).toHaveValue("1.001");
    await app.screenshot("device-vcpu-limit-in-german");

    await trackResourceMutation(browser, "ReplaceDeviceLimits");
    await screen.getByLabel("Arbeitsspeicherlimit (MiB)").fill("4096");
    await screen.getByRole("button", "Limits speichern").tap();
    await expect(
      screen
        .getByRole("region", "Benachrichtigungen")
        .getByText("Die Gerätelimits wurden gespeichert."),
    ).toBeVisible();

    const writes = await resourceWrites(browser);
    expect(writes).toHaveLength(1);
    expect(writes[0]?.limits?.vcpuCount).toBe(1001);
    expect(writes[0]?.limits?.memoryMib).toBe("4096");
    await expect(germanVcpu).toHaveValue("1.001");
  });

  test("rejects a fractional device vCPU limit on Enter and after blur", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);

    const input = screen.getByLabel("vCPU limit");
    const notifications = screen.getByRole("region", "Notifications");
    const message = "vCPU limit must be a whole number from 0 to 2147483647.";
    await trackResourceMutation(browser, "ReplaceDeviceLimits");
    await input.fill("2.5");
    await browser.keyboard.press("Enter");
    await expect(input).toHaveAttribute("aria-invalid", "true");
    await expect(
      screen.getByRole("region", "Limits").getByText(message),
    ).toBeVisible();
    await expect(notifications.getByText(message)).toBeVisible();
    expect(await resourceWrites(browser)).toHaveLength(0);

    await input.fill("0.5");
    await browser.keyboard.press("Tab");
    await screen.getByRole("button", "Save limits").tap();
    await expect(input).toHaveValue("0.5");
    await expect(input).toHaveAttribute("aria-invalid", "true");
    expect(await resourceWrites(browser)).toHaveLength(0);
    await app.screenshot("device-fraction-field-and-toast");

    await input.fill("0");
    await screen.getByRole("button", "Save limits").tap();
    await expect(
      notifications.getByText("The device limits are saved."),
    ).toBeVisible();
    const writes = await resourceWrites(browser);
    expect(writes).toHaveLength(1);
    expect(writes[0]?.limits?.vcpuCount).toBe(0);
    await expect(input).toHaveValue("0");
  });

  for (const submit of ["Enter", "Save limits"] as const) {
    test(`rejects a typed negative device vCPU limit on ${submit}`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);

      const input = screen.getByLabel("vCPU limit");
      const save = screen.getByRole("button", "Save limits");
      const notifications = screen.getByRole("region", "Notifications");
      const message = "vCPU limit must be a whole number from 0 to 2147483647.";
      await expect(input).toHaveValue("16");
      await trackResourceMutation(browser, "ReplaceDeviceLimits");
      await input.fill("");
      await browser.keyboard.type("-1");
      if (submit === "Enter") {
        await browser.keyboard.press("Enter");
      } else {
        await browser.keyboard.press("Tab");
        await save.tap();
      }
      await expect(input).toHaveValue("-1");
      await expect(input).toHaveAttribute("aria-invalid", "true");
      await expect(notifications.getByText(message)).toBeVisible();
      await expect(
        screen.getByRole("region", "Limits").getByText(message),
      ).toBeVisible();
      expect(await resourceWrites(browser)).toHaveLength(0);

      await input.fill("-2");
      await expect(input).toHaveValue("-2");
      await expect(input).not.toHaveAttribute("aria-invalid", "true");
      await input.fill("0");
      await save.tap();
      await expect(
        notifications.getByText("The device limits are saved."),
      ).toBeVisible();
      await expect(input).toHaveValue("0");
      const writes = await resourceWrites(browser);
      expect(writes).toHaveLength(1);
      expect(writes[0]?.limits).toEqual({
        vcpuCount: 0,
        memoryMib: "65536",
        diskGib: "500",
        vcpuOvercommitPercent: 150,
      });
    });
  }

  test("shows saved device limits when returning to the device page", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);

    const disk = screen.getByLabel("Disk limit (GiB)");
    await expect(disk).toHaveValue("500");
    await disk.fill("600");
    await screen.getByRole("button", "Save limits").tap();
    await expect(
      screen
        .getByRole("region", "Notifications")
        .getByText("The device limits are saved."),
    ).toBeVisible();

    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await expect(screen.getByText("80 of 600 GiB")).toBeVisible();
    await screen.getByRole("link", "build-box-1").tap();
    await expect(disk).toHaveValue("600");
  });

  test("returns to Devices while the removed device refresh is pending", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/devices`);
    await expect(screen.getByText("build-box-1").first()).toBeVisible();
    await expect(screen.getByText("studio-mac").first()).toBeVisible();
    const studioDisk = screen.getByRole("cell", "20 of 0 GiB", { exact: true });
    await expect(studioDisk).toBeVisible();

    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);
    await screen.getByRole("button", "Remove device").tap();
    const dialog = screen.getByRole("alertdialog", "Remove build-box-1?");
    await expect(dialog).toBeVisible();
    const entries = await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-device-readback", "hold");
      sessionStorage.setItem("ownsand-e2e-tracked-mutation", "RemoveDevice");
      return history.length;
    });

    try {
      await dialog.getByRole("button", "Remove device").tap();
      await expect(browser).toHaveURL(`/orgs/${ACME}/devices`);
      // The mock API omits a removed device from a list request that sets no
      // state, like the real API.
      const deviceList = screen.getByRole("region", "Device list");
      await expect(
        deviceList.getByRole("link", "studio-mac", { exact: true }),
      ).toBeVisible();
      await expect(
        deviceList.getByText("Offline", { exact: true }),
      ).toBeVisible();
      await expect(
        deviceList.getByRole("link", "build-box-1", { exact: true }),
      ).toBeHidden();
      await expect(studioDisk).toBeVisible();
      expect(
        await browser.evaluate(() => ({
          readback: sessionStorage.getItem("ownsand-e2e-device-readback"),
          calls: sessionStorage.getItem("ownsand-e2e-mutation-calls"),
          entries: history.length,
        })),
      ).toEqual({
        readback: "held",
        calls: JSON.stringify(["RemoveDevice"]),
        entries: entries + 1,
      });
      await app.screenshot("devices-before-readback");
    } finally {
      await browser.evaluate(() => {
        dispatchEvent(new Event("ownsand-e2e-device-readback-release"));
        return null;
      });
    }

    await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
    const sandbox = screen.getByRole("link", "0193a000…00a1");
    await expect(sandbox).toBeHidden();
    await screen.getByRole("checkbox", "Show ended sandboxes").tap();
    await sandbox.tap();
    await expect(screen.getByText("Deleted", { exact: true })).toBeVisible();
    await expect(
      screen.getByText("Device removed", { exact: true }),
    ).toBeVisible();
  });

  test("asks before it revokes a pending enrollment token", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/enrollment-tokens`);
    await screen.getByRole("button", "Create token").tap();
    await screen.getByRole("dialog").getByRole("button", "Create token").tap();
    const result = screen.getByRole("dialog", "Your new enrollment token");
    await expect(result).toBeVisible();
    const prefix = await browser.evaluate(() =>
      document.querySelector(".secret-value")!.textContent!.slice(0, 8),
    );
    expect(prefix).toMatch(/^ose_/);
    await result.getByRole("button", "Done").tap();
    await expect(result).toBeHidden();
    await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);

    const revoke = screen.getByRole(
      "button",
      `Revoke enrollment token ${prefix}`,
      {
        exact: true,
      },
    );
    await expect(revoke).toBeVisible();
    await revoke.tap();
    const dialog = screen.getByRole("alertdialog", `Revoke token ${prefix}…?`);
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole("button", "Cancel")).toBeFocused();

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);

    await revoke.tap();
    await dialog.getByRole("button", "Revoke token").tap();
    // Scope the toast to its region: the toast announcer, a live region of the
    // same page, briefly repeats the text and made an unscoped lookup ambiguous.
    await expect(
      screen
        .getByRole("region", "Notifications")
        .getByText("The token is revoked."),
    ).toBeVisible();
    await expect(revoke).toBeHidden();
  });

  test("moves the focus to the page heading after a confirmed removal", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/members`);
    const heading = screen.getByRole("heading", "Members", { level: 1 });
    await expect(heading).toHaveAttribute("tabindex", "-1");

    // Escape keeps the focus on the opener.
    const remove = screen.getByRole("button", "Remove Jun Park");
    await remove.focus();
    await browser.keyboard.press("Enter");
    await expect(screen.getByRole("alertdialog")).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(remove).toBeFocused();

    // A confirmed removal deletes the opener, so the heading gets the focus.
    await browser.keyboard.press("Enter");
    await screen
      .getByRole("alertdialog")
      .getByRole("button", "Remove member")
      .tap();
    await expect(screen.getByText("Jun Park")).toBeHidden();
    await expect(heading).toBeFocused();
  });
});

describe("roles", () => {
  test("hides admin sections from a member", async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${NORTHWIND}/sandboxes`);

    await expect(screen.getByRole("link", "Sandboxes")).toBeVisible();
    await expect(screen.getByRole("link", "API keys")).toBeHidden();
    await expect(screen.getByRole("link", "Enrollment tokens")).toBeHidden();
  });

  test("lets a member leave from the Members page", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(
      screen.getByRole("link", "Northwind Labs Member"),
    ).toBeVisible();
    await app.open(`/orgs/${NORTHWIND}/members`);

    await screen.getByRole("button", "Leave organization").tap();
    await screen
      .getByRole("alertdialog", "Leave this organization?")
      .getByRole("button", "Leave organization")
      .tap();

    await expect(browser).toHaveURL("/");
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
    await expect(
      screen.getByRole("link", "Northwind Labs Member"),
    ).toBeHidden();
  });
});

describe("billing", () => {
  const billingListErrorKey = "ownsand-e2e-billing-list-error";
  const acmeBillingId = "0193a000-0000-7000-8000-0000000000e1";
  const labBillingId = "0193a000-0000-7000-8000-0000000000e2";

  function billingLinkRequests() {
    return JSON.parse(
      sessionStorage.getItem("ownsand-e2e-billing-link-requests") ?? "[]",
    ) as string[];
  }

  function submitBillingForm() {
    document
      .querySelector<HTMLFormElement>('[role="dialog"] form')!
      .requestSubmit();
    return true;
  }

  async function openBillingLinkDialog(screen: Screen, browser: Browser) {
    await screen.getByRole("button", "Unlink billing account").tap();
    const confirm = screen.getByRole("alertdialog");
    await confirm.getByRole("button", "Unlink billing account").tap();
    await expect(confirm).toBeHidden();
    // The closing unlink modal's backdrop swallows the next tap until its exit ends.
    await waitForDialogExit(browser);
    await screen.getByRole("button", "Link a billing account").tap();
    return screen.getByRole("dialog", "Link a billing account");
  }

  test("shows the suspension banner to a member", async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    // The mock API seeds Northwind as suspended.
    await app.open(`/orgs/${NORTHWIND}/sandboxes`);

    const banner = screen.getByRole("region", "This organization is suspended");
    await expect(banner).toBeVisible();
    await expect(banner).toContainText("Running sandboxes are paused");
    await expect(banner).toContainText(
      "creating sandboxes, snapshots, templates and enrollment tokens",
    );
    await expect(banner).toContainText(
      "enrolling a device even with an existing enrollment token",
    );
    await expect(
      banner.getByRole("link", "Manage billing at accounts.delino.io"),
    ).toHaveAttribute("href", "https://accounts.delino.io");
  });

  test("hides Billing on Settings for a member", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(
      screen.getByRole("link", "Northwind Labs Member"),
    ).toBeVisible();

    const settingsPath = `/orgs/${NORTHWIND}/settings`;
    await app.open(settingsPath);

    await expect(browser).toHaveURL(settingsPath);
    await expect(
      screen.getByRole("heading", "Settings", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("region", "Billing")).toBeHidden();
  });

  // The mock derives the month in its usage response from Date.now(). Each
  // case freezes that clock before the page loads and expects the month label
  // that the same fixed UTC instant encodes, so the result cannot depend on
  // when the test runs. The boundary cases sit one second on either side of a
  // UTC month change and also cover a year change. The browser runs in a time
  // zone west of UTC (e2e.config.ts), where the returned start of a month is
  // still in the previous local month.
  const BILLING_MONTH_CASES = [
    {
      name: "mid-month",
      now: Date.UTC(2026, 10, 15, 12),
      month: "November 2026",
    },
    {
      name: "last second of a UTC month",
      now: Date.UTC(2026, 10, 30, 23, 59, 59),
      month: "November 2026",
    },
    {
      name: "first second of the next UTC month",
      now: Date.UTC(2026, 11, 1, 0, 0, 0),
      month: "December 2026",
    },
    {
      name: "first second of a UTC year",
      now: Date.UTC(2027, 0, 1, 0, 0, 0),
      month: "January 2027",
    },
  ];

  for (const { name, now, month } of BILLING_MONTH_CASES) {
    test(`shows the billing account and this month's usage to the owner (${name})`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript((ms) => {
        Date.now = () => ms;
      }, now);
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/settings?tab=billing`);

      const section = screen.getByRole("region", "Billing");
      await expect(section).toContainText("Acme Robotics billing");
      await expect(section).toContainText(`Cost in ${month} (UTC)`);
      // The table is named for the same month as the cost label.
      await expect(
        section.getByRole("table", `Usage in ${month} (UTC)`),
      ).toBeVisible();
      await expect(section).toContainText("$42.52");
      await expect(section).toContainText("Class A RPCs");
      await expect(section).toContainText("$0.00558");
      await app.screenshot(
        `owner-current-month-usage-${name.replaceAll(" ", "-")}`,
      );
      await expect(
        screen.getByRole("region", "This organization is blocked"),
      ).toBeHidden();
    });
  }

  test("shows the sorted first page of linkable billing accounts", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(() => {
      sessionStorage.setItem(
        "ownsand-e2e-paged-list",
        "ListLinkableBillingAccounts",
      );
      return null;
    });
    await app.open(`/orgs/${ACME}/settings?tab=billing`);
    const dialog = await openBillingLinkDialog(screen, browser);
    await expect(dialog.getByRole("radio").first()).toBeVisible();
    await app.screenshot("linkable-billing-accounts-first-page");

    const names = await browser.evaluate(() => {
      return Array.from(
        document.querySelectorAll('[role="dialog"] [role="radio"]'),
        (radio) => radio.closest("label")?.textContent?.trim() ?? null,
      );
    });
    expect(names).toHaveLength(200);
    expect(names).toEqual(
      Array.from(
        { length: 200 },
        (_, i) => `Billing fixture ${String(i + 1).padStart(3, "0")} · Owner`,
      ),
    );
  });

  test("unlinks after a confirmation and links again", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/settings?tab=billing`);

    await expect(screen.getByRole("region", "Billing")).toContainText(
      "Acme Robotics billing",
    );
    await screen.getByRole("button", "Unlink billing account").tap();
    const confirm = screen.getByRole("alertdialog");
    await expect(
      confirm.getByRole("heading", "Unlink Acme Robotics billing?"),
    ).toBeVisible();
    await expect(confirm).toContainText("becomes blocked at once");
    await confirm.getByRole("button", "Unlink billing account").tap();
    await expect(confirm).toBeHidden();
    expect(
      await browser.evaluate(() =>
        JSON.parse(
          sessionStorage.getItem("ownsand-e2e-billing-unlink-requests") ?? "[]",
        ),
      ),
    ).toEqual([acmeBillingId]);
    const banner = screen.getByRole("region", "This organization is blocked");
    await expect(banner).toBeVisible();
    await expect(banner).toContainText(
      "creating sandboxes, snapshots, templates and enrollment tokens",
    );
    await expect(banner).toContainText(
      "enrolling a device even with an existing enrollment token",
    );

    await screen.getByRole("button", "Link a billing account").tap();
    const dialog = screen.getByRole("dialog", "Link a billing account");
    await expect(
      dialog.getByRole("radio", "Acme Robotics billing · Owner"),
    ).toBeFocused();
    await browser.keyboard.press("Space");
    await dialog.getByRole("button", "Link").tap();
    await expect(dialog).toBeHidden();
    await expect(
      screen.getByRole("region", "This organization is blocked"),
    ).toBeHidden();
  });

  for (const keepAccount of [true, false]) {
    test(`recovers from a terminal billing refresh with the chosen account ${keepAccount ? "present" : "removed"}`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/settings?tab=billing`);
      const dialog = await openBillingLinkDialog(screen, browser);
      const link = dialog.getByRole("button", "Link");
      const acme = dialog.getByRole("radio", "Acme Robotics billing · Owner");
      const lab = dialog.getByRole("radio", "Research lab credits · Admin");
      await acme.tap();
      await expect(acme).toHaveAttribute("aria-checked", "true");

      await browser.evaluate(failOnWindowFocus, {
        key: billingListErrorKey,
        code: Code.PermissionDenied,
      });
      await expect(dialog.getByRole("alert")).toContainText(
        "You do not have permission to do this.",
      );
      await expect(acme).toBeHidden();
      await expect(lab).toBeHidden();
      await expect(link).toHaveAttribute("disabled", "");
      await browser.evaluate(submitBillingForm);
      expect(await browser.evaluate(billingLinkRequests)).toEqual([]);
      await app.screenshot(
        `billing-terminal-refresh-${keepAccount ? "keep" : "remove"}`,
      );

      await browser.evaluate(
        ({ key, keepAccount }) => {
          sessionStorage.removeItem(key);
          if (!keepAccount) {
            sessionStorage.setItem(
              "ownsand-e2e-billing-list-remove-first",
              "true",
            );
          }
          return true;
        },
        { key: billingListErrorKey, keepAccount },
      );
      await dialog.getByRole("button", "Try again").tap();
      await expect(lab).toBeVisible();
      await expect(dialog.getByRole("alert")).toBeHidden();
      if (keepAccount) {
        await expect(acme).toHaveAttribute("aria-checked", "true");
      } else {
        await expect(acme).toBeHidden();
        await expect(lab).toHaveAttribute("aria-checked", "false");
        await browser.evaluate(submitBillingForm);
        await expect(
          dialog.getByText("Choose a billing account."),
        ).toBeVisible();
        expect(await browser.evaluate(billingLinkRequests)).toEqual([]);
      }
      await app.screenshot(
        `billing-refresh-recovered-${keepAccount ? "keep" : "remove"}`,
      );
      if (!keepAccount) await lab.tap();
      await link.tap();
      await expect(dialog).toBeHidden();
      expect(await browser.evaluate(billingLinkRequests)).toEqual([
        keepAccount ? acmeBillingId : labBillingId,
      ]);
    });
  }

  test("links the visible choice after a transient billing refresh error", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/settings?tab=billing`);
    const dialog = await openBillingLinkDialog(screen, browser);
    const acme = dialog.getByRole("radio", "Acme Robotics billing · Owner");
    await acme.tap();

    await browser.evaluate(failOnWindowFocus, {
      key: billingListErrorKey,
      code: Code.Internal,
    });
    await expect(dialog.getByRole("alert")).toContainText(
      "The last refresh failed",
    );
    await expect(acme).toHaveAttribute("aria-checked", "true");
    await app.screenshot("billing-transient-refresh");
    await dialog.getByRole("button", "Link").tap();
    await expect(dialog).toBeHidden();
    expect(await browser.evaluate(billingLinkRequests)).toEqual([
      acmeBillingId,
    ]);
  });
});

describe("agent version policy", () => {
  test("retranslates the pinned version error and keeps the draft", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/settings`);

    await screen.getByRole("radio", "Pin a version").tap();
    const draft = " ";
    await screen.getByRole("textbox", "Pinned version").fill(draft);
    await screen.getByRole("button", "Save policy").tap();
    // Scope the messages to the policy region and the toast to its region. The
    // announcer, a shared live region outside both, briefly repeats a message
    // and made an unscoped lookup ambiguous.
    const englishError = screen
      .getByRole("region", "Agent version policy")
      .getByText("Enter the agent version to pin, for example 1.4.2.");
    await expect(englishError).toBeVisible();
    await app.screenshot("pinned-version-error-en");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "한국어").tap();
    const input = screen.getByRole("textbox", "고정 버전");
    const koreanError = screen
      .getByRole("region", "에이전트 버전 정책")
      .getByText("고정할 에이전트 버전을 입력하세요(예: 1.4.2).");
    await expect(koreanError).toBeVisible();
    await expect(englishError).toBeHidden();
    await expect(input).toHaveValue(draft);
    await app.screenshot("pinned-version-error-ko");

    await input.fill("1.4.2");
    await expect(koreanError).toBeHidden();
    await screen.getByRole("button", "정책 저장").tap();
    // The UI SDK toast announces the message in a separate live region too, so
    // an unscoped text locator can match two nodes. Scope it to the toast
    // region, as the other settings tests do.
    await expect(
      screen
        .getByRole("region", "알림")
        .getByText("에이전트 버전 정책을 저장했습니다."),
    ).toBeVisible();
  });

  test("rejects invalid policy RPCs and lets Settings save each supported mode", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-agent-policy", "true");
      return null;
    });
    await app.open(`/orgs/${ACME}/settings`);

    const version = screen.getByRole("textbox", "Pinned version");
    const save = screen.getByRole("button", "Save policy");
    const saved = screen
      .getByRole("region", "Notifications")
      .getByText("The agent version policy is saved.");
    const readPolicy = () =>
      browser.evaluate(() => window.agentPolicyFixture.get());

    await screen.getByRole("radio", "Pin a version").tap();
    await version.fill("1.4.2");
    await save.tap();
    await expect(saved).toBeVisible();

    const pinnedPolicy = await readPolicy();
    expect(pinnedPolicy).toContain('"pinnedVersion":"1.4.2"');
    const invalidRequests: Parameters<
      Window["agentPolicyFixture"]["update"]
    >[0][] = [
      {},
      { mode: AgentVersionPolicyMode.UNSPECIFIED },
      { mode: 999 as AgentVersionPolicyMode },
      { mode: AgentVersionPolicyMode.FOLLOW_DEFAULT, pinnedVersion: "1.4.3" },
      { mode: AgentVersionPolicyMode.HOLD, pinnedVersion: " " },
    ];
    for (const input of invalidRequests) {
      const code = await browser.evaluate(
        (request) => window.agentPolicyFixture.update(request),
        input,
      );
      expect(code).toEqual(Code.InvalidArgument);
      expect(await readPolicy()).toEqual(pinnedPolicy);
    }
    await app.screenshot("agent-policy-pin-after-rejected-requests");

    const devices = screen.getByRole("link", "Devices", { exact: true });
    const settings = screen.getByRole("link", "Settings", { exact: true });
    for (const [label, mode] of [
      ["Hold updates", "HOLD"],
      ["Follow the default version", "FOLLOW_DEFAULT"],
    ]) {
      const option = screen.getByRole("radio", label);
      await option.tap();
      await save.tap();
      await expect
        .poll(readPolicy)
        .toContain(`"mode":"AGENT_VERSION_POLICY_MODE_${mode}"`);
      expect(await readPolicy()).not.toContain('"pinnedVersion"');
      await devices.tap();
      await settings.tap();
      await expect(option).toHaveAttribute("aria-checked", "true");
      await expect(version).toBeHidden();
    }
    await app.screenshot("agent-policy-follow-default-after-save");
  });

  test("preserves the saved pin when a new pin exceeds 64 UTF-8 bytes", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/settings`);

    const version = screen.getByRole("textbox", "Pinned version");
    const save = screen.getByRole("button", "Save policy");
    const notifications = screen.getByRole("region", "Notifications");
    const saved = notifications.getByText("The agent version policy is saved.");
    const acceptedVersion = "a" + "界".repeat(21);
    await screen.getByRole("radio", "Pin a version").tap();
    await version.fill(acceptedVersion);
    await save.tap();
    await expect(saved).toBeVisible();
    await expect(saved).toBeHidden(TOAST_EXPIRY);

    const oversizedVersion = "界".repeat(22);
    await version.fill(oversizedVersion);
    await save.tap();
    await expect(notifications).toContainText(
      "invalid pinned_version: a version is required for PIN",
    );
    await expect(version).toHaveValue(oversizedVersion);

    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await screen.getByRole("link", "Settings", { exact: true }).tap();
    await expect(version).toHaveValue(acceptedVersion);
  });

  test("keeps a rejected pin as a draft and lets the admin save a correction", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/settings`);

    const version = screen.getByRole("textbox", "Pinned version");
    const save = screen.getByRole("button", "Save policy");
    const notifications = screen.getByRole("region", "Notifications");
    const saved = notifications.getByText("The agent version policy is saved.");
    await screen.getByRole("radio", "Pin a version").tap();
    await version.fill("1.4.2");
    await save.tap();
    await expect(saved).toBeVisible();
    await expect(saved).toBeHidden(TOAST_EXPIRY);

    await version.fill("1. 4.2");
    await save.tap();
    await expect(notifications).toContainText(
      "invalid pinned_version: a version is required for PIN",
    );
    await expect(version).toHaveValue("1. 4.2");
    await expect(saved).toBeHidden();

    const devices = screen.getByRole("link", "Devices", { exact: true });
    const settings = screen.getByRole("link", "Settings", { exact: true });
    await devices.tap();
    await settings.tap();
    await expect(version).toHaveValue("1.4.2");

    await version.fill("1.4.3");
    await save.tap();
    await expect(saved).toBeVisible();
    await devices.tap();
    await settings.tap();
    await expect(version).toHaveValue("1.4.3");
  });

  test("leaves the saved version in place when the admin leaves an unsaved edit", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/settings`);

    const pin = screen.getByRole("radio", "Pin a version");
    const version = screen.getByRole("textbox", "Pinned version");
    await pin.tap();
    await version.tap();
    await browser.keyboard.type("1.4.2");
    await screen.getByRole("button", "Save policy").tap();
    await expect(screen.getByRole("region", "Notifications")).toContainText(
      "The agent version policy is saved.",
    );

    await screen.getByRole("radio", "Hold updates").tap();
    await expect(version).toBeHidden();
    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await screen.getByRole("link", "Settings", { exact: true }).tap();

    await expect(pin).toHaveAttribute("aria-checked", "true");
    await expect(version).toHaveValue("1.4.2");
  });
});

const heldInvitation = test.extend<{ holdInvitation(): Promise<void> }>({
  holdInvitation: async ({ app, browser, screen }, use) => {
    await use(async () => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-acceptance", "hold");
        return null;
      });
      await app.open(`/invitations/accept#secret=${ACME_INVITATION_SECRET}`);
      const accept = screen.getByRole("button", "Accept invitation");
      await accept.tap();
      await expect(accept).toHaveAttribute("data-pending", "");
      expect(
        await browser.evaluate(() =>
          sessionStorage.getItem("ownsand-e2e-acceptance"),
        ),
      ).toEqual("held");
    });
  },
});

describe("invitation acceptance while opening another link", () => {
  for (const eventFirst of [false, true]) {
    heldInvitation(
      eventFirst
        ? "accepts the newer link when hashchange ran before the earlier response"
        : "accepts the newer link when the earlier response arrives before hashchange",
      async ({ app, browser, screen, holdInvitation }) => {
        await holdInvitation();
        await browser.evaluate(
          ({ secret, deliverEvent }) => {
            window.history.replaceState(null, "", `#secret=${secret}`);
            if (deliverEvent)
              window.dispatchEvent(new HashChangeEvent("hashchange"));
            window.dispatchEvent(new Event("ownsand-e2e-release-acceptance"));
            return null;
          },
          { secret: INVITATION_SECRET, deliverEvent: eventFirst },
        );

        const accept = screen.getByRole("button", "Accept invitation");
        await expect(accept).toBeEnabled();
        if (!eventFirst) {
          expect(
            await browser.evaluate(
              (secret) =>
                window.location.pathname === "/invitations/accept" &&
                window.location.hash === `#secret=${secret}`,
              INVITATION_SECRET,
            ),
          ).toEqual(true);
          await app.screenshot("new-invitation-before-hashchange");
          await browser.evaluate(() => {
            window.dispatchEvent(new HashChangeEvent("hashchange"));
            return null;
          });
        }
        await expect(browser).toHaveURL("/invitations/accept");
        await accept.tap();
        await expect(browser).toHaveURL(`/orgs/${CONTOSO}/sandboxes`);
        await expect(
          screen.getByRole("heading", "Sandboxes", { level: 1 }),
        ).toBeVisible();
        await app.screenshot(
          eventFirst ? "new-invitation-event-first" : "new-invitation-accepted",
        );
      },
    );
  }

  heldInvitation(
    "redirects when the fragment still identifies the held invitation",
    async ({ app, browser, screen, holdInvitation }) => {
      await holdInvitation();
      await browser.evaluate((secret) => {
        window.history.replaceState(null, "", `#secret=%20${secret}%20`);
        window.dispatchEvent(new Event("ownsand-e2e-release-acceptance"));
        return null;
      }, ACME_INVITATION_SECRET);

      await expect(browser).toHaveURL(`/orgs/${ACME}/sandboxes`);
      await expect(
        screen.getByRole("heading", "Sandboxes", { level: 1 }),
      ).toBeVisible();
      await app.screenshot("current-invitation-accepted");
    },
  );
});

describe("invitations", () => {
  test("hides the seeded pending invitation from Members at expiry", async ({
    app,
    screen,
    browser,
  }) => {
    const start = Date.UTC(2026, 0, 1, 12);
    const expiry = start + 6 * 24 * 60 * 60 * 1000;
    await browser.addInitScript((ms) => {
      Date.now = () => ms;
    }, start);
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/members`);

    const invitations = screen.getByRole("region", "Invitations");
    const revoke = invitations.getByRole("button", /^Revoke/);
    await expect(revoke).toBeVisible();
    await app.screenshot("invitation-before-expiry");

    await screen.getByRole("link", "Devices", { exact: true }).tap();
    await browser.evaluate((ms) => {
      Date.now = () => ms;
      return null;
    }, expiry);
    await screen.getByRole("link", "Members", { exact: true }).tap();

    await expect(invitations.getByText("No pending invitations")).toBeVisible();
    await expect(revoke).toBeHidden();
    await app.screenshot("invitation-at-expiry");
  });

  test("rejects a confirmation submitted when the invitation expires", async ({
    app,
    screen,
    browser,
  }) => {
    const start = Date.UTC(2026, 0, 1, 12);
    const expiry = start + 6 * 24 * 60 * 60 * 1000;
    await browser.addInitScript((ms) => {
      Date.now = () => ms;
    }, start);
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/members`);

    const invitations = screen.getByRole("region", "Invitations");
    await invitations.getByRole("button", /^Revoke/).tap();
    const confirmation = screen.getByRole("alertdialog");
    await expect(confirmation).toBeVisible();
    await browser.evaluate((ms) => {
      Date.now = () => ms;
      return null;
    }, expiry);
    await confirmation.getByRole("button", "Revoke invitation").tap();

    await expect(
      confirmation.getByText("only a pending invitation can be revoked", {
        exact: false,
      }),
    ).toBeVisible();
    await expect(screen.getByText("The invitation is revoked.")).toHaveCount(0);
    await app.screenshot("invitation-revocation-at-expiry");
  });

  test("accepts an invitation link through sign-in and removes the secret from the address", async ({
    app,
    screen,
    browser,
  }) => {
    await browser.addInitScript((ms) => {
      Date.now = () => ms;
    }, MEMBERSHIP_TEST_TIME);
    await app.open(`/invitations/accept#secret=${INVITATION_SECRET}`);
    await expect(browser).toHaveURL("/invitations/accept");

    await screen.getByRole("button", "Sign in to accept").tap();
    await screen.getByRole("button", "Accept invitation").tap();

    await expect(browser).toHaveURL(`/orgs/${CONTOSO}/sandboxes`);
    await expect(screen.getByRole("navigation", "Organization")).toContainText(
      "Contoso Research",
    );
    await screen.getByRole("link", "Members", { exact: true }).tap();
    for (const time of [MEMBERSHIP_TEST_TIME, SEED_MEMBERSHIP_TIME]) {
      await expect(
        screen.getByText(await joinedLabel(browser, time), { exact: true }),
      ).toBeVisible();
    }
  });

  for (const response of ["missing-organization", "empty-id"]) {
    test(`offers Organizations after accepting an invitation with ${response}`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open(`/invitations/accept#secret=${INVITATION_SECRET}`);
      await screen.getByRole("button", "Sign in to accept").tap();
      await browser.evaluate((mode) => {
        sessionStorage.setItem("ownsand-e2e-accept-response", mode);
        return null;
      }, response);
      expect(
        await browser.evaluate(() =>
          sessionStorage.getItem("ownsand.pending-invitation"),
        ),
      ).toEqual(INVITATION_SECRET);

      const accept = screen.getByRole("button", "Accept invitation");
      await accept.tap();

      await expect(
        screen.getByText("You may have joined the organization."),
      ).toBeVisible();
      await expect(accept).toBeHidden();
      await expect(browser).toHaveURL("/invitations/accept");
      expect(
        await browser.evaluate(() =>
          sessionStorage.getItem("ownsand.pending-invitation"),
        ),
      ).toBeNull();
      await app.screenshot(`invitation-recovery-${response}`);

      await screen.getByRole("link", "Go to your organizations").tap();
      await expect(browser).toHaveURL("/");
      await expect(screen.getByRole("link", /Contoso Research/)).toBeVisible();
      expect(
        await browser.evaluate(() =>
          sessionStorage.getItem("ownsand-e2e-accept-count"),
        ),
      ).toEqual("1");
    });
  }

  test("leaves a newer invitation available after an earlier incomplete success", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open(`/invitations/accept#secret=${INVITATION_SECRET}`);
    await screen.getByRole("button", "Sign in to accept").tap();
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-accept-response", "hold");
      return null;
    });
    const accept = screen.getByRole("button", "Accept invitation");
    await accept.tap();
    await expect(accept).toBeDisabled();
    expect(
      await browser.evaluate(() =>
        sessionStorage.getItem("ownsand-e2e-accept-held"),
      ),
    ).toEqual("true");

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, ACME_INVITATION_SECRET);
    await expect(accept).toBeEnabled();
    await browser.evaluate(async (secret) => {
      sessionStorage.setItem("ownsand.pending-invitation", secret);
      window.dispatchEvent(new Event("ownsand-e2e-release-accept"));
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
      return null;
    }, ACME_INVITATION_SECRET);

    await expect(accept).toBeEnabled();
    await expect(
      screen.getByText("You may have joined the organization."),
    ).toBeHidden();
    expect(
      await browser.evaluate(() =>
        sessionStorage.getItem("ownsand.pending-invitation"),
      ),
    ).toEqual(ACME_INVITATION_SECRET);
    await app.screenshot("invitation-newer-after-incomplete-success");
    await accept.tap();
    await expect(screen.getByText("you are already a member")).toBeVisible();
  });

  test("accepts a different link opened on the same page after an invitation error", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open(`/invitations/accept#secret=${ACME_INVITATION_SECRET}`);
    await screen.getByRole("button", "Sign in to accept").tap();
    await screen.getByRole("button", "Accept invitation").tap();

    await expect(screen.getByText("you are already a member")).toBeVisible();
    await expect(screen.getByRole("button", "Accept invitation")).toBeVisible();
    await expect(browser).toHaveURL("/invitations/accept");

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return true;
    }, INVITATION_SECRET);
    await expect(screen.getByText("you are already a member")).toBeHidden();
    await expect(browser).toHaveURL("/invitations/accept");
    await screen.getByRole("button", "Accept invitation").tap();

    await expect(browser).toHaveURL(`/orgs/${CONTOSO}/sandboxes`);
  });
});

// Layout metrics of the current page. `overflow` is true when the document
// scrolls horizontally. `clientWidth` (not `innerWidth`) is the comparison
// width: a classic vertical scrollbar takes space from it, so the document of
// a page that fits has `scrollWidth === clientWidth`, below `innerWidth`.
// `offscreen` lists the visible interactive controls that reach beyond the
// viewport, except controls inside a `.table-wrap` or the section list, which
// scroll inside themselves on purpose.
interface LayoutMetrics {
  scrollWidth: number;
  clientWidth: number;
  navListPresent: boolean;
  navListLinkCount: number;
  // Section links that the user can see: rendered with a non-empty box, and
  // neither `visibility: hidden` nor fully transparent.
  navListVisibleLinkCount: number;
  navListScrollWidth: number;
  navListClientWidth: number;
  navListLinksReachable: boolean;
  navColumnWidth: number;
  navListLinksInSeparateRows: boolean;
  offscreen: string[];
}

type LayoutBrowser = {
  evaluate<T extends import("e2e").JsonValue>(fn: () => T): Promise<T>;
};

async function measureLayout(browser: LayoutBrowser): Promise<LayoutMetrics> {
  return browser.evaluate(() => {
    const doc = document.documentElement;
    const nav = document.querySelector(".sidenav");
    const list = document.querySelector(".sidenav .dui-sidebar-groups");
    const links = list?.querySelectorAll("a[href]") ?? [];
    const offscreen: string[] = [];
    for (const el of Array.from(
      document.querySelectorAll("a, button, input, select, textarea"),
    )) {
      if (
        el.closest(".table-wrap") ||
        el.closest(".sidenav .dui-sidebar-groups")
      ) {
        continue;
      }
      const box = el.getBoundingClientRect();
      if (box.width === 0 || box.height === 0) continue;
      if (box.right > doc.clientWidth + 0.5 || box.left < -0.5) {
        offscreen.push(
          `${el.tagName.toLowerCase()} "${(el.textContent ?? "").trim().slice(0, 40)}" right=${Math.round(box.right)}`,
        );
      }
    }
    // Every section link must be reachable: either inside the viewport or
    // inside the scrollable list, so scrolling the list to its end shows it.
    let reachable = true;
    let visibleLinkCount = 0;
    let linksInSeparateRows = links.length >= 2;
    let previousLinkBottom = -Infinity;
    if (list) {
      const listBox = list.getBoundingClientRect();
      for (const a of links) {
        const box = a.getBoundingClientRect();
        if (
          box.width > 0 &&
          box.height > 0 &&
          a.checkVisibility({
            opacityProperty: true,
            visibilityProperty: true,
          })
        ) {
          visibleLinkCount += 1;
        }
        const start = box.left - listBox.left + list.scrollLeft;
        if (start < -0.5 || start + box.width > list.scrollWidth + 0.5) {
          reachable = false;
        }
        linksInSeparateRows &&=
          box.width > 0 &&
          box.height > 0 &&
          a.checkVisibility({
            opacityProperty: true,
            visibilityProperty: true,
          }) &&
          box.top >= previousLinkBottom - 0.5;
        previousLinkBottom = box.bottom;
      }
      if (listBox.left < -0.5 || listBox.right > doc.clientWidth + 0.5) {
        reachable = false;
      }
    }
    return {
      scrollWidth: doc.scrollWidth,
      clientWidth: doc.clientWidth,
      navListPresent: list !== null,
      navListLinkCount: links.length,
      navListVisibleLinkCount: visibleLinkCount,
      navListScrollWidth: list ? list.scrollWidth : 0,
      navListClientWidth: list ? list.clientWidth : 0,
      navListLinksReachable: reachable,
      navColumnWidth: nav ? Math.round(nav.getBoundingClientRect().width) : 0,
      navListLinksInSeparateRows: linksInSeparateRows,
      offscreen,
    };
  });
}

// Widths of the narrow layout (`max-width: 760px`).
const NARROW_WIDTHS = [320, 360, 390, 430, 600, 760];
interface PageUnderTest {
  path: string;
  // Heading of a section page, or button of a detail page.
  heading?: string;
  button?: string;
  // Expected content inside the list boundaries for this role.
  listContent?: (screen: Screen) => Locator[];
}

const ownerSnapshot = (screen: Screen) =>
  screen
    .getByRole("list", "Snapshots", { exact: true })
    .getByRole("button", "Export snapshot 0193a000…00b1", { exact: true });
const ownerTemplate = (screen: Screen) =>
  screen
    .getByRole("list", "Templates", { exact: true })
    .getByText("node-24-toolchain", { exact: true });
const OWNER_SNAPSHOTS_PAGE: PageUnderTest = {
  path: "snapshots",
  heading: "Snapshots",
  listContent: (screen) => [ownerSnapshot(screen)],
};
const OWNER_TEMPLATES_PAGE: PageUnderTest = {
  path: "snapshots?tab=templates",
  heading: "Snapshots",
  listContent: (screen) => [ownerTemplate(screen)],
};
const OWNER_PAGES: PageUnderTest[] = [
  {
    path: "sandboxes",
    heading: "Sandboxes",
    listContent: (screen) => [
      screen
        .getByRole("region", "Sandbox list")
        .getByRole("link", "0193a000…00a1", { exact: true }),
    ],
  },
  OWNER_SNAPSHOTS_PAGE,
  {
    path: "devices",
    heading: "Devices",
    listContent: (screen) => [
      screen
        .getByRole("region", "Device list")
        .getByRole("link", "build-box-1", { exact: true }),
    ],
  },
  {
    path: "members",
    heading: "Members",
    listContent: (screen) => [
      screen
        .getByRole("list", "Members", { exact: true })
        .getByText("Mina Kim (you)"),
      screen.getByRole("button", "Invite someone"),
    ],
  },
  {
    path: "enrollment-tokens",
    heading: "Enrollment tokens",
    listContent: (screen) => [
      screen
        .getByRole("list", "Enrollment tokens", { exact: true })
        .getByText("ose_91c2…", { exact: true }),
      screen.getByRole("button", "Create token"),
    ],
  },
  {
    path: "api-keys",
    heading: "API keys",
    listContent: (screen) => [
      screen
        .getByRole("list", "API keys", { exact: true })
        .getByText("ci-runner", { exact: true }),
      screen.getByRole("button", "Create API key"),
    ],
  },
  {
    path: "settings",
    heading: "Settings",
    listContent: (screen) => [
      screen
        .getByRole("region", "Agent version policy")
        .getByRole("radiogroup", "Update mode"),
    ],
  },
  {
    path: "settings?tab=billing",
    heading: "Settings",
    listContent: (screen) => [
      screen
        .getByRole("region", "Billing")
        .getByText("Acme Robotics billing", { exact: true }),
    ],
  },
  { path: "sandboxes/0193a000-0000-7000-8000-0000000000a1", button: "Pause" },
  { path: "sandboxes/0193a000-0000-7000-8000-0000000000a2", button: "Resume" },
  { path: `devices/${BUILD_BOX}`, button: "Remove device" },
];
const MEMBER_PAGES: PageUnderTest[] = [
  {
    path: "sandboxes",
    heading: "Sandboxes",
    listContent: (screen) => [
      screen.getByText("No sandboxes match", { exact: true }),
    ],
  },
  {
    path: "snapshots",
    heading: "Snapshots",
    listContent: (screen) => [
      screen.getByText("No snapshots", { exact: true }),
    ],
  },
  {
    path: "devices",
    heading: "Devices",
    listContent: (screen) => [
      screen.getByText("No devices yet", { exact: true }),
    ],
  },
  { path: "members", heading: "Members" },
  { path: "settings", heading: "Settings" },
];

async function expectLoaded(
  screen: Screen,
  page: PageUnderTest,
): Promise<void> {
  if (page.heading !== undefined) {
    await expect(
      screen.getByRole("heading", page.heading, { level: 1 }),
    ).toBeVisible();
  } else if (page.button !== undefined) {
    await expect(screen.getByRole("button", page.button)).toBeVisible();
  }
  for (const content of page.listContent?.(screen) ?? []) {
    await expect(content).toBeVisible();
  }
}

// The section links that the role of `pages` sees: one per unique section path.
const sectionCount = (pages: PageUnderTest[]): number =>
  new Set(
    pages
      .filter((page) => page.heading !== undefined)
      .map((page) => page.path.split("?")[0]),
  ).size;

async function expectNarrowLayout(
  browser: LayoutBrowser,
  screen: Screen,
  page: PageUnderTest,
  width: number,
  expectedLinkCount?: number,
): Promise<void> {
  await expectLoaded(screen, page);
  const m = await measureLayout(browser);
  const where = `${width}px ${page.path}`;
  expect(
    m.scrollWidth,
    `${where}: document scrolls sideways`,
  ).toBeLessThanOrEqual(m.clientWidth);
  expect(m.offscreen, `${where}: controls outside the viewport`).toEqual([]);
  expect(m.navListPresent, `${where}: section list exists`).toBe(true);
  expect(m.navListLinkCount, `${where}: section link count`).toBeGreaterThan(0);
  if (expectedLinkCount !== undefined) {
    expect(m.navListLinkCount, `${where}: section link count`).toBe(
      expectedLinkCount,
    );
  }
  expect(m.navListVisibleLinkCount, `${where}: visible section links`).toBe(
    m.navListLinkCount,
  );
  expect(m.navListLinksReachable, `${where}: section links`).toBe(true);
}

// Measures the organization list at the current viewport once its seeded row
// is visible. The heading renders before the list resolves, so waiting only for
// it would sample the width of the loading state.
async function expectOrganizationListFits(
  browser: LayoutBrowser,
  screen: Screen,
): Promise<void> {
  await expect(
    screen.getByRole("heading", "Organizations", { level: 1 }),
  ).toBeVisible();
  await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  const m = await measureLayout(browser);
  expect(
    m.scrollWidth,
    "organization list: document scrolls sideways",
  ).toBeLessThanOrEqual(m.clientWidth);
}

// What a wheel scroll over the section list did: the list moved, the Settings
// link (the last one, clipped before the scroll) now fits inside the list, and
// the document itself neither moved nor scrolls sideways.
interface SectionListScroll {
  listMoved: boolean;
  settingsFits: boolean;
  documentMoved: boolean;
  documentScrollsSideways: boolean;
}

function sectionListScrolled(scroll: SectionListScroll): boolean {
  return (
    scroll.listMoved &&
    scroll.settingsFits &&
    !scroll.documentMoved &&
    !scroll.documentScrollsSideways
  );
}

// Wheels over the section list at the current viewport and reports the result
// once the list reached Settings, or after `timeoutMs` when it never does.
async function wheelSectionListToSettings(
  browser: Browser,
  settingsPath: string,
  timeoutMs: number,
): Promise<{
  clippedBefore: boolean;
  scroll: SectionListScroll;
}> {
  const measure = () =>
    browser.evaluate((path) => {
      const list = document.querySelector(".sidenav .dui-sidebar-groups");
      const settings = list?.querySelector(`a[href="${path}"]`);
      if (!list || !settings) return null;

      const doc = document.documentElement;
      const listBox = list.getBoundingClientRect();
      const settingsBox = settings.getBoundingClientRect();
      const left = listBox.left + list.clientLeft;
      const right = left + list.clientWidth;
      return {
        pointerX: left + list.clientWidth / 2,
        pointerY: listBox.top + list.clientTop + list.clientHeight / 2,
        listScrollWidth: list.scrollWidth,
        scrollLeft: list.scrollLeft,
        documentX: window.scrollX,
        documentScrollsSideways: doc.scrollWidth > doc.clientWidth,
        settingsClippedOnRight: settingsBox.right > right + 0.5,
        settingsFits:
          settingsBox.left >= left - 0.5 && settingsBox.right <= right + 0.5,
      };
    }, settingsPath);

  const before = await measure();
  if (!before)
    throw new Error("The section list must contain the Settings link");
  await browser.mouse.move(before.pointerX, before.pointerY);
  await browser.mouse.wheel(before.listScrollWidth, 0);

  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const after = await measure();
    if (!after) throw new Error("The section list lost the Settings link");
    const scroll: SectionListScroll = {
      listMoved: after.scrollLeft > before.scrollLeft,
      settingsFits: after.settingsFits,
      documentMoved: after.documentX !== before.documentX,
      documentScrollsSideways: after.documentScrollsSideways,
    };
    if (sectionListScrolled(scroll) || Date.now() >= deadline) {
      return { clippedBefore: before.settingsClippedOnRight, scroll };
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}

describe("narrow screens", () => {
  test("fits every organization page of an owner in 320 to 760 px", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    for (const width of NARROW_WIDTHS) {
      await browser.setViewport({ width, height: 844 });
      for (const page of OWNER_PAGES) {
        await app.open(`/orgs/${ACME}/${page.path}`);
        await expectNarrowLayout(
          browser,
          screen,
          page,
          width,
          sectionCount(OWNER_PAGES),
        );
      }
    }
  });

  test("fits every organization page of a member in 320 to 760 px", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    for (const width of NARROW_WIDTHS) {
      await browser.setViewport({ width, height: 844 });
      for (const page of MEMBER_PAGES) {
        await app.open(`/orgs/${NORTHWIND}/${page.path}`);
        if (page.path === "members") {
          const roster = screen.getByRole("list", "Members");
          await expect(roster.getByText("Seo-yeon Lee")).toBeVisible();
          await expect(roster.getByText("Mina Kim (you)")).toBeVisible();
          await expect(
            screen.getByRole("button", "Leave organization"),
          ).toBeVisible();
        } else if (page.path === "settings") {
          const policy = screen.getByRole("region", "Agent version policy");
          const updateMode = policy.getByRole("radiogroup", "Update mode");
          await expect(updateMode).toBeVisible();
          await expect(updateMode).toBeDisabled();
        }
        await expectNarrowLayout(
          browser,
          screen,
          page,
          width,
          sectionCount(MEMBER_PAGES),
        );
      }
    }
  });

  test("counts a hidden section link as not visible at 320 px", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.setViewport({ width: 320, height: 844 });
    await app.open(`/orgs/${ACME}/sandboxes`);
    await expectLoaded(screen, OWNER_PAGES[0]);
    const before = await measureLayout(browser);
    expect(before.navListVisibleLinkCount).toBe(before.navListLinkCount);

    for (const style of ["visibility: hidden", "opacity: 0", "display: none"]) {
      // Hide a link other than the last (Settings) one, so a check of only
      // the end of the list would not notice it.
      await browser.evaluate((style) => {
        const link = document.querySelectorAll(
          ".sidenav .dui-sidebar-groups a[href]",
        )[1];
        if (link instanceof HTMLElement) link.style.cssText = style;
        return link !== undefined;
      }, style);
      const hidden = await measureLayout(browser);
      expect(hidden.navListLinkCount, style).toBe(before.navListLinkCount);
      expect(hidden.navListVisibleLinkCount, style).toBe(
        before.navListLinkCount - 1,
      );
      await browser.evaluate(() => {
        const link = document.querySelectorAll(
          ".sidenav .dui-sidebar-groups a[href]",
        )[1];
        if (link instanceof HTMLElement) link.removeAttribute("style");
        return link !== undefined;
      });
    }
  });

  for (const { method, loading, page } of [
    {
      method: "ListSnapshots",
      loading: "Loading snapshots",
      page: OWNER_SNAPSHOTS_PAGE,
    },
    {
      method: "ListTemplates",
      loading: "Loading templates",
      page: OWNER_TEMPLATES_PAGE,
    },
  ]) {
    test(`waits for initial ${method} before measuring Snapshots at 320 px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 320, height: 844 });
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      const key = `ownsand-e2e-hold-initial-${method}`;
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "hold");
        return null;
      }, key);
      await app.open(`/orgs/${ACME}/${page.path}`);

      let releasing = false;
      const measurement: LayoutBrowser = {
        evaluate(fn) {
          expect(releasing, `layout measured while ${method} was held`).toBe(
            true,
          );
          return browser.evaluate(fn);
        },
      };
      await Promise.all([
        expectNarrowLayout(measurement, screen, page, 320),
        (async () => {
          try {
            await expect(
              screen.getByRole("heading", "Snapshots", { level: 1 }),
            ).toBeVisible();
            await expect(screen.getByRole("status", loading)).toBeVisible();
            await expect
              .poll(() =>
                browser.evaluate((key) => sessionStorage.getItem(key), key),
              )
              .toBe("held");
            await app.screenshot(`narrow-${method}-held`);
          } finally {
            releasing = true;
            await browser.evaluate((key) => {
              window.dispatchEvent(new Event(`${key}-release`));
              return null;
            }, key);
          }
        })(),
      ]);
      await app.screenshot(`narrow-${method}-released`);
    });
  }

  for (const { width, orientation, key } of [
    { width: 320, orientation: "vertical", key: "ArrowDown" },
    { width: 1024, orientation: "horizontal", key: "ArrowRight" },
  ] as const) {
    test(`fits the German update modes at ${width} px and saves one by keyboard`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-agent-policy", "true");
        return null;
      });
      await app.open(`/orgs/${ACME}/settings`);
      await screen.getByRole("combobox", "Language").tap();
      await screen.getByRole("option", "Deutsch").tap();

      const group = screen.getByRole("radiogroup", "Update-Modus");
      await expect(group).toBeVisible();
      await expect(group).toHaveAttribute("aria-orientation", orientation);
      const labels = [
        "Standardversion übernehmen",
        "Version fixieren",
        "Updates aussetzen",
      ];
      for (const label of labels) {
        await expect(screen.getByRole("radio", label)).toBeVisible();
      }
      const fit = await browser.evaluate(() => {
        const doc = document.documentElement;
        const outside = Array.from(
          document.querySelectorAll('[role="radio"]'),
        ).filter((el) => {
          const box = el.getBoundingClientRect();
          return box.left < 0 || box.right > doc.clientWidth;
        }).length;
        return {
          outside,
          scrollWidth: doc.scrollWidth,
          clientWidth: doc.clientWidth,
        };
      });
      expect(fit.outside).toBe(0);
      expect(fit.scrollWidth).toBeLessThanOrEqual(fit.clientWidth);
      await browser.evaluate(() => {
        document
          .querySelector(".mode-control")
          ?.scrollIntoView({ block: "center" });
        return null;
      });
      await app.screenshot(`agent-policy-modes-german-${width}`);

      // Move from the checked first mode to the next one with the arrow key.
      await browser.evaluate(() => {
        (
          document.querySelector(
            '.mode-control [role="radio"][aria-checked="true"]',
          ) as HTMLElement | null
        )?.focus();
        return null;
      });
      await browser.keyboard.press(key);
      const pin = screen.getByRole("radio", "Version fixieren");
      await expect(pin).toHaveAttribute("aria-checked", "true");
      await screen.getByRole("textbox", "Festgelegte Version").fill("1.4.2");
      await screen.getByRole("button", "Richtlinie speichern").tap();
      await expect(
        screen.getByText(
          "Die Richtlinie für die Agent-Version wurde gespeichert.",
        ),
      ).toBeVisible();
      const policy = await browser.evaluate(() =>
        window.agentPolicyFixture.get(),
      );
      expect(policy).toContain('"mode":"AGENT_VERSION_POLICY_MODE_PIN"');
      expect(policy).toContain('"pinnedVersion":"1.4.2"');
    });
  }

  for (const width of [390, 320]) {
    test(`scrolls the section list inside itself at ${width} px`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.setViewport({ width, height: 844 });
      await app.open(`/orgs/${ACME}/members`);
      await expect(
        screen.getByRole("heading", "Members", { level: 1 }),
      ).toBeVisible();

      const m = await measureLayout(browser);
      expect(m.navListScrollWidth).toBeGreaterThan(m.navListClientWidth);
      expect(m.navListClientWidth).toBeLessThanOrEqual(m.clientWidth);

      const settingsPath = `/orgs/${ACME}/settings`;
      const result = await wheelSectionListToSettings(
        browser,
        settingsPath,
        5_000,
      );
      expect(result.clippedBefore, "Settings starts clipped").toBe(true);
      expect(result.scroll).toEqual({
        listMoved: true,
        settingsFits: true,
        documentMoved: false,
        documentScrollsSideways: false,
      });

      await screen
        .getByRole("navigation", "Organization")
        .getByRole("link", "Settings")
        .tap();
      await expect(browser).toHaveURL(settingsPath);
      await expect(
        screen.getByRole("heading", "Settings", { level: 1 }),
      ).toBeVisible();
    });
  }

  test("fails the section list scroll check when the list cannot scroll at 320 px", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.setViewport({ width: 320, height: 844 });
    await app.open(`/orgs/${ACME}/members`);
    await expect(
      screen.getByRole("heading", "Members", { level: 1 }),
    ).toBeVisible();

    // Control: a list that clips its overflow instead of scrolling it keeps
    // every link inside `scrollWidth`, so only a real wheel scroll can tell
    // the two apart. Remove this style from the page, not from the app.
    await browser.evaluate(() => {
      const style = document.createElement("style");
      style.dataset.control = "section-list-no-scroll";
      style.textContent =
        ".sidenav .dui-sidebar-groups { overflow: hidden !important; }";
      document.head.append(style);
      return true;
    });

    const result = await wheelSectionListToSettings(
      browser,
      `/orgs/${ACME}/settings`,
      1_000,
    );
    expect(result.clippedBefore, "Settings starts clipped").toBe(true);
    expect(sectionListScrolled(result.scroll)).toBe(false);
    expect(result.scroll.listMoved).toBe(false);
    expect(result.scroll.settingsFits).toBe(false);
  });

  test("keeps the side column and the vertical list from 761 px", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    for (const width of [761, 1024]) {
      await browser.setViewport({ width, height: 800 });
      await app.open(`/orgs/${ACME}/members`);
      await expect(
        screen.getByRole("heading", "Members", { level: 1 }),
      ).toBeVisible();
      const m = await measureLayout(browser);
      expect(m.scrollWidth).toBeLessThanOrEqual(m.clientWidth);
      expect(m.navColumnWidth).toBe(240);
      expect(m.navListScrollWidth).toBeLessThanOrEqual(m.navListClientWidth);
      expect(m.navListLinksInSeparateRows).toBe(true);
    }
  });

  test("fits the organization list at 320 px", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.setViewport({ width: 320, height: 640 });
    await expectOrganizationListFits(browser, screen);
  });

  test("waits for the initial ListOrganizations row before measuring at 320 px", async ({
    app,
    screen,
    browser,
  }) => {
    await browser.setViewport({ width: 320, height: 640 });
    await app.open("/");
    const key = "ownsand-e2e-hold-initial-ListOrganizations";
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "hold");
      return null;
    }, key);
    await screen.getByRole("button", "Sign in with Delino").tap();

    let releasing = false;
    const measurement: LayoutBrowser = {
      evaluate(fn) {
        expect(
          releasing,
          "layout measured while ListOrganizations was held",
        ).toBe(true);
        return browser.evaluate(fn);
      },
    };
    await Promise.all([
      expectOrganizationListFits(measurement, screen),
      (async () => {
        try {
          await expect(
            screen.getByRole("heading", "Organizations", { level: 1 }),
          ).toBeVisible();
          await expect
            .poll(() =>
              browser.evaluate((key) => sessionStorage.getItem(key), key),
            )
            .toBe("held");
          // The heading is up, but the seeded row is not: this is the state
          // in which a measurement that only waits for the heading is wrong.
          await expect(
            screen.getByRole("link", "Acme Robotics Owner"),
          ).toBeHidden();
        } finally {
          releasing = true;
          await browser.evaluate((key) => {
            window.dispatchEvent(new Event(`${key}-release`));
            return null;
          }, key);
        }
      })(),
    ]);
  });

  test("fits the invitation page at 320 px", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await browser.setViewport({ width: 320, height: 640 });
    await app.open(`/invitations/accept#secret=${INVITATION_SECRET}`);
    await expect(screen.getByRole("button", "Sign in to accept")).toBeVisible();
    const m = await measureLayout(browser);
    expect(m.scrollWidth).toBeLessThanOrEqual(m.clientWidth);
  });
});

describe("organization switcher popup width", () => {
  for (const width of [390, 240]) {
    test(`fits a ${width}px trigger within the popup width limit`, async ({
      app,
      screen,
      browser,
    }) => {
      const viewportWidth = 390;
      const popupWidthLimit = viewportWidth - 16;
      await browser.setViewport({ width: viewportWidth, height: 844 });
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/sandboxes`);

      const trigger = screen.getByRole("combobox", "Organization");
      await expect(trigger).toBeVisible();
      const triggerWidth = await browser.evaluate((width) => {
        const element = document.querySelector<HTMLElement>(
          '.org-switcher [role="combobox"]',
        );
        if (!element) throw new Error("Organization trigger is missing");
        element.style.width = `${width}px`;
        element.style.minWidth = `${width}px`;
        return element.offsetWidth;
      }, width);
      expect(triggerWidth).toBe(width);

      await trigger.tap();
      await expect(screen.getByRole("listbox")).toBeVisible();
      await expect(screen.getByRole("option", "Northwind Labs")).toBeVisible();
      const popupWidth = await browser.evaluate(() => {
        const popup = document.querySelector<HTMLElement>(
          ".dui-select-content",
        );
        if (!popup) throw new Error("Organization popup is missing");
        // offsetWidth measures the border box during the opening animation.
        return popup.offsetWidth;
      });
      await app.screenshot(`organization-popup-trigger-${width}`);
      expect(popupWidth).toBeLessThanOrEqual(popupWidthLimit);
      expect(popupWidth).toBeGreaterThanOrEqual(
        Math.min(triggerWidth, popupWidthLimit),
      );
    });
  }
});

describe("template creation", () => {
  test("keeps the form open for a duplicate name and accepts a corrected name", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${ACME}/snapshots?tab=templates`);

    const rows = browser.locator('ul[aria-label="Templates"] li');
    const original = rows.filter({ hasText: "node-24-toolchain" });
    await expect(original).toBeVisible();
    await expect(rows).toHaveCount(1);
    await screen.getByRole("radio", /^Snapshots \(/).tap();
    await screen.getByRole("button", /^Make template from snapshot/).tap();
    const form = screen.getByRole("dialog", "Make a template");
    const name = form.getByLabel("Template name");
    const submit = form.getByRole("button", "Create template");

    await name.fill("node-24-toolchain");
    await submit.tap();
    await expect(
      form.getByText("a template with this name exists"),
    ).toBeVisible();
    await expect(name).toHaveValue("node-24-toolchain");

    await name.fill("review-template");
    await submit.tap();
    await expect(form).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("radio", /^Templates \(/).tap();
    await expect(rows.filter({ hasText: "review-template" })).toBeVisible();
    await expect(rows).toHaveCount(2);
    await expect(original).toHaveCount(1);
  });
});

// A name that is one 100-character word, the longest the console accepts. It
// has no space to break at, so it must wrap inside its container.
const LONG_NAME_PREFIX = "LONGNAME_";
const LONG_NAME = LONG_NAME_PREFIX + "a".repeat(100 - LONG_NAME_PREFIX.length);

describe("long names", () => {
  test("wraps the title of a dialog instead of widening the panel", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/snapshots`);
    // The row button is named by its row ("Make template from snapshot ..."),
    // so match the start of the name.
    await screen
      .getByRole("button", "Make template", { exact: false })
      .first()
      .tap();
    // The template name field takes the initial focus.
    await expect(screen.getByLabel("Template name")).toBeFocused();
    await browser.keyboard.type(LONG_NAME);
    await screen.getByRole("button", "Create template").tap();
    // Wait for the form dialog to finish closing, because it keeps the page
    // inert until then. The dialog leaves the accessibility tree at once, so
    // also wait for its backdrop to unmount.
    await expect(screen.getByRole("dialog", "Make a template")).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("radio", /^Templates \(/).tap();
    await expect(
      screen.getByText(LONG_NAME, { exact: false }).first(),
    ).toBeVisible();

    for (const width of [1280, 390]) {
      await browser.setViewport({ width, height: 800 });
      // The snapshot row contains the template rows, so it matches too. The
      // template row is the last match in document order.
      await screen
        .getByRole("listitem")
        .filter({ hasText: LONG_NAME })
        .last()
        .getByRole("button", "Delete template", { exact: false })
        .tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Delete the template ${LONG_NAME}?`,
      );
      await expect(dialog).toBeVisible();
      const m = await measureDialog(browser);
      expect(m.panelScrollWidth).toBeLessThanOrEqual(m.panelClientWidth);
      expect(m.titleScrollWidth).toBeLessThanOrEqual(m.titleClientWidth);
      // The title wraps onto several lines.
      expect(m.titleHeight).toBeGreaterThan(m.titleLineHeight * 2);
      await browser.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      // The backdrop of the closing dialog swallows a tap until its exit
      // ends, so the next width would not open its dialog.
      await waitForDialogExit(browser);
    }
  });

  test("keeps a short dialog title on one line", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.setViewport({ width: 390, height: 800 });
    // The snapshot dialog title now carries the snapshot short ID and wraps at
    // this width, so the device dialog stands for a short title.
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);
    await screen.getByRole("button", "Remove device").tap();
    await expect(
      screen.getByRole("alertdialog", "Remove build-box-1?"),
    ).toBeVisible();
    const m = await measureDialog(browser);
    expect(m.titleHeight).toBeLessThanOrEqual(m.titleLineHeight * 1.5);
  });

  test("keeps the organization list inside the viewport", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    for (const width of [390, 320]) {
      await app.open("/");
      await browser.setViewport({ width, height: 844 });
      await screen.getByRole("button", "Create organization").tap();
      await expect(screen.getByLabel("Organization name")).toBeFocused();
      await browser.keyboard.type(LONG_NAME);
      await screen.getByRole("button", "Create").tap();
      await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+\/sandboxes$/);

      await screen.getByRole("combobox", "Organization").tap();
      const listbox = screen.getByRole("listbox");
      await expect(listbox).toBeVisible();
      const m = await browser.evaluate(() => {
        const popup = document.querySelector(".dui-select-content");
        const box = popup?.getBoundingClientRect();
        return {
          left: box ? Math.round(box.left) : -1,
          right: box ? Math.round(box.right) : -1,
          viewportWidth: document.documentElement.clientWidth,
        };
      });
      expect(m.left).toBeGreaterThanOrEqual(0);
      expect(m.right).toBeLessThanOrEqual(m.viewportWidth);
      await expect(
        screen.getByRole("option", LONG_NAME, { exact: true }),
      ).toBeVisible();
      const { lines, textFits } = await measureOrganizationOption(
        browser,
        LONG_NAME,
      );
      expect(lines, `${width}px: the option name wraps`).toBeGreaterThan(1);
      expect(textFits, `${width}px: the full option name fits`).toBe(true);
      await app.screenshot(`organization-popup-long-option-${width}`);
      await browser.keyboard.press("Escape");
      await expect(listbox).toBeHidden();
    }
  });
});

function measureOrganizationOption(browser: Browser, name: string) {
  return browser.evaluate((name) => {
    const popup = document.querySelector<HTMLElement>(".dui-select-content");
    const label = Array.from(
      popup?.querySelectorAll<HTMLElement>(".dui-select-option > span") ?? [],
    ).find((element) => element.textContent === name);
    if (!popup || !label) return { lines: 0, textFits: false };

    label.closest('[role="option"]')?.scrollIntoView({
      block: "nearest",
      inline: "nearest",
      behavior: "instant",
    });
    const range = document.createRange();
    range.selectNodeContents(label);
    const rects = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    const lines = new Set(rects.map((rect) => Math.round(rect.top))).size;

    // Range rectangles include text beyond an overflow clip.
    for (
      let element: HTMLElement | null = label;
      element;
      element = element.parentElement
    ) {
      const { overflowX, overflowY } = getComputedStyle(element);
      const clipX = element === popup || overflowX !== "visible";
      const clipY = element === popup || overflowY !== "visible";
      if (clipX || clipY) {
        const box = element.getBoundingClientRect();
        const left = box.left + element.clientLeft;
        const top = box.top + element.clientTop;
        const right = left + element.clientWidth;
        const bottom = top + element.clientHeight;
        // Client dimensions round to integer CSS pixels.
        const tolerance = 1;
        const fits = rects.every(
          (rect) =>
            (!clipX ||
              (rect.left >= left - tolerance &&
                rect.right <= right + tolerance)) &&
            (!clipY ||
              (rect.top >= top - tolerance &&
                rect.bottom <= bottom + tolerance)),
        );
        if (!fits) return { lines, textFits: false };
      }
      if (element === popup) break;
    }
    return { lines, textFits: rects.length > 0 };
  }, name);
}

interface DialogMetrics {
  panelScrollWidth: number;
  panelClientWidth: number;
  titleScrollWidth: number;
  titleClientWidth: number;
  titleHeight: number;
  titleLineHeight: number;
}

async function measureDialog(browser: {
  evaluate<T extends import("e2e").JsonValue>(fn: () => T): Promise<T>;
}): Promise<DialogMetrics> {
  return browser.evaluate(() => {
    const panelSelector = ".dui-dialog-content[data-open]";
    const panel = document.querySelector(panelSelector);
    if (!panel) {
      throw new Error(`Open dialog panel not found: ${panelSelector}`);
    }
    const titleSelector = ".dui-dialog-title";
    const title = panel.querySelector(titleSelector);
    if (!title) {
      throw new Error(
        `Dialog title not found inside the open panel: ${titleSelector}`,
      );
    }
    const style = getComputedStyle(title);
    return {
      panelScrollWidth: panel.scrollWidth,
      panelClientWidth: panel.clientWidth,
      titleScrollWidth: title.scrollWidth,
      titleClientWidth: title.clientWidth,
      titleHeight: title.getBoundingClientRect().height,
      titleLineHeight:
        parseFloat(style.lineHeight) || parseFloat(style.fontSize) * 1.2,
    };
  });
}

describe("design", () => {
  test(
    "keeps one primary action on the sandbox list",
    { tags: ["agent"] },
    async ({ app, screen, agent }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/sandboxes`);
      await expect(
        screen.getByRole("heading", "Sandboxes", { level: 1 }),
      ).toBeVisible();

      await expect(screen.getByRole("button", "Create sandbox")).toBeVisible();

      // Prominence is visual: the semantic tree has no button styles, so a
      // judge that reads the tree cannot decide it. Judge the screenshot
      // alone.
      await agent.assert(
        "the page has exactly one prominent primary button, named Create sandbox",
        { vision: "only" },
      );
    },
  );
});

describe("entry URL cleanup", () => {
  for (const slashes of [1, 2, 3]) {
    test(`preserves ${slashes} leading slashes`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript(() => {
        performance.mark("entry-history", {
          detail: { url: location.href, length: history.length },
        });
      });
      const expectAddress = async (url: string, initialUrl: string) => {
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
      };

      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("link", /Acme Robotics/)).toBeVisible();

      const invitation = `${app.baseUrl}${"/".repeat(slashes)}invitations/accept?source=fixture`;
      const initialUrl = `${invitation}#secret=osi_fixture_invalid`;
      await app.open(initialUrl);
      const accept = screen.getByRole("button", "Accept invitation");
      await expect(accept).toBeVisible();
      await expectAddress(invitation, initialUrl);
      await accept.tap();
      const error = screen.getByText(
        "It was not found, or you no longer have access to it.",
      );
      await expect(error).toBeVisible();
      await app.screenshot("ownsand-before-replacement");
      await browser.evaluate(() => {
        location.replace("#secret=osi_mock_contoso_invitation");
        return null;
      });
      await expect(error).toBeHidden();
      await expectAddress(invitation, initialUrl);
      await app.screenshot("ownsand-after-replacement");
      await accept.tap();
      await expect(
        screen.getByRole("navigation", "Organization"),
      ).toContainText("Contoso Research");
    });
  }
});

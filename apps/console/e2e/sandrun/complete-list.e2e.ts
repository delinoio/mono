// SPDX-License-Identifier: Apache-2.0
import { mountModule } from "../mock/module.ts";
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect, type TestFixtures } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-sandrun/src/mock/mock-api.ts";
import { COMPLETE_LIST_FIXTURE } from "../../../../packages/console-sandrun/e2e/complete-list-fixture.ts";

type Fixtures = WebFixtures & Pick<TestFixtures, "screen">;

async function openWithPagedLists(
  { app, browser, screen }: Fixtures,
  path: string,
  mode: "repeat-organization" | "paged" = "paged",
) {
  const directory = path === "/" || path.endsWith("/members");
  if (directory) await mountModule(browser, "sandrun");
  await app.open("/");
  if (directory) await screen.getByRole("button", "Sign in with Delino").tap();
  await browser.evaluate(
    ([key, value]) => {
      sessionStorage.setItem(key, value);
      return null;
    },
    [COMPLETE_LIST_FIXTURE, mode],
  );
  await app.open(path);
}

describe("complete lists", () => {
  test("offers a retry after the organization list repeats a token", async ({
    app,
    browser,
    screen,
  }) => {
    await openWithPagedLists(
      { app, browser, screen },
      "/",
      "repeat-organization",
    );

    const retry = screen.getByRole("alert").getByRole("button", "Try again");
    await expect(retry).toBeVisible();
    expect(
      await browser.evaluate(() => {
        const { organizationTokens } = window.sandrunCompleteList!;
        return organizationTokens.slice(organizationTokens.lastIndexOf(""));
      }),
    ).toEqual(["", MOCK_IDS.northwind]);
    await app.screenshot("complete-list-repeated-token");

    await retry.tap();
    const organizations = screen.getByRole("list", "Your organizations");
    await expect(organizations.getByRole("listitem")).toHaveCount(3);
    await expect(organizations.getByRole("link", "Globex Admin")).toBeVisible();
    await app.screenshot("complete-list-organizations");
  });

  test("aborts a held runner profile continuation when leaving the page", async ({
    app,
    browser,
    screen,
  }) => {
    await openWithPagedLists(
      { app, browser, screen },
      "/orgs/acme/sandrun/profiles",
    );

    const tokens = () =>
      browser.evaluate(() => window.sandrunCompleteList!.profileTokens);
    await expect
      .poll(async () => (await tokens()).slice(-2))
      .toEqual(["", MOCK_IDS.linuxProfile]);
    const heldRequests = await tokens();
    await screen.getByRole("link", "API keys").tap();
    await expect
      .poll(() =>
        browser.evaluate(
          () => window.sandrunCompleteList!.profileContinuationAborted,
        ),
      )
      .toBe(true);
    expect(await tokens()).toEqual(heldRequests);

    await screen.getByRole("link", "Runner profiles").tap();
    const profiles = screen.getByRole("list", "Runner profiles");
    await expect(
      profiles.getByText("linux-build · GitHub job · Linux"),
    ).toBeVisible();
    const restarted = (await tokens()).slice(heldRequests.length);
    const latestStart = restarted.lastIndexOf("");
    expect(restarted.slice(latestStart, latestStart + 2)).toEqual([
      "",
      MOCK_IDS.linuxProfile,
    ]);
    await app.screenshot("complete-list-runner-profiles");
  });

  test("shows pending invitations from both pages in server order", async ({
    app,
    browser,
    screen,
  }) => {
    await openWithPagedLists(
      { app, browser, screen },
      `/orgs/${MOCK_IDS.acme}/members`,
    );

    const invitations = screen.getByRole("list", "Pending invitations");
    await expect(invitations.getByRole("listitem")).toHaveCount(2);
    expect(
      await browser.evaluate(() =>
        Array.from(
          document.querySelectorAll('[aria-label="Pending invitations"] code'),
          (code) => code.textContent,
        ),
      ),
    ).toEqual(["first-page…", "second-page…"]);
    await app.screenshot("complete-list-invitations");
  });
});

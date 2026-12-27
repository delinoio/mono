// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const ACME = "0193a000-0000-7000-8000-000000000001";

describe("sandbox state filter", () => {
  test("restores the search and state filters on Back", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/sandboxes`);
    const search = screen.getByRole("searchbox", "Search sandboxes");
    const state = screen.getByRole("combobox", "State");
    const rows = screen.getByRole("row");
    await expect(screen.getByText("Paused")).toBeVisible();
    await search.fill("team");
    await state.tap();
    await screen.getByRole("option", "Running").tap();
    // The header row and the one running sandbox.
    await expect(rows).toHaveCount(2);
    await app.screenshot("filters-before-leaving");

    await screen.getByRole("link", "Devices").tap();
    await expect(screen.getByRole("heading", "Devices")).toBeVisible();
    await browser.evaluate(() => {
      history.back();
      return null;
    });

    await expect(search).toHaveValue("team");
    await expect(state).toContainText("Running");
    await expect(rows).toHaveCount(2);
    await app.screenshot("filters-restored");
  });

  test("says that a search is partial until every page loads", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-paged-list", "ListSandboxes");
      return null;
    });
    await app.open(`/orgs/${ACME}/sandboxes`);
    const search = screen.getByRole("searchbox", "Search sandboxes");
    const more = screen.getByRole("button", "Show more");
    const partial = screen.getByText(
      "The search is partial. It covers only the sandboxes loaded so far.",
    );
    const noMatch = screen.getByText("No sandboxes match");
    await expect(more).toBeVisible();

    // Only the second page holds the sandbox of the agents team.
    await search.fill("agents");
    await expect(partial).toBeVisible();
    await expect(
      screen.getByText("No match in the loaded sandboxes"),
    ).toBeVisible();
    await expect(noMatch).toHaveCount(0);
    await app.screenshot("search-partial");

    await more.tap();
    await expect(screen.getByText("team=agents")).toBeVisible();
    await expect(partial).toHaveCount(0);
    await app.screenshot("search-match-loaded");

    await search.fill("no-such-sandbox");
    await expect(noMatch).toBeVisible();
    await expect(partial).toHaveCount(0);
    await app.screenshot("search-no-match");
  });

  test("reflects the selected state in Show ended sandboxes", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/sandboxes`);
    const ended = screen.getByRole("checkbox", "Show ended sandboxes");
    await expect(screen.getByText("Paused")).toBeVisible();
    await expect(ended).not.toBeChecked();

    await ended.tap();
    await expect(ended).toBeChecked();

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "Deleted").tap();
    await expect(ended).toBeChecked();
    await expect(ended).toBeDisabled();
    await app.screenshot("state-filter-deleted");

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "Paused").tap();
    await expect(ended).not.toBeChecked();
    await expect(ended).toBeDisabled();

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "All states").tap();
    await expect(ended).toBeEnabled();
    await expect(ended).toBeChecked();
  });
});

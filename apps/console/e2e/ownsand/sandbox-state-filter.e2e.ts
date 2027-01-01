// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect, type Screen } from "e2e";
import { waitForCompactTopBar } from "../compact-top-bar.ts";

const stateFilterCases = [
  {
    language: "English",
    field: "State",
    emptyTitle: "No sandboxes match",
    states: [
      { label: "Creating", hasRow: false },
      { label: "Running", hasRow: true },
      { label: "Deleting", hasRow: false },
    ],
  },
  {
    language: "French",
    field: "État",
    emptyTitle: "Aucun bac à sable ne correspond aux filtres",
    states: [
      { label: "En cours de création", hasRow: false },
      { label: "En cours d’exécution", hasRow: true },
      { label: "En cours de suppression", hasRow: false },
    ],
  },
] as const;

type StateFilterCase = (typeof stateFilterCases)[number];

/** Chooses one state in the State filter and blurs the closed picker. */
async function chooseState(
  browser: Browser,
  screen: Screen,
  field: string,
  option: string,
) {
  const picker = screen.getByRole("combobox", field);
  await picker.tap();
  const listbox = screen.getByRole("listbox");
  await expect(listbox).toBeVisible();
  await listbox.getByRole("option", option, { exact: true }).tap();
  await expect(listbox).toHaveCount(0);
  await browser.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) {
      document.activeElement.blur();
    }
    return true;
  });
  return picker;
}

/** Measures whether the closed State filter cuts its selected label. */
function measureStateFilter(browser: Browser, fieldLabel: string) {
  return browser.evaluate((label) => {
    const field = Array.from(
      document.querySelectorAll(".filters > .dui-text-field"),
    ).find(
      (candidate) =>
        candidate.querySelector(".dui-text-field-label")?.textContent === label,
    );
    if (!field) throw new Error(`The ${label} filter is missing`);
    const trigger = field.querySelector<HTMLElement>(".dui-select");
    const value = trigger?.querySelector<HTMLElement>(".dui-select-value");
    if (!trigger || !value) {
      throw new Error(`The ${label} filter trigger or value is missing`);
    }
    const range = document.createRange();
    range.selectNodeContents(value);
    return {
      text: value.textContent,
      triggerWidth: trigger.getBoundingClientRect().width,
      valueClientWidth: value.clientWidth,
      valueScrollWidth: value.scrollWidth,
      valueTextWidth: range.getBoundingClientRect().width,
      documentScrollsSideways:
        document.documentElement.scrollWidth >
        document.documentElement.clientWidth,
    };
  }, fieldLabel);
}

/**
 * Selects each state and checks that its closed option is not clipped, so the
 * three selections stay distinguishable.
 */
async function expectStateLabelsFit(
  browser: Browser,
  screen: Screen,
  { field, states, emptyTitle }: Omit<StateFilterCase, "language">,
) {
  for (const { label, hasRow } of states) {
    await chooseState(browser, screen, field, label);
    await expect(screen.getByRole("combobox", field)).toContainText(label);
    if (hasRow) {
      await expect(screen.getByRole("row")).toHaveCount(2);
    } else {
      await expect(screen.getByText(emptyTitle, { exact: true })).toBeVisible();
    }
    const measured = await measureStateFilter(browser, field);
    expect(measured.text).toBe(label);
    expect(measured.valueScrollWidth).toBeLessThanOrEqual(
      measured.valueClientWidth,
    );
    expect(measured.valueTextWidth).toBeLessThanOrEqual(
      measured.valueClientWidth + 1,
    );
    expect(measured.documentScrollsSideways).toBe(false);
  }
}

describe("sandbox state filter", () => {
  test("restores the search and state filters on Back", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/ownsand/sandboxes");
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
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-paged-list", "ListSandboxes");
      return null;
    });
    await app.open("/orgs/acme/ownsand/sandboxes");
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
    await app.open("/orgs/acme/ownsand/sandboxes");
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

  test("keeps each French state selection distinguishable on narrow screens", async ({
    app,
    browser,
    screen,
  }) => {
    const [english, french] = stateFilterCases;
    await browser.setViewport({ width: 320, height: 800 });
    await app.open("/orgs/acme/ownsand/sandboxes");
    await expect(screen.getByText("Paused")).toBeVisible();
    await waitForCompactTopBar(browser);

    await expectStateLabelsFit(browser, screen, english);

    await screen.getByRole("button", "Account and language").tap();
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Français").click();
    const account = screen.getByRole("dialog", "Compte et langue");
    await expect(account).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(account).toBeHidden();
    await expect(screen.getByRole("combobox", "État")).toBeVisible();

    await expectStateLabelsFit(browser, screen, french);

    await browser.setViewport({ width: 1280, height: 800 });
    await expectStateLabelsFit(browser, screen, french);
  });
});

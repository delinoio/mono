// SPDX-License-Identifier: Apache-2.0
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { waitForCompactTopBar } from "../compact-top-bar.ts";
import { useModuleFixture } from "../mock/module.ts";
import { expect, type TestFixtures } from "e2e";
import de from "../../products/sandcrew/i18n/messages/de.json";
import en from "../../products/sandcrew/i18n/messages/en.json";
import ko from "../../products/sandcrew/i18n/messages/ko.json";
import { waitForDialogExit } from "../../products/sandcrew/e2e/dialog-exit.ts";

// Seed data comes from the sandcrew mock API.
const ACME = "0194c000-0000-7000-8000-000000000001";
const NORTHWIND = "0194c000-0000-7000-8000-000000000002";

const LINUX_PROFILE = "0194c100-0000-7000-8000-000000000001";
const MACOS_PROFILE = "0194c100-0000-7000-8000-000000000002";
const UNKNOWN_ORG = "0194c000-0000-7000-8000-0000000000ff";
const ACTIVE_SESSION = "0194c200-0000-7000-8000-000000000001";
const PAUSED_SESSION = "0194c200-0000-7000-8000-000000000002";
const PAUSED_EMPTY_SESSION = "0194c200-0000-7000-8000-00000000000f";
const ENDED_SESSION = "0194c200-0000-7000-8000-000000000003";
const OTHER_SESSION = "0194c200-0000-7000-8000-000000000005";
const OTHER_LONG_LABEL_SESSION = "0194c200-0000-7000-8000-000000000007";
const RUNNING_SESSION = "0194c200-0000-7000-8000-00000000000d";
const LONG_LABEL = "W".repeat(100);
const DELETED_SESSION = "0194c200-0000-7000-8000-0000000000ff";
// Matches the mock API's seeded 240-character single-line unknown update.
const UNKNOWN_UPDATE_JSON = `{"sessionUpdate":"usage_update","used":1200,"sampleId":9007199254740993,"limit":1e400,"note":"${"u".repeat(144)}"}`;

type Fixtures = Pick<TestFixtures & WebFixtures, "app" | "screen">;

/** Matches a session list link whose accessible name starts with its label. */
function sessionLinkName(label: string): RegExp {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/gu, "\\$&");
  return new RegExp(`^${escaped} ·`);
}

/**
 * Waits until every running CSS transition and animation has finished, so a
 * visibility check does not pass while a layer that was just closed is still
 * leaving the page.
 */
async function settleTransitions(browser: WebFixtures["browser"]) {
  await browser.evaluate(async () => {
    await Promise.all(
      document.getAnimations().map((animation) =>
        animation.finished.then(
          () => undefined,
          () => undefined,
        ),
      ),
    );
    return null;
  });
}

/** The shared Console restores the mock session on entry. */
async function openConsole({ app }: Fixtures, path: string) {
  await app.open(path);
}

async function openWithSingleRowPages(
  {
    app,
    browser,
  }: Pick<TestFixtures & WebFixtures, "app" | "browser" | "screen">,
  path: string,
) {
  await app.open("/");
  await browser.evaluate(() => {
    window.sessionStorage.setItem(
      "sandcrew.mock-single-row-list-pages",
      "true",
    );
    return null;
  });
  await app.open(path);
}

async function reconnectWithSessionRefreshFixture(
  browser: WebFixtures["browser"],
  fixture: "chat" | "list" | "quiet-list" | "cached-list",
) {
  await browser.evaluate(async (scenario) => {
    const frames = () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      );
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "hidden",
    });
    document.dispatchEvent(new Event("visibilitychange"));
    await frames();
    sessionStorage.setItem("sandcrew.mock-session-refresh", scenario);
    Reflect.deleteProperty(document, "visibilityState");
    document.dispatchEvent(new Event("visibilitychange"));
    return null;
  }, fixture);
}

/**
 * Waits until the console cancels the request that the mock holds, so a test
 * does not pass on the replacement request alone. The mock counts each
 * canceled held request under its kind in `window.sandcrewCanceledSnapshots`.
 */
async function waitForSnapshotCancellation(
  browser: WebFixtures["browser"],
  kind: "session" | "session-list",
) {
  const canceled = await browser.evaluate(
    (heldKind) =>
      new Promise<boolean>((resolve) => {
        const count = () =>
          (
            (Reflect.get(window, "sandcrewCanceledSnapshots") ?? {}) as Record<
              string,
              number | undefined
            >
          )[heldKind] ?? 0;
        if (count() > 0) {
          resolve(true);
          return;
        }
        const timeout = setTimeout(() => {
          window.removeEventListener(
            "sandcrew:session-snapshot-canceled",
            onCanceled,
          );
          resolve(false);
        }, 10_000);
        const onCanceled = () => {
          if (count() === 0) return;
          clearTimeout(timeout);
          window.removeEventListener(
            "sandcrew:session-snapshot-canceled",
            onCanceled,
          );
          resolve(true);
        };
        window.addEventListener(
          "sandcrew:session-snapshot-canceled",
          onCanceled,
        );
      }),
    kind,
  );
  expect(canceled).toBe(true);
}

async function releaseSessionSnapshot(browser: WebFixtures["browser"]) {
  await browser.evaluate(async () => {
    window.dispatchEvent(new Event("sandcrew:release-session-snapshot"));
    // Let the local transport and the query observer deliver the response.
    await new Promise<void>((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
    );
    return null;
  });
}

async function setChatActionFixture(
  browser: WebFixtures["browser"],
  fixture:
    | "hold-resume"
    | "hold-option-reply"
    | "hold-permission-denied"
    | "permission-expired"
    | "permission-without-session",
) {
  await browser.evaluate((value) => {
    sessionStorage.setItem("sandcrew.mock-chat-action", value);
    return null;
  }, fixture);
}

async function releaseChatAction(browser: WebFixtures["browser"]) {
  await browser.evaluate(async () => {
    window.dispatchEvent(new Event("sandcrew:release-chat-action"));
    await new Promise<void>((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
    );
    return null;
  });
}

function measureListTitle(text: string) {
  const title = Array.from(document.querySelectorAll(".list-title")).find(
    (element) => element.textContent === text,
  );
  const row = title?.closest(".list-row");
  if (!title || !row) throw new Error("Could not find the title in a list row");

  const range = document.createRange();
  range.selectNodeContents(title);
  const lines = Array.from(range.getClientRects());
  const titleBounds = title.getBoundingClientRect();
  const rowBounds = row.getBoundingClientRect();
  const accessories = Array.from(row.children).filter(
    (element) => !element.contains(title),
  );

  return {
    width: window.innerWidth,
    wraps: lines.length > 1,
    textFits: lines.every(
      (line) =>
        line.left >= titleBounds.left && line.right <= titleBounds.right,
    ),
    accessoriesFit: [...accessories, ...row.querySelectorAll("button")].every(
      (element) => {
        const bounds = element.getBoundingClientRect();
        return bounds.left >= rowBounds.left && bounds.right <= rowBounds.right;
      },
    ),
  };
}

async function expectSectionLinkFitsCard(
  browser: WebFixtures["browser"],
  linkName: string,
) {
  const layout = await browser.evaluate((name) => {
    const link = Array.from(document.querySelectorAll(".section-link")).find(
      (element) => element.textContent === name,
    );
    const card = link?.closest(".section");
    if (!link || !card) {
      throw new Error("Could not find the section link inside its card");
    }
    const range = document.createRange();
    range.selectNodeContents(link);
    const lines = Array.from(range.getClientRects());
    const linkBounds = link.getBoundingClientRect();
    const cardBounds = card.getBoundingClientRect();
    return {
      viewport: window.innerWidth,
      pageOverflow:
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
      cardFitsViewport:
        cardBounds.left >= -0.5 &&
        cardBounds.right <= document.documentElement.clientWidth + 0.5,
      linkFitsCard:
        linkBounds.left >= cardBounds.left - 0.5 &&
        linkBounds.right <= cardBounds.right - 0.5,
      textFitsLink: lines.every(
        (line) =>
          line.left >= linkBounds.left - 0.5 &&
          line.right <= linkBounds.right + 0.5,
      ),
    };
  }, linkName);
  expect(layout.viewport).toBe(320);
  expect(layout.pageOverflow).toBe(0);
  expect(layout.cardFitsViewport).toBe(true);
  expect(layout.linkFitsCard).toBe(true);
  expect(layout.textFitsLink).toBe(true);
}

async function expectAgentModelLabelFits(
  browser: WebFixtures["browser"],
  label: string,
  width: number,
) {
  const layout = await browser.evaluate((text) => {
    const field = Array.from(
      document.querySelectorAll(".form-card .field-row .dui-text-field"),
    ).find((element) =>
      Array.from(element.querySelectorAll(".dui-text-field-label")).some(
        (labelElement) => labelElement.textContent === text,
      ),
    );
    const labelElement = field?.querySelector(".dui-text-field-label");
    const card = field?.closest(".form-card");
    if (!field || !labelElement || !card) {
      throw new Error(
        "Could not find the agent model label inside the new-session form",
      );
    }
    const range = document.createRange();
    range.selectNodeContents(labelElement);
    const lines = Array.from(range.getClientRects());
    const labelBounds = labelElement.getBoundingClientRect();
    const fieldBounds = field.getBoundingClientRect();
    const cardBounds = card.getBoundingClientRect();
    return {
      viewport: window.innerWidth,
      lineCount: new Set(lines.map((line) => Math.round(line.top))).size,
      pageOverflow:
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
      cardFitsViewport:
        cardBounds.left >= -0.5 &&
        cardBounds.right <= document.documentElement.clientWidth + 0.5,
      labelFitsCard:
        labelBounds.left >= cardBounds.left - 0.5 &&
        labelBounds.right <= cardBounds.right - 0.5,
      labelFitsField:
        labelBounds.left >= fieldBounds.left - 0.5 &&
        labelBounds.right <= fieldBounds.right + 0.5,
      textFitsLabel: lines.every(
        (line) =>
          line.left >= labelBounds.left - 0.5 &&
          line.right <= labelBounds.right + 0.5,
      ),
    };
  }, label);
  expect(layout.viewport).toBe(width);
  expect(layout.pageOverflow).toBe(0);
  expect(layout.cardFitsViewport).toBe(true);
  expect(layout.labelFitsCard).toBe(true);
  expect(layout.labelFitsField).toBe(true);
  expect(layout.textFitsLabel).toBe(true);
  return layout;
}

async function expectCheckboxLabelWraps(
  browser: WebFixtures["browser"],
  label: string,
) {
  const layout = await browser.evaluate((text) => {
    const labelElement = Array.from(
      document.querySelectorAll(".checkbox-list .dui-checkbox-label"),
    ).find((element) => element.textContent === text);
    const list = labelElement?.closest(".checkbox-list");
    const item = labelElement?.closest(".dui-checkbox-item");
    if (!labelElement || !list || !item) {
      throw new Error("Could not find the checkbox label in a checkbox list");
    }
    const range = document.createRange();
    range.selectNodeContents(labelElement);
    const lines = Array.from(range.getClientRects());
    const labelBounds = labelElement.getBoundingClientRect();
    const itemBounds = item.getBoundingClientRect();
    const listBounds = list.getBoundingClientRect();
    return {
      lineCount: new Set(lines.map((line) => Math.round(line.top))).size,
      textFitsLabel: lines.every(
        (line) =>
          line.left >= labelBounds.left - 0.5 &&
          line.right <= labelBounds.right + 0.5,
      ),
      labelFitsItem:
        labelBounds.left >= itemBounds.left - 0.5 &&
        labelBounds.right <= itemBounds.right + 0.5,
      itemFitsList:
        itemBounds.left >= listBounds.left - 0.5 &&
        itemBounds.right <= listBounds.right + 0.5,
      listFitsViewport:
        listBounds.right <= document.documentElement.clientWidth + 0.5,
      pageOverflow:
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    };
  }, label);
  expect(layout.lineCount).toBeGreaterThan(1);
  expect(layout.textFitsLabel).toBe(true);
  expect(layout.labelFitsItem).toBe(true);
  expect(layout.itemFitsList).toBe(true);
  expect(layout.listFitsViewport).toBe(true);
  expect(layout.pageOverflow).toBe(0);
}

async function expectSelectedCredentialFileFits(
  browser: WebFixtures["browser"],
  filename: string,
  width: number,
) {
  const layout = await browser.evaluate(async (name) => {
    await document.fonts.ready;
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    const dialogElement = document.querySelector(".dui-dialog-content");
    const paragraph = Array.from(
      dialogElement?.querySelectorAll(".file-field .muted") ?? [],
    ).find((element) => element.textContent === `Selected: ${name}`);
    if (!dialogElement || !paragraph) {
      throw new Error(
        "Could not find the selected credential file name in the dialog",
      );
    }
    const range = document.createRange();
    range.selectNodeContents(paragraph);
    const lines = Array.from(range.getClientRects());
    const paragraphBounds = paragraph.getBoundingClientRect();
    const dialogBounds = dialogElement.getBoundingClientRect();
    return {
      viewportWidth: window.innerWidth,
      pageOverflow:
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
      dialogFitsViewport:
        dialogBounds.left >= -0.5 &&
        dialogBounds.right <= document.documentElement.clientWidth + 0.5,
      dialogOverflow: dialogElement.scrollWidth - dialogElement.clientWidth,
      paragraphFitsDialog:
        paragraphBounds.left >= dialogBounds.left - 0.5 &&
        paragraphBounds.right <= dialogBounds.right - 0.5,
      lineCount: new Set(lines.map((line) => Math.round(line.top))).size,
      textFitsParagraph: lines.every(
        (line) =>
          line.left >= paragraphBounds.left - 0.5 &&
          line.right <= paragraphBounds.right + 0.5,
      ),
    };
  }, filename);
  expect(layout.viewportWidth).toBe(width);
  expect(layout.pageOverflow).toBeLessThanOrEqual(0);
  expect(layout.dialogFitsViewport).toBe(true);
  expect(layout.dialogOverflow).toBeLessThanOrEqual(0);
  expect(layout.paragraphFitsDialog).toBe(true);
  expect(layout.textFitsParagraph).toBe(true);
  return layout;
}

async function expectWrappedChatTitle({
  browser,
  screen,
}: Pick<TestFixtures & WebFixtures, "browser" | "screen">) {
  await expect(
    screen.getByRole("heading", LONG_LABEL, { level: 1, exact: true }),
  ).toBeVisible();

  const layout = await browser.evaluate(() => {
    const heading = document.querySelector(".page-header h1");
    if (!heading) throw new Error("Chat title not found");
    const text = document.createRange();
    text.selectNodeContents(heading);
    const bounds = heading.getBoundingClientRect();
    const lines = Array.from(text.getClientRects());
    return {
      viewportWidth: window.innerWidth,
      // Overflow beyond the content viewport; a classic scrollbar narrows
      // `clientWidth` below `innerWidth`, so compare with `clientWidth`.
      pageOverflow:
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
      lineCount: lines.length,
      fitsHeading: lines.every(
        (line) => line.left >= bounds.left && line.right <= bounds.right,
      ),
    };
  });

  expect(layout.viewportWidth).toBe(320);
  expect(layout.pageOverflow).toBe(0);
  expect(layout.lineCount).toBeGreaterThan(1);
  expect(layout.fitsHeading).toBe(true);
}

async function signInToModule({ app, screen }: Fixtures, path: string) {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(
    screen.getByRole("heading", "Organizations", { level: 1 }),
  ).toBeVisible();
  if (path !== "/") await app.open(path);
}

describe("notification sign-in", () => {
  useModuleFixture("sandcrew");
  test("returns to the session transcript after sign-in", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/${ACME}/sessions/${ACTIVE_SESSION}`;
    await app.open(path);
    await screen.getByRole("button", "Sign in with Delino").tap();

    await expect(
      screen
        .getByRole("region", "Transcript")
        .getByText(/I cloned the repository/),
    ).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe(path);
    await app.screenshot("notification-session-after-sign-in");

    await app.open("/callback");
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/");
  });

  test("returns to the picker when the organization is inaccessible", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`/orgs/${UNKNOWN_ORG}/sessions/${ACTIVE_SESSION}`);
    await screen.getByRole("button", "Sign in with Delino").tap();

    await expect(
      screen.getByText(
        "You no longer have access to that organization. Select another one.",
      ),
    ).toBeVisible();
    await expect(screen.getByRole("region", "Transcript")).toHaveCount(0);
    expect(new URL(await browser.url()).pathname).toBe("/");
  });
});

describe("organization picker", () => {
  useModuleFixture("sandcrew");
  test("lists the SandRun organizations and links to the SandRun console", async ({
    app,
    browser,
    screen,
  }) => {
    await signInToModule({ app, screen }, "/");
    await openWithSingleRowPages({ app, browser, screen }, "/");

    await expect(screen.getByRole("link", /Acme Robotics/)).toBeVisible();
    await expect(screen.getByRole("link", /Northwind Labs/)).toBeVisible();
    // Globex is the third row, delivered by the second continuation page.
    await expect(screen.getByRole("link", /Globex/)).toBeVisible();
    await app.screenshot("paginated-organizations");
    const sandRunLink = screen.getByRole("link", "SandRun console", {
      exact: true,
    });
    await expect(sandRunLink).toBeVisible();
    await expect(sandRunLink).toHaveAttribute(
      "href",
      "https://console.delino.io/products/sandrun",
    );
    await expect(screen.getByRole("link", "Account settings")).toHaveAttribute(
      "href",
      "https://accounts.delino.io",
    );
  });

  test("keeps the route and the last-used organization when a continuation token repeats", async ({
    app,
    browser,
    screen,
  }) => {
    await signInToModule({ app, screen }, "/");
    await browser.evaluate((organizationId) => {
      window.localStorage.setItem(
        "sandcrew.selected-organization",
        organizationId,
      );
      window.sessionStorage.setItem(
        "sandcrew.mock-repeat-organizations-token",
        "true",
      );
      return null;
    }, ACME);

    await app.open(`/orgs/${ACME}/sessions`);

    await expect(
      screen.getByRole("button", "Try again", { exact: true }),
    ).toBeVisible();
    await expect(
      screen.getByText(
        "You no longer have access to that organization. Select another one.",
      ),
    ).toHaveCount(0);
    await expect(browser).toHaveURL(new RegExp(`/orgs/${ACME}/sessions$`));
    await expect(
      await browser.evaluate(() =>
        window.localStorage.getItem("sandcrew.selected-organization"),
      ),
    ).toEqual(ACME);
    await app.screenshot("organizations-repeated-continuation-token");
  });
});

describe("organization list recovery", () => {
  useModuleFixture("sandcrew");
  test("keeps cached content available and shows one retry after a refresh failure", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/${ACME}/sessions`;
    await signInToModule({ app, screen }, path);
    const list = screen.getByRole("list", "Sessions");
    await expect(list).toBeVisible();

    await browser.evaluate(async () => {
      sessionStorage.setItem(
        "sandcrew.mock-organizations-error",
        "unavailable",
      );
      // Expire the query's ten-second freshness window before refocusing.
      const now = Date.now;
      Date.now = () => now() + 11_000;
      try {
        window.dispatchEvent(new Event("visibilitychange"));
        await new Promise(requestAnimationFrame);
      } finally {
        Date.now = now;
      }
      return null;
    });

    const notice = screen.getByText(/The last refresh failed/);
    const retry = screen.getByRole("button", "Try again", { exact: true });
    await expect(notice).toHaveCount(1);
    await expect(screen.getByRole("main").getByRole("alert")).toBeVisible();
    await expect(retry).toHaveCount(1);
    await expect(screen.getByRole("combobox", "Organization")).toBeVisible();
    await expect(list).toBeVisible();
    await app.screenshot("organization-refresh-error");

    await browser.evaluate(() => {
      sessionStorage.removeItem("sandcrew.mock-organizations-error");
      return null;
    });
    await retry.tap();

    await expect(notice).toBeHidden();
    await expect(browser).toHaveURL(new RegExp(`${path}$`));
    await expect(list).toBeVisible();
    await app.screenshot("organization-refresh-recovered");
  });

  test("shows one sign-in action when the initial organization request is unauthenticated", async ({
    app,
    browser,
    screen,
  }) => {
    await signInToModule({ app, screen }, "/");
    await browser.evaluate(() => {
      sessionStorage.setItem(
        "sandcrew.mock-organizations-error",
        "unauthenticated",
      );
      return null;
    });
    await app.open(`/orgs/${ACME}/sessions`);

    await expect(
      screen.getByText("Your session ended. Sign in again. (unauthenticated)", {
        exact: true,
      }),
    ).toHaveCount(1);
    await expect(screen.getByRole("main").getByRole("alert")).toBeVisible();
    await expect(screen.getByRole("button", "Sign in with Delino")).toHaveCount(
      1,
    );
    await expect(screen.getByRole("button", "Try again")).toHaveCount(0);
    await expect(screen.getByRole("combobox", "Organization")).toBeHidden();
    await app.screenshot("organization-initial-unauthenticated");
  });
});

/** Reopens the watch without reloading the page or changing the list query. */
async function reopenSessionListWatch(
  browser: WebFixtures["browser"],
  error: "not_found" | "unavailable" | "permission_denied",
) {
  await browser.evaluate(async (code) => {
    sessionStorage.setItem("sandcrew.mock-watch-sessions-error", code);
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "hidden",
    });
    document.dispatchEvent(new Event("visibilitychange"));
    // Let React pause the old watch before marking the page visible again.
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    Reflect.deleteProperty(document, "visibilityState");
    document.dispatchEvent(new Event("visibilitychange"));
    return null;
  }, error);
}

describe("last-used organization after losing access", () => {
  useModuleFixture("sandcrew");
  for (const [savedOrganization, expectedSelection] of [
    [ACME, null],
    [NORTHWIND, NORTHWIND],
  ] as const) {
    test(`leaves after the reopened watch reports lost access and ${expectedSelection === null ? "clears the lost selection" : "keeps the other selection"}`, async ({
      app,
      browser,
      screen,
    }) => {
      await signInToModule({ app, screen }, `/orgs/${ACME}/sessions`);
      const list = screen.getByRole("list", "Sessions");
      await expect(list).toContainText("Fix the flaky upload test");
      await browser.evaluate((organizationId) => {
        localStorage.setItem("sandcrew.selected-organization", organizationId);
        return null;
      }, savedOrganization);

      await reopenSessionListWatch(browser, "not_found");

      await expect(
        screen.getByRole("heading", "Organizations", { level: 1 }),
      ).toBeVisible();
      await expect(
        screen.getByText(
          "You no longer have access to that organization. Select another one.",
        ),
      ).toBeVisible();
      expect(new URL(await browser.url()).pathname).toBe("/");
      await expect(list).toBeHidden();
      expect(
        await browser.evaluate(() =>
          localStorage.getItem("sandcrew.selected-organization"),
        ),
      ).toEqual(expectedSelection);
      await app.screenshot(
        expectedSelection === null
          ? "session-watch-lost-access"
          : "session-watch-kept-other-selection",
      );
    });
  }
});

describe("session list", () => {
  test("automatically reconnects after a retryable watch error", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const list = screen.getByRole("list", "Sessions");
    await expect(list).toContainText("Fix the flaky upload test");

    await reopenSessionListWatch(browser, "unavailable");

    const reconnecting = screen.getByText(en["sessions.reconnecting"]);
    await expect(reconnecting).toBeVisible();
    await expect(list).toBeVisible();
    await app.screenshot("session-watch-reconnecting");
    await browser.evaluate(() => {
      sessionStorage.removeItem("sandcrew.mock-watch-sessions-error");
      return null;
    });

    await expect(reconnecting).toBeHidden();
    await expect(browser).toHaveURL(
      new RegExp(`/orgs/acme/sandcrew/sessions$`),
    );
    await expect(list).toBeVisible();
  });

  test("keeps manual retry after a different terminal watch error", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const list = screen.getByRole("list", "Sessions");
    await expect(list).toContainText("Fix the flaky upload test");

    await reopenSessionListWatch(browser, "permission_denied");

    const notice = screen.getByText(/Live updates stopped/);
    const retry = screen.getByRole("button", "Try again", { exact: true });
    await expect(notice).toBeVisible();
    await expect(list).toBeVisible();
    await app.screenshot("session-watch-manual-retry");
    // The cached-list fixture changes the list on the server when a watch
    // opens, and the console shows that change only after the replacement
    // watch delivers its first response. The retry must reach a live watch.
    await browser.evaluate(() => {
      sessionStorage.removeItem("sandcrew.mock-watch-sessions-error");
      sessionStorage.setItem("sandcrew.mock-session-refresh", "cached-list");
      return null;
    });

    await retry.tap();
    await expect(notice).toBeHidden();
    await expect(browser).toHaveURL(
      new RegExp(`/orgs/acme/sandcrew/sessions$`),
    );
    await expect(list).toBeVisible();
    await expect(
      list.getByRole("link", sessionLinkName("Updated before registration")),
    ).toBeVisible();
    await expect(
      list.getByRole("link", sessionLinkName("Fix the flaky upload test")),
    ).toHaveCount(0);
  });

  test("shows the states and end reasons of my sessions", async ({
    app,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");

    const list = screen.getByRole("list", "Sessions");
    await expect(list).toContainText("Fix the flaky upload test");
    await expect(list).toContainText("Waiting for input");
    await expect(list).toContainText("Ended: The agent exited");
    await expect(list).toContainText("unless the session resumes");
    await expect(list).toContainText("Speed up the search index");
  });

  test("wraps a long end reason inside the session row at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 960 });
    await app.open("/");
    await browser.evaluate(() => {
      window.sessionStorage.setItem(
        "sandcrew.mock-paused-retention-expired-session",
        "true",
      );
      return null;
    });
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    await screen.getByRole("radio", "All sessions").tap();

    const reason = "Ended: The retention period for the paused session expired";
    const list = screen.getByRole("list", "Sessions");
    await expect(list).toContainText(reason);

    const layout = await browser.evaluate((text) => {
      const badge = Array.from(
        document.querySelectorAll(".list-row .dui-badge"),
        (element) => element,
      ).find((element) => element.textContent === text);
      if (!badge) throw new Error("End reason badge not found");
      const row = badge.closest(".list-row")!;
      const listElement = row.closest(".list")!;
      const range = document.createRange();
      range.selectNodeContents(badge);
      const lines = Array.from(range.getClientRects());
      const badgeBounds = badge.getBoundingClientRect();
      const rowBounds = row.getBoundingClientRect();
      const listBounds = listElement.getBoundingClientRect();
      return {
        viewportWidth: window.innerWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
        lineCount: lines.length,
        linesFitRow: lines.every(
          (line) =>
            line.left >= rowBounds.left && line.right <= rowBounds.right,
        ),
        badgeFitsRow:
          badgeBounds.left >= rowBounds.left &&
          badgeBounds.right <= rowBounds.right,
        badgeFitsList: badgeBounds.right <= listBounds.right,
        badgeOverflow: badge.scrollWidth - badge.clientWidth,
      };
    }, reason);

    expect(layout.viewportWidth).toBe(320);
    expect(layout.pageOverflow).toBe(0);
    expect(layout.lineCount).toBeGreaterThan(1);
    expect(layout.linesFitRow).toBe(true);
    expect(layout.badgeFitsRow).toBe(true);
    expect(layout.badgeFitsList).toBe(true);
    expect(layout.badgeOverflow).toBeLessThanOrEqual(0);
  });

  for (const { language, catalog } of [
    { language: "English", catalog: en },
    { language: "Deutsch", catalog: de },
  ]) {
    test(`wraps a long end reason inside the session row and metadata header in ${language}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(() => {
        window.sessionStorage.setItem(
          "sandcrew.mock-paused-retention-expired-session",
          "true",
        );
        return null;
      });
      await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
      if (language === "Deutsch") {
        await screen.getByRole("combobox", en["common.language"]).tap();
        await screen.getByRole("option", language).tap();
      }
      const reason = catalog["session.endedWithReason"].replace(
        "{reason}",
        catalog["enum.endReason.pausedRetentionExpired"],
      );
      const running = catalog["enum.sessionState.running"];
      const endedLabel = "Prune the preview environments";
      await screen.getByRole("radio", catalog["sessions.all"]).tap();

      for (const width of [320, 390, 1280]) {
        await browser.setViewport({ width, height: 960 });
        const list = screen.getByRole("list", catalog["nav.sessions"]);
        await expect(list).toContainText(reason);
        const listLayout = await browser.evaluate(
          async ({ endedLabel, runningText }) => {
            await document.fonts.ready;
            await new Promise(requestAnimationFrame);
            await new Promise(requestAnimationFrame);
            const measure = (row: Element) => {
              const listElement = row.closest(".list")!;
              const badge = row.querySelector(".dui-badge");
              if (!badge) throw new Error("Session badge not found");
              const range = document.createRange();
              range.selectNodeContents(badge);
              const lines = Array.from(range.getClientRects());
              const badgeBounds = badge.getBoundingClientRect();
              const rowBounds = row.getBoundingClientRect();
              const listBounds = listElement.getBoundingClientRect();
              return {
                text: badge.textContent,
                lineCount: lines.length,
                linesFitRow: lines.every(
                  (line) =>
                    line.left >= rowBounds.left - 0.5 &&
                    line.right <= rowBounds.right + 0.5,
                ),
                badgeFitsRow:
                  badgeBounds.left >= rowBounds.left - 0.5 &&
                  badgeBounds.right <= rowBounds.right + 0.5,
                badgeFitsList:
                  badgeBounds.left >= listBounds.left - 0.5 &&
                  badgeBounds.right <= listBounds.right + 0.5,
                badgeOverflow: badge.scrollWidth - badge.clientWidth,
              };
            };
            const rows = Array.from(document.querySelectorAll(".list-row"));
            const endedLink = Array.from(
              document.querySelectorAll(".list-row .list-title"),
            ).find((element) => element.textContent === endedLabel);
            if (!endedLink) throw new Error("Ended session row not found");
            return {
              viewportWidth: window.innerWidth,
              pageOverflow:
                document.documentElement.scrollWidth -
                document.documentElement.clientWidth,
              ended: measure(endedLink.closest(".list-row")!),
              running: rows
                .filter(
                  (row) =>
                    row.querySelector(".dui-badge")?.textContent ===
                    runningText,
                )
                .map(measure),
            };
          },
          { endedLabel, runningText: running },
        );
        expect(listLayout.viewportWidth).toBe(width);
        expect(listLayout.pageOverflow).toBe(0);
        expect(listLayout.ended.text).toBe(reason);
        expect(listLayout.ended.linesFitRow).toBe(true);
        expect(listLayout.ended.badgeFitsRow).toBe(true);
        expect(listLayout.ended.badgeFitsList).toBe(true);
        expect(listLayout.ended.badgeOverflow).toBeLessThanOrEqual(0);
        if (width <= 390) {
          expect(listLayout.ended.lineCount).toBeGreaterThan(1);
        }
        expect(listLayout.running.length).toBeGreaterThan(1);
        for (const badge of listLayout.running) {
          expect(badge.text).toBe(running);
          expect(badge.lineCount).toBe(1);
          expect(badge.badgeFitsRow).toBe(true);
          expect(badge.badgeFitsList).toBe(true);
          expect(badge.badgeOverflow).toBeLessThanOrEqual(0);
        }

        await screen.getByRole("link", sessionLinkName(endedLabel)).tap();
        await expect(
          screen.getByText(catalog["chat.metadataDescription"]),
        ).toBeVisible();
        const metadata = await browser.evaluate(async (expectedReason) => {
          await document.fonts.ready;
          await new Promise(requestAnimationFrame);
          await new Promise(requestAnimationFrame);
          const header = document.querySelector(".dui-page-header");
          const badge = Array.from(
            document.querySelectorAll(".dui-page-header .dui-badge"),
          ).find((element) => element.textContent === expectedReason);
          if (!header || !badge) {
            throw new Error("Session metadata header badge not found");
          }
          const actions = badge.parentElement;
          if (!actions) throw new Error("Session metadata actions not found");
          const range = document.createRange();
          range.selectNodeContents(badge);
          const lines = Array.from(range.getClientRects());
          const badgeBounds = badge.getBoundingClientRect();
          const headerBounds = header.getBoundingClientRect();
          return {
            viewportWidth: window.innerWidth,
            pageOverflow:
              document.documentElement.scrollWidth -
              document.documentElement.clientWidth,
            text: badge.textContent,
            lineCount: lines.length,
            linesFitHeader: lines.every(
              (rect) =>
                rect.left >= headerBounds.left - 0.5 &&
                rect.right <= headerBounds.right + 0.5,
            ),
            badgeFitsHeader:
              badgeBounds.left >= headerBounds.left - 0.5 &&
              badgeBounds.right <= headerBounds.right + 0.5 &&
              badgeBounds.right <= document.documentElement.clientWidth + 0.5,
            badgeOverflow: badge.scrollWidth - badge.clientWidth,
            actionsOverflow: actions.scrollWidth - actions.clientWidth,
          };
        }, reason);
        expect(metadata.viewportWidth).toBe(width);
        expect(metadata.pageOverflow).toBe(0);
        expect(metadata.text).toBe(reason);
        expect(metadata.linesFitHeader).toBe(true);
        expect(metadata.badgeFitsHeader).toBe(true);
        expect(metadata.badgeOverflow).toBeLessThanOrEqual(0);
        expect(metadata.actionsOverflow).toBeLessThanOrEqual(0);
        if (width <= 390) {
          expect(metadata.lineCount).toBeGreaterThan(1);
        }

        await screen.getByRole("link", catalog["chat.backToSessions"]).tap();
        await expect(
          screen.getByRole("list", catalog["nav.sessions"]),
        ).toBeVisible();
      }
    });
  }

  for (const scenario of ["first load", "cold filter"] as const) {
    for (const order of ["snapshot-first", "watch-first"] as const) {
      test(`reconciles the ${scenario} with ${order} ordering`, async ({
        app,
        browser,
        screen,
      }) => {
        const path = "/orgs/acme/sandcrew/sessions";
        const removed = screen.getByRole(
          "link",
          sessionLinkName("Fix the flaky upload test"),
        );
        const live = screen.getByRole(
          "link",
          sessionLinkName("Updated before registration"),
        );

        await openConsole(
          { app, screen },
          scenario === "first load" ? "/" : path,
        );
        if (scenario === "cold filter") await expect(removed).toBeVisible();
        await browser.evaluate((fixture) => {
          sessionStorage.setItem("sandcrew.mock-session-refresh", fixture);
          return null;
        }, order);
        if (scenario === "first load") {
          await app.open(path);
        } else {
          await screen.getByRole("radio", "All sessions").tap();
        }

        if (order === "snapshot-first") {
          await expect(removed).toBeVisible();
          await browser.evaluate(() => {
            window.dispatchEvent(new Event("sandcrew:release-session-watch"));
            return null;
          });
        }
        // The console cancels the held list request, not the mock releases it,
        // before the replacement request shows the live row.
        if (order === "watch-first") {
          await waitForSnapshotCancellation(browser, "session-list");
        }
        await expect(live).toBeVisible();
        if (order === "watch-first") await releaseSessionSnapshot(browser);
        await expect(removed).toHaveCount(0);
        await app.screenshot(
          `list-registration-${scenario.replace(" ", "-")}-${order}`,
        );

        await browser.evaluate(() => {
          window.dispatchEvent(
            new Event("sandcrew:delete-session-after-watch"),
          );
          return null;
        });
        await expect(live).toHaveCount(0);
      });
    }
  }

  test("reconciles a cached filter when its watch starts", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const removed = screen.getByRole(
      "link",
      sessionLinkName("Fix the flaky upload test"),
    );
    const other = screen.getByRole(
      "link",
      sessionLinkName("Refactor the billing module"),
    );
    await expect(removed).toBeVisible();
    await screen.getByRole("radio", "All sessions").tap();
    await expect(other).toBeVisible();
    await screen.getByRole("radio", "My sessions").tap();
    await expect(other).toHaveCount(0);

    await browser.evaluate(() => {
      sessionStorage.setItem("sandcrew.mock-session-refresh", "cached-list");
      return null;
    });
    await screen.getByRole("radio", "All sessions").tap();

    await expect(
      screen.getByRole("link", sessionLinkName("Updated before registration")),
    ).toBeVisible();
    await expect(removed).toHaveCount(0);
    await expect(other).toBeVisible();
    await app.screenshot("list-registration-cached-filter");
  });

  test("shows a live creation missed by the first list response", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem(
        "sandcrew.mock-session-refresh",
        "creation-during-first-list",
      );
      return null;
    });
    await app.open("/orgs/acme/sandcrew/sessions");

    const list = screen.getByRole("list", "Sessions");
    await expect(
      list.getByRole("link", sessionLinkName("Created during the first fetch")),
    ).toHaveCount(1);
    await expect(
      list.getByRole("link", sessionLinkName("Fix the flaky upload test")),
    ).toBeVisible();
    await app.screenshot("live-creation-after-first-list");
  });

  test("reconciles a deletion missed on reconnect", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const removed = screen.getByRole(
      "link",
      sessionLinkName("Fix the flaky upload test"),
    );
    const live = screen.getByRole(
      "link",
      sessionLinkName("Updated before registration"),
    );
    await expect(removed).toBeVisible();

    await reconnectWithSessionRefreshFixture(browser, "cached-list");

    await expect(live).toBeVisible();
    await expect(removed).toHaveCount(0);
    await app.screenshot("list-registration-reconnect");

    await browser.evaluate(() => {
      window.dispatchEvent(new Event("sandcrew:delete-session-after-watch"));
      return null;
    });
    await expect(live).toHaveCount(0);
  });

  test("keeps a streamed deletion when a list refresh completes", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const list = screen.getByRole("list", "Sessions");
    const removed = list.getByRole(
      "link",
      sessionLinkName("Fix the flaky upload test"),
    );
    await expect(removed).toBeVisible();

    await reconnectWithSessionRefreshFixture(browser, "list");

    await expect(removed).toHaveCount(0);

    await releaseSessionSnapshot(browser);

    await expect(list).toContainText("Updated while offline");
    await expect(removed).toHaveCount(0);
    await app.screenshot("list-refresh-after-streamed-deletion");
  });

  test("shows missed list changes after a quiet reconnect", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const list = screen.getByRole("list", "Sessions");
    await expect(list).toBeVisible();

    await reconnectWithSessionRefreshFixture(browser, "quiet-list");

    await expect(list).toContainText("Updated while offline");
    await app.screenshot("list-refresh-after-quiet-reconnect");
  });

  test("wraps a maximum-length session label inside its row", async ({
    app,
    browser,
    screen,
  }) => {
    const label = "W".repeat(100);
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions/new");
    await screen.getByLabel("Label (optional)").tap();
    await browser.keyboard.type(label);
    await screen.getByLabel("First message").tap();
    await browser.keyboard.type("Check this session");
    await screen.getByRole("button", "Start session").tap();
    await expect(screen.getByRole("region", "Transcript")).toBeVisible();
    await screen.getByRole("link", "Sessions", { exact: true }).tap();

    const session = screen.getByRole("link", sessionLinkName(label));
    await expect(session).toBeVisible();
    for (const width of [320, 1024]) {
      await browser.setViewport({ width, height: 720 });
      expect(await browser.evaluate(measureListTitle, label)).toEqual({
        width,
        wraps: true,
        textFits: true,
        accessoriesFit: true,
      });
    }

    await session.tap();
    await expect(screen.getByRole("region", "Transcript")).toBeVisible();
  });

  test("shows other members' sessions as metadata", async ({ app, screen }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    await screen.getByRole("radio", "All sessions").tap();
    await screen
      .getByRole("link", sessionLinkName("Refactor the billing module"))
      .tap();

    await expect(
      screen.getByText(
        "This session belongs to another member. Only its owner can read the chat.",
      ),
    ).toBeVisible();
    await expect(screen.getByRole("region", "Transcript")).toBeHidden();
  });

  test("shows the loading state until the sessions arrive", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      window.sessionStorage.setItem("sandcrew.mock-response-delay-ms", "1500");
      return null;
    });
    await app.open("/orgs/acme/sandcrew/sessions");

    await expect(
      screen.getByRole("status", "Loading the organization"),
    ).toBeVisible();
    await expect(screen.getByRole("status", "Loading sessions")).toBeVisible();
    await expect(screen.getByRole("list", "Sessions")).toContainText(
      "Fix the flaky upload test",
    );
  });
});

describe("new-session form", () => {
  test("starts a session from the focused first message and opens its chat", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions/new");

    await expect(screen.getByLabel("First message")).toBeFocused();
    await browser.keyboard.type("Clone the repository and run the tests");
    const mode = screen.getByRole("combobox", "Mode");
    const model = screen.getByRole("combobox", "Model");
    await mode.tap();
    await screen.getByRole("option", "Plan").tap();
    await model.tap();
    await screen.getByRole("option", "Opus").tap();
    await expect(mode).toContainText("Plan");
    await expect(model).toContainText("Opus");
    await app.screenshot("new-session-form");
    await screen.getByRole("button", "Start session").tap();

    await expect(browser).toHaveURL(
      new RegExp(`/orgs/acme/sandcrew/sessions/[0-9a-f-]{36}$`),
    );
    await expect(
      screen.getByText(
        "I read your message: Clone the repository and run the tests",
      ),
    ).toBeVisible();

    await screen.getByRole("button", "Mode and model").tap();
    const options = screen.getByRole("dialog", "Mode and model");
    await expect(options.getByRole("combobox", "Mode")).toContainText("Plan");
    await expect(options.getByRole("combobox", "Model")).toContainText("Opus");
    await app.screenshot("chat-starting-options");
    await browser.keyboard.press("Escape");

    await waitForDialogExit(browser);
    const sessionPath = await browser.evaluate(() => window.location.pathname);
    await screen.getByRole("link", "Sessions").tap();
    const list = screen.getByRole("list", "Sessions");
    await expect(list.getByRole("link").first()).toHaveAttribute(
      "href",
      sessionPath,
    );
    await app.screenshot("newest-session-first");
  });

  for (const { selected, disallowedId, replacement, screenshot } of [
    {
      selected: "macOS 4 vCPU",
      disallowedId: MACOS_PROFILE,
      replacement: "Linux 4 vCPU",
      screenshot: "new-session-stale-macos-profile",
    },
    {
      selected: "Linux 4 vCPU",
      disallowedId: LINUX_PROFILE,
      replacement: "macOS 4 vCPU",
      screenshot: "new-session-stale-explicit-default-profile",
    },
  ]) {
    test(`requires a replacement when ${selected} becomes unavailable`, async ({
      app,
      browser,
      screen,
    }) => {
      const path = "/orgs/acme/sandcrew/sessions/new";
      await openConsole({ app, screen }, path);
      const message = screen.getByLabel("First message");
      const label = screen.getByLabel("Label (optional)");
      const picker = screen.getByRole("combobox", "Runner profile");
      const start = screen.getByRole("button", "Start session");
      await expect(message).toBeFocused();
      await browser.keyboard.type("Keep this message");
      await label.tap();
      await browser.keyboard.type("Keep this label");
      await expect(picker).toContainText("Linux 4 vCPU");
      await picker.tap();
      await screen.getByRole("option", selected).tap();

      await browser.evaluate(async (id) => {
        sessionStorage.setItem("sandcrew.mock-disallowed-runner-profile", id);
        // Age the query before simulating a return to the tab.
        const now = Date.now;
        Date.now = () => now() + 11_000;
        try {
          window.dispatchEvent(new Event("visibilitychange"));
          await new Promise((resolve) => setTimeout(resolve, 0));
        } finally {
          Date.now = now;
        }
        return null;
      }, disallowedId);

      await expect(
        screen.getByText(
          "The runner profile is no longer available. Choose another profile.",
        ),
      ).toBeVisible();
      await expect(picker).toHaveAttribute("aria-invalid", "true");
      await expect(start).toBeDisabled();
      await expect(message).toHaveValue("Keep this message");
      await expect(label).toHaveValue("Keep this label");
      await app.screenshot(screenshot);

      await picker.tap();
      await expect(screen.getByRole("option", selected)).toHaveCount(0);
      await screen.getByRole("option", replacement).tap();
      await start.tap();
      await expect(browser).toHaveURL(
        new RegExp(`/orgs/acme/sandcrew/sessions/[0-9a-f-]{36}$`),
      );
      await expect(
        screen.getByText("I read your message: Keep this message"),
      ).toBeVisible();
    });
  }

  test("wraps a long agent model field label in the new-session form at 320 and 390 px", async ({
    app,
    browser,
    screen,
  }) => {
    const model = "PrimaryLanguageModelForExtendedDevelopmentSessions";
    await app.open("/");
    await browser.evaluate((name) => {
      window.sessionStorage.setItem(
        "sandcrew.mock-agent-model-option-name",
        name,
      );
      return null;
    }, model);
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions/new");
    const modelSelect = screen.getByRole("combobox", model);
    await expect(modelSelect).toBeVisible();
    for (const width of [320, 390]) {
      await browser.setViewport({ width, height: 720 });
      await waitForCompactTopBar(browser);
      const layout = await expectAgentModelLabelFits(browser, model, width);
      expect(layout.lineCount).toBeGreaterThan(1);
    }
    await browser.setViewport({ width: 1280, height: 720 });
    await expectAgentModelLabelFits(browser, model, 1280);

    await browser.evaluate(() => {
      window.sessionStorage.removeItem("sandcrew.mock-agent-model-option-name");
      return null;
    });
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions/new");
    await expect(screen.getByRole("combobox", "Model")).toBeVisible();
    for (const width of [320, 390, 1280]) {
      await browser.setViewport({ width, height: 720 });
      if (width < 760) await waitForCompactTopBar(browser);
      await expectAgentModelLabelFits(browser, "Model", width);
    }
  });

  test("wraps a 128-character secret name in the new-session checklist at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const name = "W".repeat(128);
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    await screen.getByRole("button", "Add secret").tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    await browser.keyboard.type(name);
    await screen.getByLabel("Value").tap();
    await browser.keyboard.type("test-value");
    await screen.getByRole("button", "Save secret").tap();
    await expect(
      screen.getByRole("dialog", "Add a session secret"),
    ).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "New session").tap();
    await expect(screen.getByRole("checkbox", name)).toBeVisible();
    await browser.setViewport({ width: 320, height: 720 });
    await waitForCompactTopBar(browser);
    await expectCheckboxLabelWraps(browser, name);
  });

  test("keeps the remaining selected secret when the list refreshes", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    await screen.getByRole("button", "Add secret").tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    await browser.keyboard.type("BUILD_TOKEN");
    await screen.getByLabel("Value").tap();
    await browser.keyboard.type("fixture-value");
    await screen.getByRole("button", "Save secret").tap();
    await expect(screen.getByRole("list", "Session secrets")).toContainText(
      "BUILD_TOKEN",
    );

    await expect(
      screen.getByRole("dialog", "Add a session secret"),
    ).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("link", "New session").tap();
    await expect(screen.getByLabel("First message")).toBeFocused();
    await browser.keyboard.type("Build");
    const removed = screen.getByRole("checkbox", "GITHUB_TOKEN");
    const kept = screen.getByRole("checkbox", "BUILD_TOKEN");
    await removed.tap();
    await kept.tap();
    await expect(removed).toBeChecked();
    await expect(kept).toBeChecked();

    await browser.evaluate(async () => {
      window.sessionStorage.setItem(
        "sandcrew.mock-removed-session-secret",
        "GITHUB_TOKEN",
      );
      // Expire the query's freshness before simulating a return to the tab.
      const now = Date.now;
      Date.now = () => now() + 11_000;
      try {
        window.dispatchEvent(new Event("visibilitychange"));
        await new Promise((resolve) => setTimeout(resolve, 0));
      } finally {
        Date.now = now;
      }
      return null;
    });
    await expect(removed).toBeHidden();
    await expect(kept).toBeChecked();
    await app.screenshot("new-session-refreshed-secrets");

    await screen.getByRole("button", "Start session").tap();
    await expect(screen.getByText("I read your message: Build")).toBeVisible();
  });

  test("keeps the unchecked secret box border above 3:1 on the inset in light and dark modes", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    await screen.getByRole("button", "Add secret").tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    await browser.keyboard.type("BUILD_TOKEN");
    await screen.getByLabel("Value").tap();
    await browser.keyboard.type("test-value");
    await screen.getByRole("button", "Save secret").tap();
    await expect(screen.getByRole("list", "Session secrets")).toContainText(
      "BUILD_TOKEN",
    );
    await expect(
      screen.getByRole("dialog", "Add a session secret"),
    ).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "New session").tap();
    const checked = screen.getByRole("checkbox", "GITHUB_TOKEN");
    const unchecked = screen.getByRole("checkbox", "BUILD_TOKEN");
    await expect(checked).toBeVisible();
    await expect(unchecked).toBeVisible();
    await checked.tap();
    await expect(checked).toBeChecked();
    await expect(unchecked).not.toBeChecked();
    await browser.mouse.move(0, 0);

    for (const colorScheme of ["light", "dark"] as const) {
      await browser.emulateMedia({ colorScheme });
      await settleTransitions(browser);
      const measured = await browser.evaluate(() => {
        const inset = document.querySelector<HTMLElement>(".checkbox-inset");
        const box = inset?.querySelector<HTMLElement>(
          ".dui-checkbox[data-unchecked]",
        );
        if (!inset || !box) {
          throw new Error("Unchecked session secret checkbox not found");
        }
        const parseColor = (value: string): [number, number, number] => {
          const match = /^rgba?\(([^)]+)\)$/.exec(value.trim());
          if (!match) throw new Error(`Unexpected color ${value}`);
          const channels = match[1]!
            .split(/[,\s/]+/)
            .filter(Boolean)
            .map(Number);
          if (
            channels.length < 3 ||
            channels.slice(0, 3).some((channel) => !Number.isFinite(channel))
          ) {
            throw new Error(`Unexpected color ${value}`);
          }
          return [channels[0]!, channels[1]!, channels[2]!];
        };
        const luminance = ([red, green, blue]: [number, number, number]) => {
          const [r, g, b] = [red, green, blue].map((channel) => {
            const value = channel / 255;
            return value <= 0.03928
              ? value / 12.92
              : ((value + 0.055) / 1.055) ** 2.4;
          });
          return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
        };
        const boxStyle = getComputedStyle(box);
        const border = parseColor(boxStyle.borderTopColor);
        const background = parseColor(getComputedStyle(inset).backgroundColor);
        const [high, low] = [luminance(border), luminance(background)].sort(
          (a, b) => b - a,
        );
        return {
          border: boxStyle.borderTopColor,
          background: getComputedStyle(inset).backgroundColor,
          contrast: (high! + 0.05) / (low! + 0.05),
        };
      });
      expect(
        measured.contrast,
        `${colorScheme}: border ${measured.border} on inset ${measured.background}`,
      ).toBeGreaterThanOrEqual(3);
    }
  });

  test("retries agent options and preserves the draft and selections", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      window.sessionStorage.setItem("sandcrew.mock-agent-options-fail", "true");
      return null;
    });
    await app.open("/orgs/acme/sandcrew/sessions/new");

    const message = screen.getByLabel("First message");
    const label = screen.getByLabel("Label (optional)");
    const profile = screen.getByRole("combobox", "Runner profile");
    const secret = screen.getByRole("checkbox", "GITHUB_TOKEN");
    await expect(message).toBeFocused();
    await browser.keyboard.type("Keep this message");
    await label.tap();
    await browser.keyboard.type("Keep this label");
    await profile.tap();
    await screen.getByRole("option", "macOS 4 vCPU").tap();
    await secret.tap();

    const error = screen.getByText(/Could not load agent options/);
    await expect(error).toBeVisible();
    await app.screenshot("new-session-agent-options-error");
    await browser.evaluate(() => {
      window.sessionStorage.removeItem("sandcrew.mock-agent-options-fail");
      return null;
    });
    await screen.getByRole("button", "Try again").tap();

    await expect(error).toBeHidden();
    const mode = screen.getByRole("combobox", "Mode");
    const model = screen.getByRole("combobox", "Model");
    await mode.tap();
    await screen.getByRole("option", "Plan").tap();
    await model.tap();
    await screen.getByRole("option", "Opus").tap();
    await expect(message).toHaveValue("Keep this message");
    await expect(label).toHaveValue("Keep this label");
    await expect(profile).toContainText("macOS 4 vCPU");
    await expect(secret).toBeChecked();
    await app.screenshot("new-session-agent-options-recovered");

    await screen.getByRole("combobox", "Agent").tap();
    await screen.getByRole("option", "OpenAI Codex").tap();
    await expect(mode).toBeHidden();
    await expect(model).toBeHidden();
    await expect(
      screen.getByRole("status", "Loading agent options"),
    ).toBeHidden();
    await expect(error).toBeHidden();
  });

  test("discards a removed mode and keeps the draft and model", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions/new");
    const message = screen.getByLabel("First message");
    const mode = screen.getByRole("combobox", "Mode");
    const model = screen.getByRole("combobox", "Model");
    await expect(message).toBeFocused();
    await browser.keyboard.type("Keep this draft");
    await mode.tap();
    await screen.getByRole("option", "Plan").tap();
    await model.tap();
    await screen.getByRole("option", "Opus").tap();
    await expect(mode).toContainText("Plan");
    await app.screenshot("new-session-before-agent-options-refresh");

    await browser.evaluate(async () => {
      window.sessionStorage.setItem("sandcrew.mock-removed-agent-mode", "plan");
      // Expire the query's freshness before simulating a return to the tab.
      const now = Date.now;
      Date.now = () => now() + 11_000;
      try {
        window.dispatchEvent(new Event("visibilitychange"));
        await new Promise((resolve) => setTimeout(resolve, 0));
      } finally {
        Date.now = now;
      }
      return null;
    });
    await mode.tap();
    await expect(screen.getByRole("option", "Plan")).toBeHidden();
    await browser.keyboard.press("Escape");
    await app.screenshot("new-session-after-agent-options-refresh");
    await expect(mode).toContainText("Agent default");
    await expect(model).toContainText("Opus");
    await expect(message).toHaveValue("Keep this draft");

    await screen.getByRole("button", "Start session").tap();
    await expect(
      screen.getByText("I read your message: Keep this draft"),
    ).toBeVisible();
    await screen.getByRole("button", "Mode and model").tap();
    const options = screen.getByRole("dialog", "Mode and model");
    await expect(options.getByRole("combobox", "Mode")).toContainText(
      "Default",
    );
    await expect(options.getByRole("combobox", "Model")).toContainText("Opus");
  });

  test("starts a session with agent defaults while options are unavailable", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      window.sessionStorage.setItem("sandcrew.mock-agent-options-fail", "true");
      return null;
    });
    await app.open("/orgs/acme/sandcrew/sessions/new");

    await expect(screen.getByLabel("First message")).toBeFocused();
    await browser.keyboard.type("Start with agent defaults");
    await expect(
      screen.getByText(/Could not load agent options/),
    ).toBeVisible();
    await screen.getByRole("button", "Start session").tap();

    await expect(
      screen.getByText("I read your message: Start with agent defaults"),
    ).toBeVisible();
    await screen.getByRole("button", "Mode and model").tap();
    const options = screen.getByRole("dialog", "Mode and model");
    await expect(options.getByRole("combobox", "Mode")).toContainText(
      "Default",
    );
    await expect(options.getByRole("combobox", "Model")).toContainText(
      "Sonnet",
    );
    await app.screenshot("chat-default-starting-options");
  });

  test("shows the mode and model controls only when a session advertised options", async ({
    app,
    screen,
  }) => {
    // The seeded active Claude session of Acme advertised modes and models.
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions/new");
    await expect(screen.getByRole("combobox", "Mode")).toBeVisible();
    await expect(screen.getByRole("combobox", "Model")).toBeVisible();
    await app.screenshot("new-session-form-with-agent-options");

    // Globex has a Claude credential and an allowed profile, but no session.
    await app.open("/orgs/globex/sandcrew/sessions/new");
    await expect(screen.getByLabel("First message")).toBeFocused();
    await expect(screen.getByRole("combobox", "Runner profile")).toBeVisible();
    await expect(screen.getByRole("combobox", "Mode")).toHaveCount(0);
    await expect(screen.getByRole("combobox", "Model")).toHaveCount(0);
    await app.screenshot("new-session-form-without-agent-options");
  });

  test("shows the SandRun session limit message", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/globex/sandcrew/sessions/new");
    await expect(screen.getByLabel("First message")).toBeFocused();
    await browser.keyboard.type("Hello");
    await screen.getByRole("button", "Start session").tap();

    await expect(
      screen.getByText(
        "You have reached the session limit of this organization. Delete a session or ask an administrator. (resource_exhausted)",
      ),
    ).toBeVisible();
  });

  test("asks a member to contact an administrator without an allowed profile", async ({
    app,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/northwind/sandcrew/sessions/new");

    await expect(
      screen.getByText(
        "Ask an organization owner or admin to allow a runner profile for SandCrew sessions.",
      ),
    ).toBeVisible();
  });
});

describe("chat view", () => {
  async function holdMockAgentStep(browser: WebFixtures["browser"]) {
    await browser.evaluate(() => {
      // Pause the mock's 400 ms reply step so the test can act during a turn.
      const timers: Pick<Window, "setTimeout"> = window;
      const original = timers.setTimeout;
      const held: Array<() => void> = [];
      timers.setTimeout = (callback, ms, ...args) => {
        if (ms === 400 && typeof callback === "function") {
          held.push(() => callback(...args));
          return 0;
        }
        return original(callback, ms, ...args);
      };
      window.addEventListener(
        "release-mock-agent-step",
        () => {
          timers.setTimeout = original;
          for (const run of held) run();
        },
        { once: true },
      );
      return null;
    });
  }

  async function releaseMockAgentStep(browser: WebFixtures["browser"]) {
    await browser.evaluate(() =>
      window.dispatchEvent(new Event("release-mock-agent-step")),
    );
  }

  test("keeps the latest reply visible above a tall draft in landscape", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 740, height: 320 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    await screen.getByRole("button", "Allow once").tap();
    await expect(screen.getByText("Turn ended", { exact: true })).toHaveCount(
      2,
    );

    const composer = screen.getByRole("textbox", "Message", { exact: true });
    const prompt = "Keep the latest reply visible";
    await composer.fill(prompt);
    await holdMockAgentStep(browser);
    await screen.getByRole("button", "Send", { exact: true }).tap();
    await expect(screen.getByRole("button", "Stop")).toBeVisible();

    await composer.fill(
      Array.from({ length: 40 }, (_, index) => `Draft line ${index + 1}`).join(
        "\n",
      ),
    );
    await releaseMockAgentStep(browser);

    const reply = `I read your message: ${prompt}`;
    await expect(screen.getByText(reply, { exact: true })).toHaveCount(1);
    await expect(screen.getByText("Turn ended", { exact: true })).toHaveCount(
      3,
    );
    await browser.evaluate(async () => {
      window.scrollTo(0, document.documentElement.scrollHeight);
      await new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      );
      return null;
    });
    await expect
      .poll(() =>
        browser.evaluate((text) => {
          const latestReply = Array.from(
            document.querySelectorAll(".chat-agent"),
          ).find((message) => message.textContent === text);
          const line = latestReply?.querySelector("p");
          const header = document.querySelector(".dui-topbar");
          const composer = document.querySelector(".composer");
          if (!line || !header || !composer) return false;

          const range = document.createRange();
          range.selectNodeContents(line);
          const headerBottom = header.getBoundingClientRect().bottom;
          const composerTop = composer.getBoundingClientRect().top;
          return Array.from(range.getClientRects()).some(
            (rect) =>
              rect.height > 0 &&
              rect.top >= headerBottom &&
              rect.bottom <= composerTop,
          );
        }, reply),
      )
      .toBe(true);
  });

  test("keeps followed replies above a growing composer and preserves scrollback", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1000, height: 720 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    await screen.getByRole("button", "Allow once").tap();
    const endedTurns = screen.getByText("Turn ended", { exact: true });
    await expect(endedTurns).toHaveCount(2);
    const composer = screen.getByRole("textbox", "Message", { exact: true });
    const draft = Array.from(
      { length: 15 },
      (_, i) => `Draft line ${i + 1}`,
    ).join("\n");
    const startTurn = async (prompt: string) => {
      await composer.fill(prompt);
      await holdMockAgentStep(browser);
      await screen.getByRole("button", "Send", { exact: true }).tap();
      await expect(screen.getByRole("button", "Stop")).toBeVisible();
    };
    const replyText = (prompt: string) => `I read your message: ${prompt}`;
    const expectReplyAboveComposer = async (prompt: string) => {
      const text = replyText(prompt);
      await expect(screen.getByText(text, { exact: true })).toHaveCount(1);
      await expect
        .poll(() =>
          browser.evaluate((text) => {
            const reply = Array.from(
              document.querySelectorAll(".chat-agent"),
            ).find((element) => element.textContent === text);
            const composer = document.querySelector(".composer");
            if (!reply || !composer) return false;
            const bounds = reply.getBoundingClientRect();
            return (
              bounds.top >= 0 &&
              bounds.bottom <= composer.getBoundingClientRect().top
            );
          }, text),
        )
        .toBe(true);
    };

    await startTurn("Follow this reply");
    const composerHeight = () =>
      browser.evaluate(
        () =>
          document.querySelector(".composer")!.getBoundingClientRect().height,
      );
    const singleLineHeight = await composerHeight();
    await composer.fill(draft);
    await expect.poll(composerHeight).toBeGreaterThan(singleLineHeight);
    await releaseMockAgentStep(browser);
    await expectReplyAboveComposer("Follow this reply");
    await app.screenshot("followed-reply-above-multiline-composer");
    await expect(endedTurns).toHaveCount(3);

    await startTurn("Keep reading earlier output");
    await composer.fill(draft);
    const readingPosition = await browser.evaluate(async () => {
      window.scrollBy(0, -180);
      await new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      );
      const composerTop = document
        .querySelector(".composer")!
        .getBoundingClientRect().top;
      const headerBottom = document
        .querySelector(".dui-topbar")!
        .getBoundingClientRect().bottom;
      const items = Array.from(document.querySelector(".chat")!.children);
      const index = items.findIndex((item) => {
        const bounds = item.getBoundingClientRect();
        return bounds.top >= headerBottom && bounds.bottom <= composerTop;
      });
      const item = items[index];
      if (!item) throw new Error("No transcript item is visible in scrollback");
      return {
        index,
        text: item.textContent,
        top: item.getBoundingClientRect().top,
      };
    });
    await releaseMockAgentStep(browser);
    await expect(
      screen.getByText(replyText("Keep reading earlier output"), {
        exact: true,
      }),
    ).toHaveCount(1);
    await expect(endedTurns).toHaveCount(4);
    // Browser scroll anchoring can adjust scrollY when earlier content grows.
    // Compare the visible item's position in the viewport.
    expect(
      await browser.evaluate((index) => {
        const item = document.querySelector(".chat")!.children[index];
        return {
          index,
          text: item.textContent,
          top: item.getBoundingClientRect().top,
        };
      }, readingPosition.index),
    ).toEqual(readingPosition);

    await browser.evaluate(async () => {
      window.scrollTo(0, document.documentElement.scrollHeight);
      await new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      );
      return null;
    });
    await startTurn("Resume following");
    await releaseMockAgentStep(browser);
    await expectReplyAboveComposer("Resume following");
  });

  test("keeps following when a delayed Markdown image grows the transcript", async ({
    app,
    browser,
    screen,
  }) => {
    const gates: Array<() => void> = [];
    const imageUrl = (name: string) =>
      new URL(`/${name}.svg`, app.baseUrl).href;
    for (const name of ["delayed-follow-image", "delayed-reading-image"]) {
      await browser.route(imageUrl(name), async (route) => {
        // Hold the response so the image grows after the transcript rendered.
        await new Promise<void>((resolve) => gates.push(resolve));
        await route.fulfill({
          contentType: "image/svg+xml",
          body: '<svg xmlns="http://www.w3.org/2000/svg" width="400" height="900"><rect width="400" height="900" fill="steelblue"/></svg>',
        });
      });
    }
    await browser.setViewport({ width: 1000, height: 720 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    await screen.getByRole("button", "Allow once").tap();
    const endedTurns = screen.getByText("Turn ended", { exact: true });
    await expect(endedTurns).toHaveCount(2);
    const composer = screen.getByRole("textbox", "Message", { exact: true });
    const send = async (name: string) => {
      await composer.fill(`![Delayed ${name}](${imageUrl(name)})`);
      await screen.getByRole("button", "Send", { exact: true }).tap();
    };
    const release = async (index: number) => {
      await expect.poll(() => gates.length).toBeGreaterThan(index);
      gates[index]();
    };
    const endAboveComposer = () =>
      browser.evaluate(() => {
        const marker = document.querySelector(".chat")!.lastElementChild!;
        const composer = document.querySelector(".composer")!;
        return (
          marker.getBoundingClientRect().top <=
          composer.getBoundingClientRect().top
        );
      });

    // Wait for each turn to end first: the later reply would otherwise
    // re-apply following by itself and hide a missing layout observer.
    await send("delayed-follow-image");
    await expect(endedTurns).toHaveCount(3);
    await release(0);
    await expect
      .poll(() =>
        browser.evaluate(
          () =>
            document.querySelector<HTMLImageElement>(
              'img[alt="Delayed delayed-follow-image"]',
            )?.naturalHeight ?? 0,
        ),
      )
      .toBe(900);
    await expect.poll(endAboveComposer).toBe(true);
    await app.screenshot("delayed-image-followed-above-composer");

    // A reader who scrolled away keeps the position while the image loads.
    await send("delayed-reading-image");
    await expect(endedTurns).toHaveCount(4);
    const reading = await browser.evaluate(async () => {
      window.scrollTo(0, 0);
      await new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      );
      const item = document.querySelector(".chat")!.children[0];
      return item.getBoundingClientRect().top;
    });
    await release(1);
    await expect
      .poll(() =>
        browser.evaluate(
          () =>
            document.querySelector<HTMLImageElement>(
              'img[alt="Delayed delayed-reading-image"]',
            )?.naturalHeight ?? 0,
        ),
      )
      .toBe(900);
    expect(
      await browser.evaluate(
        () =>
          document.querySelector(".chat")!.children[0].getBoundingClientRect()
            .top,
      ),
    ).toBe(reading);
    expect(await browser.evaluate(() => window.scrollY)).toBe(0);
  });

  for (const width of [1150, 375]) {
    test(`keeps focused tool details above the sticky composer at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 710 });
      await openConsole({ app, screen }, "/");
      await browser.evaluate(() => {
        window.sessionStorage.setItem("sandcrew.mock-many-tool-calls", "true");
        return null;
      });
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${RUNNING_SESSION}`,
      );
      await expect(
        screen.getByRole("article", "Tool call: Tool 18"),
      ).toBeVisible();
      await expect(
        screen.getByRole("article", "Tool call: Tool 1"),
      ).toBeVisible();

      const focusFirst = () =>
        browser.evaluate(async () => {
          const transcript = document.querySelector(
            'section[aria-label="Transcript"]',
          );
          const buttons = Array.from(
            transcript?.querySelectorAll<HTMLButtonElement>(
              ".chat-tool .disclosure button",
            ) ?? [],
          );
          if (buttons.length !== 18) {
            throw new Error(
              `Expected 18 tool details buttons, found ${buttons.length}`,
            );
          }
          window.scrollTo(0, 0);
          await new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          );
          buttons[0].focus();
          return buttons.map((button) => button.textContent);
        });
      expect(
        (await focusFirst()).every((label) => label === "Input and output"),
      ).toBe(true);

      const measureFocused = () =>
        browser.evaluate(async () => {
          await new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          );
          const transcript = document.querySelector(
            'section[aria-label="Transcript"]',
          );
          const composer = document.querySelector(".composer");
          const focused = document.activeElement;
          if (!transcript || !composer || !(focused instanceof HTMLElement)) {
            throw new Error("The chat or its focused control is missing");
          }
          const buttons = Array.from(
            transcript.querySelectorAll<HTMLButtonElement>(
              ".chat-tool .disclosure button",
            ),
          );
          const bounds = focused.getBoundingClientRect();
          const composerTop = composer.getBoundingClientRect().top;
          const hit = document.elementFromPoint(
            bounds.left + bounds.width / 2,
            bounds.top + bounds.height / 2,
          );
          return {
            index: buttons.indexOf(focused as HTMLButtonElement),
            top: bounds.top,
            bottom: bounds.bottom,
            composerTop,
            hit: hit !== null && focused.contains(hit),
          };
        });

      const first = await measureFocused();
      expect(first.index).toBe(0);
      expect(first.bottom).toBeLessThanOrEqual(first.composerTop);
      expect(first.hit).toBe(true);
      for (let index = 1; index < 18; index++) {
        await browser.keyboard.press("Tab");
        const focused = await measureFocused();
        expect(focused.index).toBe(index);
        expect(focused.bottom).toBeLessThanOrEqual(focused.composerTop);
        expect(focused.hit).toBe(true);
      }
    });
  }

  for (const width of [1150, 800, 320]) {
    for (const blurred of [false, true]) {
      test(`preserves the visible paragraph when a scrolled-back live session ends at ${width} px${blurred ? " with the field blurred" : ""}`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 710 });
        await openConsole({ app, screen }, "/");
        await browser.evaluate(() => {
          window.sessionStorage.setItem(
            "sandcrew.mock-long-transcript",
            "true",
          );
          return null;
        });
        await openConsole(
          { app, screen },
          `/orgs/acme/sandcrew/sessions/${RUNNING_SESSION}`,
        );
        const transcript = screen.getByRole("region", "Transcript");
        await expect(
          transcript.getByText("Paragraph 88", { exact: true }),
        ).toBeVisible();
        const composer = screen.getByRole("textbox", "Message", {
          exact: true,
        });
        await composer.focus();
        await expect(composer).toBeFocused();
        if (blurred) {
          await browser.evaluate(() => {
            (document.activeElement as HTMLElement | null)?.blur();
            return null;
          });
          await expect(composer).not.toBeFocused();
        }
        const pointer = await browser.evaluate(() => {
          const transcript = document.querySelector(
            'section[aria-label="Transcript"]',
          );
          if (!transcript) throw new Error("The transcript is missing");
          const bounds = transcript.getBoundingClientRect();
          return {
            x: bounds.left + bounds.width / 2,
            y: Math.min(window.innerHeight - 120, bounds.top + 200),
            scrollY: window.scrollY,
          };
        });
        await browser.mouse.move(pointer.x, pointer.y);
        await browser.mouse.wheel(0, -1230);
        await expect
          .poll(() => browser.evaluate(() => window.scrollY))
          .toBeLessThan(pointer.scrollY);
        await browser.evaluate(async () => {
          await new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          );
          return null;
        });

        const visibleParagraph = () =>
          browser.evaluate(() => {
            const transcript = document.querySelector(
              'section[aria-label="Transcript"]',
            );
            if (!transcript) throw new Error("The transcript is missing");
            const header = document.querySelector(".dui-topbar");
            const composer = document.querySelector(".composer");
            const top = header?.getBoundingClientRect().bottom ?? 0;
            const bottom =
              composer?.getBoundingClientRect().top ?? window.innerHeight;
            const paragraph = Array.from(transcript.querySelectorAll("p")).find(
              (candidate) => {
                const bounds = candidate.getBoundingClientRect();
                return bounds.top >= top && bounds.bottom <= bottom;
              },
            );
            if (!paragraph) {
              throw new Error("No paragraph is visible in the reading area");
            }
            const bounds = paragraph.getBoundingClientRect();
            return { text: paragraph.textContent, top: bounds.top };
          });

        const reading = await visibleParagraph();
        await browser.evaluate(async () => {
          window.dispatchEvent(
            new Event("sandcrew:append-long-transcript-paragraph"),
          );
          await new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          );
          return null;
        });
        await expect(
          transcript.getByText("Paragraph 89", { exact: true }),
        ).toBeVisible();
        expect(await visibleParagraph()).toEqual(reading);

        await browser.evaluate(async () => {
          window.dispatchEvent(new Event("sandcrew:end-long-transcript"));
          await new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          );
          return null;
        });
        const ended = screen.getByRole("region", "Session ended");
        await expect(ended).toBeVisible();
        expect(await visibleParagraph()).toEqual(reading);
        await expect(
          ended.getByLabel("First message of the new session"),
        ).not.toBeFocused();
        if (!blurred) {
          await expect(transcript).toBeFocused();
        }
      });
    }
  }

  test("wraps long resource link labels inside the tool details at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const tool = screen.getByRole(
      "article",
      "Tool call: Read linked resources",
    );
    await tool.getByRole("button", "Input and output").tap();
    await expect(browser.locator(".resource-link").first()).toBeVisible();
    const fits = await browser.evaluate(() => {
      const article = document.querySelector(
        '[aria-label="Tool call: Read linked resources"]',
      )!;
      const panel = article.querySelector(".disclosure-panel")!;
      return {
        viewportWidth: window.innerWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
        panelOverflow: panel.scrollWidth - panel.clientWidth,
        labels: Array.from(article.querySelectorAll(".resource-link"), (p) => ({
          overflow: p.scrollWidth - p.clientWidth,
          right: p.getBoundingClientRect().right,
          panelRight: panel.getBoundingClientRect().right,
          height: p.getBoundingClientRect().height,
        })),
      };
    });
    expect(fits.viewportWidth).toBe(320);
    expect(fits.pageOverflow).toBe(0);
    expect(fits.panelOverflow).toBeLessThanOrEqual(0);
    expect(fits.labels).toHaveLength(3);
    for (const label of fits.labels) {
      expect(label.overflow).toBeLessThanOrEqual(0);
      expect(label.right).toBeLessThanOrEqual(label.panelRight);
    }
    // The long labels wrap onto several lines; the short control stays on one.
    expect(fits.labels[0]!.height).toBeGreaterThan(fits.labels[2]!.height * 2);
    expect(fits.labels[1]!.height).toBeGreaterThan(fits.labels[2]!.height * 2);
    await app.screenshot("tool-resource-links-320px");
  });

  test("keeps unbroken tool output and terminal identifiers readable in expanded details", async ({
    app,
    browser,
    screen,
  }) => {
    // Matches the mock API's seeded 187-character unbroken token.
    const token = "O".repeat(187);
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await openConsole({ app, screen }, "/");
    await browser.evaluate(() => {
      window.sessionStorage.setItem("sandcrew.mock-long-tool-output", "true");
      return null;
    });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const cases = [
      {
        title: "Plain Markdown output",
        selector: ".disclosure-panel .markdown p",
        scrolls: false,
      },
      {
        title: "Terminal identifier",
        selector: ".disclosure-panel .muted code",
        scrolls: false,
      },
      {
        title: "Resource title",
        selector: ".disclosure-panel .resource-link",
        scrolls: false,
      },
      {
        title: "Fenced code",
        selector: ".disclosure-panel .code-block",
        scrolls: true,
      },
    ] as const;

    for (const width of [320, 375, 1150]) {
      await browser.setViewport({ width, height: 960 });
      for (const { title, selector, scrolls } of cases) {
        const tool = screen.getByRole("article", `Tool call: ${title}`);
        const details = tool.getByRole("button", { name: "Input and output" });
        await details.tap();
        await expect(details).toHaveAttribute("aria-expanded", "true");

        const layout = await browser.evaluate(
          ({ title: toolTitle, selector: targetSelector }) => {
            const article = document.querySelector(
              `[aria-label="Tool call: ${toolTitle}"]`,
            );
            const panel = article?.querySelector(".disclosure-panel");
            const target = article?.querySelector(targetSelector);
            if (!article || !panel || !target) {
              throw new Error(
                `The expanded tool details of ${toolTitle} are not rendered`,
              );
            }
            let clipLeft = 0;
            let clipRight = window.innerWidth;
            for (
              let ancestor = target.parentElement;
              ancestor !== null;
              ancestor = ancestor.parentElement
            ) {
              if (getComputedStyle(ancestor).overflowX !== "visible") {
                const bounds = ancestor.getBoundingClientRect();
                clipLeft = Math.max(clipLeft, bounds.left);
                clipRight = Math.min(clipRight, bounds.right);
              }
            }
            const range = document.createRange();
            range.selectNodeContents(target);
            const lines = Array.from(range.getClientRects());
            const targetBounds = target.getBoundingClientRect();
            const panelBounds = panel.getBoundingClientRect();
            return {
              text: target.textContent ?? "",
              lineCount: new Set(lines.map((line) => Math.round(line.top)))
                .size,
              textFitsClip: lines.every(
                (line) =>
                  line.left >= clipLeft - 0.5 && line.right <= clipRight + 0.5,
              ),
              targetFitsClip:
                targetBounds.left >= clipLeft - 0.5 &&
                targetBounds.right <= clipRight + 0.5,
              panelFitsClip:
                panelBounds.left >= clipLeft - 0.5 &&
                panelBounds.right <= clipRight + 0.5,
              panelOverflow: panel.scrollWidth - panel.clientWidth,
              scrolls: target.scrollWidth > target.clientWidth,
              overflowX: getComputedStyle(target).overflowX,
              viewportWidth: window.innerWidth,
              pageOverflow:
                document.documentElement.scrollWidth -
                document.documentElement.clientWidth,
            };
          },
          { title, selector },
        );

        expect(layout.text).toContain(token);
        expect(layout.viewportWidth).toBe(width);
        expect(layout.pageOverflow).toBe(0);
        expect(layout.panelOverflow).toBeLessThanOrEqual(0);
        expect(layout.panelFitsClip).toBe(true);
        expect(layout.targetFitsClip).toBe(true);
        if (scrolls) {
          expect(layout.scrolls).toBe(true);
          expect(layout.overflowX).not.toBe("visible");
        } else {
          expect(layout.lineCount).toBeGreaterThan(1);
          expect(layout.textFitsClip).toBe(true);
        }

        await details.tap();
        await expect(details).toHaveAttribute("aria-expanded", "false");
      }
    }
  });

  for (const width of [1150, 320]) {
    test(`keeps numbered Markdown list markers visible in messages and expanded tool output at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 960 });
      await openConsole({ app, screen }, "/");
      await browser.evaluate(() => {
        window.sessionStorage.setItem("sandcrew.mock-numbered-lists", "true");
        return null;
      });
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
      );
      const tool = screen.getByRole("article", "Tool call: Numbered lists");
      await tool.getByRole("button", "Input and output").tap();
      await expect(
        browser
          .locator(
            '[aria-label="Tool call: Numbered lists"] .disclosure-panel .markdown ol',
          )
          .first(),
      ).toBeVisible();

      const layout = await browser.evaluate(() => {
        const message = Array.from(
          document.querySelectorAll<HTMLElement>(".chat-agent .markdown"),
        ).find((element) => element.textContent?.includes("Start at 100:"));
        const toolResult = document.querySelector<HTMLElement>(
          '[aria-label="Tool call: Numbered lists"] .disclosure-panel .markdown',
        );
        if (!message || !toolResult) {
          throw new Error("The numbered message or tool result is missing");
        }
        const canvas = document.createElement("canvas");
        const context = canvas.getContext("2d");
        if (!context) throw new Error("Canvas context is unavailable");
        const markerWidth = (item: Element, text: string) => {
          const style = getComputedStyle(item);
          context.font = `${style.fontStyle} ${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
          return context.measureText(text).width;
        };
        const clipBounds = (element: Element) => {
          let left = 0;
          let right = window.innerWidth;
          for (
            let ancestor = element.parentElement;
            ancestor !== null;
            ancestor = ancestor.parentElement
          ) {
            const style = getComputedStyle(ancestor);
            if (style.overflowX !== "visible") {
              const rect = ancestor.getBoundingClientRect();
              left = Math.max(left, rect.left);
              right = Math.min(right, rect.right);
            }
          }
          return { left, right };
        };
        return [
          { scope: "message", root: message },
          { scope: "tool", root: toolResult },
        ].map(({ scope, root }) => ({
          scope,
          lists: Array.from(root.querySelectorAll("ol")).map((list) => {
            const start = Number(list.getAttribute("start") ?? "1");
            const items = Array.from(list.children).filter(
              (child): child is HTMLElement => child.tagName === "LI",
            );
            return {
              start,
              items: items.map((item, index) => {
                const number = start + index;
                const inside =
                  getComputedStyle(list).listStylePosition === "inside";
                const width = markerWidth(item, `${number}. `);
                const bounds = item.getBoundingClientRect();
                const markerLeft = inside ? bounds.left : bounds.left - width;
                const clip = clipBounds(item);
                return {
                  number,
                  markerLeft,
                  markerRight: markerLeft + width,
                  clipLeft: clip.left,
                  clipRight: clip.right,
                };
              }),
            };
          }),
        }));
      });

      expect(layout.map(({ scope }) => scope)).toEqual(["message", "tool"]);
      for (const { lists } of layout) {
        expect(lists.map(({ start }) => start)).toEqual([100, 12345678, 1]);
        expect(
          lists.flatMap(({ items }) => items.map(({ number }) => number)),
        ).toEqual([100, 101, 12345678, 12345679, 1, 2]);
        for (const { items } of lists) {
          for (const item of items) {
            expect(item.markerLeft).toBeGreaterThanOrEqual(item.clipLeft);
            expect(item.markerRight).toBeLessThanOrEqual(item.clipRight);
          }
        }
      }
    });
  }

  for (const width of [1280, 360]) {
    test(`underlines Markdown links in paragraphs, tight list items and table cells at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 960 });
      await openConsole({ app, screen }, "/");
      await browser.evaluate(() => {
        window.sessionStorage.setItem("sandcrew.mock-inline-links", "true");
        return null;
      });
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
      );
      await expect(
        browser.locator(
          '.chat-agent .markdown p a:has-text("the setup guide")',
        ),
      ).toBeVisible();
      await browser.mouse.move(0, 0);
      const links = await browser.evaluate(() => {
        const message = Array.from(
          document.querySelectorAll<HTMLElement>(".chat-agent .markdown"),
        ).find((element) =>
          element.textContent?.includes(
            "Read the setup guide before you start.",
          ),
        );
        if (!message) throw new Error("The inline-link message is missing");
        const pick = (selector: string) => {
          const link = message.querySelector<HTMLAnchorElement>(selector);
          if (!link) throw new Error(`Missing link in ${selector}`);
          const style = getComputedStyle(link);
          return {
            text: link.textContent,
            decoration: style.textDecorationLine,
            hovered: link.matches(":hover"),
          };
        };
        return {
          paragraph: pick("p a"),
          listItem: pick("li > a"),
          tableCell: pick("td a"),
        };
      });
      for (const [place, link] of Object.entries(links)) {
        expect(link.text, place).toBe("the setup guide");
        expect(link.hovered, place).toBe(false);
        expect(link.decoration, place).toBe("underline");
      }
    });
  }

  test("shows line ending changes and final newline edits in tool diffs", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1280, height: 1280 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const tool = screen.getByRole("article", "Tool call: Edit line endings");
    await expect(tool.getByText("Final newline added").first()).toBeVisible();
    await expect(tool.getByText("Line endings changed").first()).toBeVisible();
    await expect(tool.getByText("Final newline removed")).toBeVisible();
    const readDiffs = (title: string) =>
      browser.evaluate(
        (title) =>
          Array.from(
            document.querySelectorAll(
              `[aria-label="Tool call: ${title}"] .diff`,
            ),
            (figure) => ({
              path: figure.querySelector("figcaption")?.textContent ?? "",
              lines: Array.from(figure.querySelectorAll(".diff-line"), (line) =>
                line.textContent.trim(),
              ),
              notes: Array.from(
                figure.querySelectorAll("p"),
                (note) => note.textContent,
              ),
            }),
          ),
        title,
      );

    expect(await readDiffs("Edit line endings")).toEqual([
      { path: "added.txt", lines: ["hello"], notes: ["Final newline added"] },
      {
        path: "removed.txt",
        lines: ["hello"],
        notes: ["Final newline removed"],
      },
      { path: "equal.txt", lines: ["hello"], notes: [] },
      {
        path: "normalized.txt",
        lines: ["hello"],
        notes: ["Line endings changed"],
      },
      {
        path: "mixed.txt",
        lines: ["hello", "world"],
        notes: ["Line endings changed"],
      },
      {
        path: "style-and-final.txt",
        lines: ["hello", "world"],
        notes: ["Line endings changed", "Final newline added"],
      },
      { path: "blank.txt", lines: ["hello", "+"], notes: [] },
      { path: "new.txt (new file)", lines: ["+ hello"], notes: [] },
    ]);
    expect(await readDiffs("Edit upload_test.go")).toEqual([
      {
        path: "uploader/upload_test.go",
        lines: [
          "func TestUpload(t *testing.T) {",
          "- \ttime.Sleep(time.Second)",
          "+ \twaitForRetry(t)",
          "}",
        ],
        notes: [],
      },
    ]);

    await tool.scrollIntoView();
    await app.screenshot("tool-diff-line-endings");
  });

  test("shows and copies raw transcript payloads as supplied", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const update = UNKNOWN_UPDATE_JSON;
    await screen.getByRole("button", "Agent update: usage_update").tap();
    await expect(screen.getByText(update, { exact: true })).toBeVisible();
    await app.screenshot("raw-transcript-update");

    await browser.evaluate(() => {
      const payload = document.querySelector(".chat-unknown .raw-json code");
      if (!payload) throw new Error("Raw update not found");
      const range = document.createRange();
      range.selectNodeContents(payload);
      const selection = window.getSelection();
      selection?.removeAllRanges();
      selection?.addRange(range);
      return null;
    });
    await browser.keyboard.press("ControlOrMeta+C");
    const message = screen.getByLabel("Message");
    await message.tap();
    await browser.keyboard.press("ControlOrMeta+V");
    await expect(message).toHaveValue(update);

    const clone = screen.getByRole(
      "article",
      "Tool call: git clone https://github.com/example/uploader",
    );
    await clone.getByRole("button", "Input and output").tap();
    await expect(
      clone.getByText('{"exitCode":0,"stdout":"Cloning into uploader..."}', {
        exact: true,
      }),
    ).toBeVisible();

    const edit = screen.getByRole("article", "Tool call: Edit upload_test.go");
    await edit.getByRole("button", "Input and output").tap();
    await expect(
      edit.getByText('{"result":<em>File saved</em>}', { exact: true }),
    ).toBeVisible();
    await app.screenshot("raw-transcript-malformed-tool-output");
  });

  for (const [title, toolTitle, output, screenshot] of [
    [
      "shows raw output from an initial full tool call",
      "Check the retry wait",
      '{"result":"Retry wait added"}',
      "initial-tool-output",
    ],
    [
      "replaces earlier raw output when a full tool call supplies output",
      "Format the upload test",
      '{"result":"Formatting completed"}',
      "replacement-tool-output",
    ],
  ] as const) {
    test(title, async ({ app, browser, screen }) => {
      await browser.emulateMedia({ reducedMotion: "reduce" });
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
      );

      const tool = screen.getByRole("article", `Tool call: ${toolTitle}`);
      await tool.getByRole("button", "Input and output").tap();

      await expect(tool.getByText("Output", { exact: true })).toBeVisible();
      const rawOutput = tool.getByText(output, { exact: true });
      await expect(rawOutput).toBeVisible();
      await rawOutput.scrollIntoView();
      await app.screenshot(screenshot);
    });
  }

  test("keeps earlier raw output when a full tool call omits output and shows a later update", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const tool = screen.getByRole("article", "Tool call: go test ./...");
    // Center the output so the chat composer does not cover it in screenshots.
    const centerOutput = () =>
      browser.evaluate(() => {
        document
          .querySelector(
            '[aria-label="Tool call: go test ./..."] .raw-json:last-child',
          )
          ?.scrollIntoView({ block: "center", behavior: "instant" });
        return null;
      });
    await tool.getByRole("button", "Input and output").tap();

    await expect(tool.getByText("Output", { exact: true })).toBeVisible();
    const retainedOutput = tool.getByText(
      '{"result":"Waiting for permission"}',
      {
        exact: true,
      },
    );
    await expect(retainedOutput).toBeVisible();
    await centerOutput();
    await app.screenshot("retained-tool-output");

    const request = screen.getByRole(
      "article",
      "Permission request for go test ./...",
    );
    await request.getByRole("button", "Allow once").tap();

    const updatedOutput = tool.getByText('{"exitCode":0}', { exact: true });
    await expect(updatedOutput).toBeVisible();
    await centerOutput();
    await app.screenshot("updated-tool-output");
  });

  test("answers a permission request and shows the agent's reply", async ({
    app,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const request = screen.getByRole(
      "article",
      "Permission request for go test ./...",
    );
    await expect(request).toBeVisible();
    await request.getByRole("button", "Allow once").tap();

    await expect(screen.getByText("The command finished.")).toBeVisible();
    await expect(request).toContainText("Answer: Allow once");
    await app.screenshot("chat-view");
  });

  test("wraps a long permission choice within its card at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const longOption = "p".repeat(240);
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const request = screen.getByRole(
      "article",
      "Permission request for go test ./...",
    );
    await expect(request).toBeVisible();
    await browser.evaluate((label) => {
      const button = document.querySelector<HTMLButtonElement>(
        ".chat-permission-options .dui-button",
      )!;
      if (!button) throw new Error("Permission option button was not rendered");
      button.textContent = label;
      return null;
    }, longOption);

    const layout = await browser.evaluate((label) => {
      const button = document.querySelector<HTMLButtonElement>(
        ".chat-permission-options .dui-button",
      )!;
      const card = button.closest<HTMLElement>(".chat-permission")!;
      const range = document.createRange();
      range.selectNodeContents(button);
      const lines = Array.from(range.getClientRects());
      const buttonBounds = button.getBoundingClientRect();
      const cardBounds = card.getBoundingClientRect();
      return {
        labelMatches: button.textContent === label,
        lineCount: new Set(lines.map((line) => line.top)).size,
        textFitsButton: lines.every(
          (line) =>
            line.left >= buttonBounds.left && line.right <= buttonBounds.right,
        ),
        buttonFitsCard:
          buttonBounds.left >= cardBounds.left &&
          buttonBounds.right <= cardBounds.right,
        cardFitsViewport:
          cardBounds.right <= document.documentElement.clientWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      };
    }, longOption);

    expect(layout.labelMatches).toBe(true);
    expect(layout.lineCount).toBeGreaterThan(1);
    expect(layout.textFitsButton).toBe(true);
    expect(layout.buttonFitsCard).toBe(true);
    expect(layout.cardFitsViewport).toBe(true);
    expect(layout.pageOverflow).toBe(0);
  });

  test("wraps a long unknown mode identifier in a mode change divider at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const longModeId = "m".repeat(240);
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await browser.setViewport({ width: 320, height: 960 });
    await browser.addInitScript((modeId) => {
      window.sessionStorage.setItem("sandcrew.mock-long-mode-id", modeId);
    }, longModeId);
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const divider = screen.getByText(
      `Mode: ${longModeId} · Ask before tools run`,
      { exact: true },
    );
    await expect(divider).toBeVisible();

    const layout = await browser.evaluate((identifier) => {
      const element = Array.from(
        document.querySelectorAll<HTMLElement>(".chat-divider"),
      ).find((item) => item.textContent?.includes(identifier));
      const transcript = element?.closest<HTMLElement>("section.chat");
      if (!element || !transcript) {
        throw new Error("The mode change divider is not rendered");
      }
      const range = document.createRange();
      range.selectNodeContents(element);
      const lines = Array.from(range.getClientRects());
      const bounds = element.getBoundingClientRect();
      const transcriptBounds = transcript.getBoundingClientRect();
      return {
        dividerText: element.textContent,
        lineCount: new Set(lines.map((line) => line.top)).size,
        textFitsDivider: lines.every(
          (line) =>
            line.left >= bounds.left - 0.5 && line.right <= bounds.right + 0.5,
        ),
        dividerFitsTranscript:
          bounds.left >= transcriptBounds.left - 0.5 &&
          bounds.right <= transcriptBounds.right + 0.5,
        transcriptOverflow: transcript.scrollWidth - transcript.clientWidth,
        viewportWidth: window.innerWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      };
    }, longModeId);

    expect(layout.dividerText).toBe(
      `Mode: ${longModeId} · Ask before tools run`,
    );
    expect(layout.lineCount).toBeGreaterThan(1);
    expect(layout.textFitsDivider).toBe(true);
    expect(layout.dividerFitsTranscript).toBe(true);
    expect(layout.transcriptOverflow).toBeLessThanOrEqual(0);
    expect(layout.viewportWidth).toBe(320);
    expect(layout.pageOverflow).toBe(0);

    await divider.scrollIntoView();
    await app.screenshot("chat-mode-divider-320px");
  });

  for (const width of [320, 375]) {
    test(`wraps a long mode name and a completed permission answer at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      const longPayload = "LongPayload".repeat(18);
      await browser.emulateMedia({ reducedMotion: "reduce" });
      await browser.setViewport({ width, height: 960 });
      await browser.addInitScript((payload) => {
        window.sessionStorage.setItem("sandcrew.mock-long-mode-name", payload);
        window.sessionStorage.setItem(
          "sandcrew.mock-long-permission-option",
          payload,
        );
      }, longPayload);
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
      );
      const divider = screen.getByText(
        `Mode: ${longPayload} · Ask before tools run`,
        { exact: true },
      );
      await expect(divider).toBeVisible();
      const request = screen.getByRole("article", {
        name: "Permission request for git clone https://github.com/example/uploader",
      });
      await expect(request).toBeVisible();
      await expect(request).toContainText(`Answer: ${longPayload}`);

      const layout = await browser.evaluate((payload) => {
        const divider = Array.from(
          document.querySelectorAll<HTMLElement>(".chat-divider"),
        ).find((item) => item.textContent?.includes(payload));
        const card = Array.from(
          document.querySelectorAll<HTMLElement>(".chat-permission"),
        ).find((item) => item.textContent?.includes(payload));
        const answer = card
          ? Array.from(card.querySelectorAll<HTMLElement>("p")).find((item) =>
              item.textContent?.includes(payload),
            )
          : undefined;
        const transcript = (divider ?? card)?.closest<HTMLElement>(
          "section.chat",
        );
        if (!divider || !card || !answer || !transcript) {
          throw new Error(
            "The mode change divider or completed permission answer is not rendered",
          );
        }
        const measure = (element: HTMLElement) => {
          const range = document.createRange();
          range.selectNodeContents(element);
          const lines = Array.from(range.getClientRects());
          const bounds = element.getBoundingClientRect();
          return {
            lineCount: new Set(lines.map((line) => line.top)).size,
            textFits: lines.every(
              (line) =>
                line.left >= bounds.left - 0.5 &&
                line.right <= bounds.right + 0.5,
            ),
            fitsTranscript:
              bounds.left >= transcript.getBoundingClientRect().left - 0.5 &&
              bounds.right <= transcript.getBoundingClientRect().right + 0.5,
          };
        };
        return {
          divider: measure(divider),
          answer: measure(answer),
          transcriptOverflow: transcript.scrollWidth - transcript.clientWidth,
          viewportWidth: window.innerWidth,
          pageOverflow:
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth,
        };
      }, longPayload);

      expect(layout.divider.lineCount).toBeGreaterThan(1);
      expect(layout.divider.textFits).toBe(true);
      expect(layout.divider.fitsTranscript).toBe(true);
      expect(layout.answer.lineCount).toBeGreaterThan(1);
      expect(layout.answer.textFits).toBe(true);
      expect(layout.answer.fitsTranscript).toBe(true);
      expect(layout.transcriptOverflow).toBeLessThanOrEqual(0);
      expect(layout.viewportWidth).toBe(width);
      expect(layout.pageOverflow).toBe(0);

      await divider.scrollIntoView();
      await app.screenshot(`chat-long-mode-and-answer-${width}px`);
    });
  }

  test("wraps a long bridge error diagnostic inside its notice at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const diagnostic = "E".repeat(240);
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    await expect(
      screen.getByText(/The agent rejected the option thought_level\./),
    ).toBeVisible();
    const rendered = await browser.evaluate((label) => {
      const paragraph =
        document.querySelector<HTMLParagraphElement>(".chat-error p");
      if (!paragraph)
        throw new Error("Bridge error paragraph was not rendered");
      paragraph.textContent = label;
      return paragraph.textContent === label;
    }, diagnostic);
    expect(rendered).toBe(true);

    const layout = await browser.evaluate((label) => {
      const notice = document.querySelector<HTMLElement>(".chat-error")!;
      const paragraph = notice.querySelector<HTMLParagraphElement>("p")!;
      const range = document.createRange();
      range.selectNodeContents(paragraph);
      const lines = Array.from(range.getClientRects());
      const noticeBounds = notice.getBoundingClientRect();
      return {
        textMatches: paragraph.textContent === label,
        lineCount: new Set(lines.map((line) => line.top)).size,
        textFitsNotice: lines.every(
          (line) =>
            line.left >= noticeBounds.left && line.right <= noticeBounds.right,
        ),
        noticeFitsViewport:
          noticeBounds.right <= document.documentElement.clientWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      };
    }, diagnostic);

    expect(layout.textMatches).toBe(true);
    expect(layout.lineCount).toBeGreaterThan(1);
    expect(layout.textFitsNotice).toBe(true);
    expect(layout.noticeFitsViewport).toBe(true);
    expect(layout.pageOverflow).toBe(0);
    await app.screenshot("bridge-error-diagnostic-320px");
  });

  test("clears the sign-in notice after a permission retry without a session", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const transcript = screen.getByRole("region", "Transcript");
    const allow = transcript
      .getByRole("article", "Permission request for go test ./...")
      .getByRole("button", "Allow once");
    const notice = screen.getByText(
      "Your session ended. Sign in again. (unauthenticated)",
    );
    const signIn = screen.getByRole("button", "Sign in with Delino");

    await setChatActionFixture(browser, "permission-expired");
    await allow.tap();
    await expect(notice).toBeVisible();
    await expect(signIn).toBeVisible();
    await expect(transcript).toBeVisible();
    await app.screenshot("permission-sign-in-notice");

    await setChatActionFixture(browser, "permission-without-session");
    await allow.tap();
    await expect(transcript.getByText("The command finished.")).toBeVisible();
    await expect(notice).toHaveCount(0);
    await expect(signIn).toHaveCount(0);
    await app.screenshot("permission-sign-in-retry");
  });

  test("only shows a permission error on the chat visit that started it", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const allow = screen
      .getByRole("article", "Permission request for go test ./...")
      .getByRole("button", "Allow once");
    const denied = screen.getByText(
      "You do not have permission to do this. (permission_denied)",
    );
    await setChatActionFixture(browser, "hold-permission-denied");
    await allow.tap();
    await expect(allow).toHaveAttribute("aria-busy", "true");
    await screen.getByRole("link", "Sessions", { exact: true }).tap();
    await expect(
      screen.getByRole("heading", "Sessions", { level: 1 }),
    ).toBeVisible();
    await browser.evaluate(() => {
      window.history.back();
      return null;
    });
    await expect(allow).toBeVisible();

    await releaseChatAction(browser);
    await expect(denied).toHaveCount(0);
    await app.screenshot("permission-error-from-previous-visit");

    await allow.tap();
    await expect(allow).toHaveAttribute("aria-busy", "true");
    await releaseChatAction(browser);
    await expect(denied).toHaveCount(1);
    await app.screenshot("permission-error-from-current-visit");
  });

  test("rejects a generated permission using its offered options", async ({
    app,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    await screen.getByLabel("Message").fill("Request permission");
    await screen.getByRole("button", "Send").tap();

    const request = screen.getByRole(
      "article",
      "Permission request for rm -rf build",
    );
    await expect(request.getByRole("button", "Allow once")).toBeVisible();
    await expect(request.getByRole("button", "Always allow")).toHaveCount(0);
    await request.getByRole("button", "Reject").tap();
    await expect(request).toContainText("Answer: Reject");
    await expect(screen.getByText("I did not run the command.")).toBeVisible();
    await expect(
      screen
        .getByRole("article", "Permission request for go test ./...")
        .getByRole("button", "Always allow"),
    ).toBeVisible();
    await app.screenshot("rejected-generated-permission");
  });

  test("stops a pending permission request", async ({ app, screen }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const request = screen.getByRole(
      "article",
      "Permission request for go test ./...",
    );
    await expect(request.getByRole("button", "Allow once")).toBeVisible();

    await screen.getByRole("button", "Stop").tap();

    await expect(request).toContainText("The request was canceled.");
    await expect(request.getByRole("button", "Allow once")).toHaveCount(0);
    await expect(screen.getByText("Turn stopped", { exact: true })).toHaveCount(
      1,
    );
    await expect(screen.getByText("The command finished.")).toHaveCount(0);
    await app.screenshot("stopped-permission-request");
  });

  test("stops a delayed reply and completes the next turn", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    // Resolve the seeded turn before sending a new prompt.
    await screen
      .getByRole("article", "Permission request for go test ./...")
      .getByRole("button", "Allow once")
      .tap();
    const send = screen.getByRole("button", "Send");
    const message = screen.getByLabel("Message");
    await expect(send).toBeVisible();
    const normalEnds = screen.getByText("Turn ended", { exact: true });
    await expect(normalEnds).toHaveCount(2);

    await holdMockAgentStep(browser);
    await message.tap();
    await browser.keyboard.type("Delayed reply");
    await send.tap();
    await screen.getByRole("button", "Stop").tap();
    const cancelledEnds = screen.getByText("Turn stopped", { exact: true });
    await expect(cancelledEnds).toHaveCount(1);

    await releaseMockAgentStep(browser);
    await message.tap();
    await browser.keyboard.type("Next prompt");
    await send.tap();

    await expect(
      screen.getByText("I read your message: Next prompt", { exact: true }),
    ).toHaveCount(1);
    await expect(normalEnds).toHaveCount(3);
    await expect(
      screen.getByText("I read your message: Delayed reply", { exact: true }),
    ).toHaveCount(0);
    await expect(cancelledEnds).toHaveCount(1);
    await app.screenshot("stopped-delayed-reply-and-next-turn");
  });

  test("receives live replies after leaving and reopening a chat", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const sessionLink = screen.getByRole(
      "link",
      sessionLinkName("Fix the flaky upload test"),
    );
    await sessionLink.tap();
    await screen.getByLabel("Message").tap();
    await browser.keyboard.type("What changed?");
    await screen.getByRole("button", "Send").tap();

    await expect(
      screen.getByText("I read your message: What changed?"),
    ).toBeVisible();

    await screen.getByRole("link", "Sessions", { exact: true }).tap();
    await expect(screen.getByRole("list", "Sessions")).toBeVisible();
    await sessionLink.tap();
    await screen.getByLabel("Message").tap();
    await browser.keyboard.type("What should I check next?");
    await screen.getByRole("button", "Send").tap();

    await expect(
      screen.getByText("I read your message: What should I check next?"),
    ).toBeVisible();
    await app.screenshot("chat-after-reopening");
  });

  test("switches to auto-approve in the mode menu and closes it with Escape", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const transcript = screen.getByRole("region", "Transcript");
    const history = transcript.getByText(/I cloned the repository/);
    await expect(history).toBeVisible();
    await screen.getByRole("button", "Mode and model").tap();
    const dialog = screen.getByRole("dialog", "Mode and model");
    await dialog.getByRole("combobox", "Permissions").tap();
    await screen.getByRole("option", "Auto-approve").tap();
    // The selection closes its listbox, not the dialog: Escape is the only
    // dismissal under test. A dialog that the selection closes stays in the
    // accessibility tree through its exit transition, so let the listbox exit
    // finish before the visibility check.
    await settleTransitions(browser);
    await expect(dialog).toBeVisible();
    await browser.keyboard.press("Escape");

    await expect(dialog).toBeHidden();
    await expect(
      transcript.getByText("Mode: Default · Auto-approve", { exact: true }),
    ).toHaveCount(1);
    await expect(history).toBeVisible();

    // The switch answers the open request once and finishes its turn.
    const seeded = screen.getByRole(
      "article",
      "Permission request for go test ./...",
    );
    await expect(seeded).toContainText("Answer: Allow once");
    await expect(seeded.getByRole("button")).toHaveCount(0);
    await expect(
      seeded.getByText("Auto-approved", { exact: true }),
    ).toHaveCount(1);
    await expect(screen.getByText("The command finished.")).toBeVisible();
    await expect(screen.getByText("Turn ended", { exact: true })).toHaveCount(
      2,
    );
    await expect(screen.getByRole("button", "Stop")).toHaveCount(0);
    await app.screenshot("auto-approve-resolves-open-request");

    // A request without an allow option stays open, in a new request and
    // after a switch to Auto-approve.
    await screen.getByLabel("Message").fill("Request permission without allow");
    await screen.getByRole("button", "Send").tap();
    const rejectOnly = screen.getByRole(
      "article",
      "Permission request for rm -rf build",
    );
    await expect(rejectOnly.getByRole("button", "Reject")).toBeVisible();
    await expect(rejectOnly.getByRole("button", "Allow once")).toHaveCount(0);
    await screen.getByRole("button", "Mode and model").tap();
    await dialog.getByRole("combobox", "Permissions").tap();
    await screen.getByRole("option", "Ask before tools run").tap();
    await dialog.getByRole("combobox", "Permissions").tap();
    await screen.getByRole("option", "Auto-approve").tap();
    // Same guard as above: Escape is the only dismissal under test.
    await settleTransitions(browser);
    await expect(dialog).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(
      transcript.getByText("Mode: Default · Auto-approve", { exact: true }),
    ).toHaveCount(2);
    await expect(rejectOnly.getByRole("button", "Reject")).toBeVisible();
    await expect(
      rejectOnly.getByText("Auto-approved", { exact: true }),
    ).toHaveCount(0);
    await rejectOnly.getByRole("button", "Reject").tap();
    await expect(rejectOnly).toContainText("Answer: Reject");
  });

  test("drops the prompt queued behind a stopped turn", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    // Resolve the seeded turn before sending new prompts.
    await screen
      .getByRole("article", "Permission request for go test ./...")
      .getByRole("button", "Allow once")
      .tap();
    const send = screen.getByRole("button", "Send");
    const message = screen.getByLabel("Message");
    const normalEnds = screen.getByText("Turn ended", { exact: true });
    await expect(normalEnds).toHaveCount(2);

    await holdMockAgentStep(browser);
    await message.tap();
    await browser.keyboard.type("First held prompt");
    await send.tap();
    await expect(screen.getByRole("button", "Stop")).toBeVisible();
    await message.tap();
    await browser.keyboard.type("Queued prompt");
    await send.tap();
    await expect(
      screen.getByText("Queued prompt", { exact: true }),
    ).toHaveCount(0);

    await screen.getByRole("button", "Stop", { exact: true }).tap();
    const confirm = screen.getByRole("alertdialog");
    await expect(confirm).toContainText(
      "1 queued message is waiting. Stopping the active turn discards it.",
    );
    await confirm.getByRole("button", { name: "Stop and discard" }).tap();
    await expect(confirm).toBeHidden();
    // The closing confirmation keeps the page inert until its exit ends.
    await waitForDialogExit(browser);
    await expect(screen.getByText("Turn stopped", { exact: true })).toHaveCount(
      1,
    );
    await releaseMockAgentStep(browser);
    await expect(screen.getByRole("button", "Stop")).toHaveCount(0);
    await expect(
      screen.getByText("Queued prompt", { exact: true }),
    ).toHaveCount(0);
    await expect(normalEnds).toHaveCount(2);
    await app.screenshot("stopped-turn-drops-queued-prompt");

    await message.tap();
    await browser.keyboard.type("Next prompt");
    await send.tap();
    await expect(
      screen.getByText("I read your message: Next prompt", { exact: true }),
    ).toHaveCount(1);
    await expect(
      screen.getByText("I read your message: Queued prompt", { exact: true }),
    ).toHaveCount(0);
  });

  for (const [width, height] of [
    [320, 256],
    [375, 280],
    [740, 320],
    [800, 340],
  ] as const) {
    test(`keeps Resume again reachable after a failed send at ${width}x${height}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height });
      await openConsole({ app, screen }, "/");
      await browser.evaluate(() => {
        sessionStorage.setItem("sandcrew.mock-paused-empty-session", "true");
        sessionStorage.setItem(
          "sandcrew.mock-send-message-error",
          "failed_precondition",
        );
        return null;
      });
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${PAUSED_EMPTY_SESSION}`,
      );
      const resumeAgain = screen.getByRole("button", { name: "Resume again" });
      await expect(resumeAgain).toBeVisible();
      const composer = screen.getByRole("textbox", "Message", { exact: true });
      await composer.fill("Retry the resume");
      await composer.press("Control+Enter");
      await expect(browser.locator(".composer .notice")).toContainText(
        "The session cannot be resumed right now. Try again in a moment. (failed_precondition)",
      );

      const hitTest = (disableSticky: boolean) =>
        browser.evaluate((disable) => {
          const button = Array.from(
            document.querySelectorAll<HTMLButtonElement>("button"),
          ).find(
            (candidate) => candidate.textContent?.trim() === "Resume again",
          );
          const form = document.querySelector<HTMLElement>(".composer");
          if (!button || !form) return { offsets: 0, full: 0 };
          const previous = form.style.position;
          if (disable) form.style.position = "static";
          const restore = window.scrollY;
          const max = Math.max(
            0,
            document.documentElement.scrollHeight -
              document.documentElement.clientHeight,
          );
          let offsets = 0;
          let full = 0;
          for (let y = 0; y <= max; y += 1) {
            window.scrollTo(0, y);
            const rect = button.getBoundingClientRect();
            const x = rect.left + rect.width / 2;
            const points = [
              [x, rect.top + 1],
              [x, rect.top + rect.height / 2],
              [x, rect.bottom - 1],
            ] as const;
            const hits = points.filter(([px, py]) => {
              const element = document.elementFromPoint(px, py);
              return element !== null && button.contains(element);
            });
            if (hits.length > 0) offsets += 1;
            if (hits.length === points.length) full += 1;
          }
          window.scrollTo(0, restore);
          if (disable) form.style.position = previous;
          return { offsets, full };
        }, disableSticky);

      const fixed = await hitTest(false);
      expect(fixed.full).toBeGreaterThan(0);
      // With sticky positioning disabled locally, the same page can expose
      // the button by scrolling.
      const control = await hitTest(true);
      expect(control.full).toBeGreaterThan(0);
    });
  }

  test("resumes a paused session whose resume waited too long", async ({
    app,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${PAUSED_SESSION}`,
    );
    const banner = screen.getByRole("status", "Session state");
    await expect(banner).toContainText("The sandbox will be deleted on");
    await banner.getByRole("button", "Resume again").tap();

    await expect(banner).toBeHidden();
  });

  test("keeps Stop available after a late resume reply", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${PAUSED_SESSION}`,
    );
    await setChatActionFixture(browser, "hold-resume");
    const banner = screen.getByRole("status", "Session state");
    await banner.getByRole("button", "Resume again").tap();

    const stop = screen.getByRole("button", "Stop");
    await expect(stop).toBeVisible();
    await expect(banner).toHaveCount(0);
    await releaseChatAction(browser);
    await expect(stop).toBeVisible();
    await expect(banner).toHaveCount(0);
    await app.screenshot("running-chat-after-stale-resume-reply");
  });

  for (const { control, name } of [
    { control: "Model", name: "model option" },
    { control: "Permissions", name: "permission mode" },
  ]) {
    test(`keeps the ended session after a late ${name} reply`, async ({
      app,
      browser,
      screen,
    }) => {
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
      );
      await setChatActionFixture(browser, "hold-option-reply");
      await screen.getByRole("button", "Mode and model").tap();
      const options = screen.getByRole("dialog", "Mode and model");
      await options.getByRole("combobox", control).tap();
      // The reply to this change still shows the running session. The mock
      // ends the session first and holds the reply.
      await screen
        .getByRole("option", control === "Model" ? "Opus" : "Auto-approve")
        .tap();

      const ended = screen.getByRole("region", "Session ended");
      await expect(ended).toBeVisible();
      await releaseChatAction(browser);
      await expect(ended).toBeVisible();
      await expect(screen.getByRole("textbox", "Message")).toHaveCount(0);
      await app.screenshot(
        `ended-chat-after-late-${name.replace(" ", "-")}-reply`,
      );
    });
  }

  test("retries a paused send after its response is lost", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${PAUSED_SESSION}`,
    );
    await browser.evaluate(() => {
      sessionStorage.setItem("sandcrew.mock-drop-send-response", "true");
      return null;
    });

    const prompt = "Check the build tool version";
    const composer = screen.getByRole("textbox", "Message");
    const transcript = screen.getByRole("region", "Transcript");
    await composer.fill(prompt);
    await screen.getByRole("button", "Send and resume").tap();
    const failure = screen.getByText(
      "SandCrew is not available right now. Try again in a moment. (unavailable)",
    );
    await expect(failure).toBeVisible();
    await expect(
      transcript.getByText(`I read your message: ${prompt}`, { exact: true }),
    ).toBeVisible();

    await browser.evaluate(() => {
      sessionStorage.removeItem("sandcrew.mock-drop-send-response");
      return null;
    });
    await screen.getByRole("button", "Send", { exact: true }).tap();
    // The draft clears only after the retry succeeds, so wait for that signal
    // before asserting; starting the mutation alone already hides the failure.
    await expect(composer).toHaveValue("");
    await expect(failure).toHaveCount(0);
    await expect(transcript.getByText(prompt, { exact: true })).toHaveCount(1);
    await expect(
      transcript.getByText(`I read your message: ${prompt}`, { exact: true }),
    ).toHaveCount(1);
    await app.screenshot("paused-send-after-retry");
  });

  test("delivers two messages sent while a paused session resumes", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${PAUSED_SESSION}`,
    );

    // Hold the mock's 400 ms lifecycle timers so the resume cannot finish
    // until both sends were accepted. Without the hold, a late second send
    // would still pass after the resume completed. Leave other timers,
    // including the UI's, running normally.
    await browser.evaluate(() => {
      const timers: Window = window;
      const schedule = timers.setTimeout;
      const pending: Array<() => void> = [];
      window.addEventListener(
        "restore-mock-session-timers",
        (event) => {
          timers.setTimeout = schedule;
          const released = pending.splice(0);
          // Report how many held timers the release reached, so the test can
          // prove a waiting resume existed. The dispatch is synchronous.
          (event as CustomEvent<{ released: number }>).detail.released =
            released.length;
          released.forEach((next) => next());
        },
        { once: true },
      );
      timers.setTimeout = (callback, delay, ...args: unknown[]) => {
        if (delay === 400 && typeof callback === "function") {
          const handle = schedule(callback, 60_000, ...args);
          pending.push(() => {
            window.clearTimeout(handle);
            callback(...args);
          });
          return handle;
        }
        return schedule(callback, delay, ...args);
      };
      return null;
    });

    const first = "First prompt during resume";
    const second = "Second prompt during resume";
    const replyOf = (prompt: string) => `I read your message: ${prompt}`;
    const composer = screen.getByRole("textbox", "Message");
    const transcript = screen.getByRole("region", "Transcript");
    await composer.fill(first);
    await screen.getByRole("button", "Send and resume").tap();
    // The session is resuming and stays so while the timers are held.
    await expect(screen.getByRole("status", "Session state")).toContainText(
      "The session is resuming.",
    );
    // The composer stays available while the session resumes.
    await composer.fill(second);
    await screen.getByRole("button", "Send", { exact: true }).tap();
    // The draft clears only after the send was accepted, so release the
    // resume after that signal.
    await expect(composer).toHaveValue("");
    await expect(screen.getByRole("status", "Session state")).toContainText(
      "The session is resuming.",
    );
    // Neither prompt may reach the transcript before the resume completes:
    // both sends sit in the resume input queue.
    await expect(transcript.getByText(first, { exact: true })).toHaveCount(0);
    await expect(transcript.getByText(second, { exact: true })).toHaveCount(0);
    const released = await browser.evaluate(() => {
      const detail = { released: 0 };
      window.dispatchEvent(
        new CustomEvent("restore-mock-session-timers", { detail }),
      );
      return detail.released;
    });
    // The release must have reached a waiting resume; zero means the hold was
    // not installed or the resume had already finished.
    expect(released).toBeGreaterThan(0);

    // Both prompts and both replies arrive, each once and in order.
    await expect(
      transcript.getByText(replyOf(second), { exact: true }),
    ).toBeVisible();
    await expect(
      transcript.getByText(replyOf(first), { exact: true }),
    ).toHaveCount(1);
    await expect(transcript.getByText(first, { exact: true })).toHaveCount(1);
    await expect(transcript.getByText(second, { exact: true })).toHaveCount(1);
    const text = (await transcript.textContent()) ?? "";
    const positions = [first, replyOf(first), second, replyOf(second)].map(
      (row) => text.indexOf(row),
    );
    expect(positions.every((position) => position > -1)).toBe(true);
    expect(positions).toEqual([...positions].sort((a, b) => a - b));
    await app.screenshot("paused-two-sends-after-resume");
  });

  test("keeps the ended chat when an older running snapshot arrives", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );
    const composer = screen.getByRole("textbox", "Message", { exact: true });
    await expect(composer).toBeVisible();

    await reconnectWithSessionRefreshFixture(browser, "chat");

    const ended = screen.getByRole("region", "Session ended");
    await expect(ended).toBeVisible();
    // The console cancels the held running snapshot before the release.
    await waitForSnapshotCancellation(browser, "session");
    await releaseSessionSnapshot(browser);
    await expect(ended).toBeVisible();
    await expect(composer).toHaveCount(0);
    await app.screenshot("ended-chat-after-stale-session-refresh");
  });

  test("starts a new session from the transcript of an ended session", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ENDED_SESSION}`,
    );
    const ended = screen.getByRole("region", "Session ended");
    await expect(ended).toContainText("The agent exited.");
    await expect(
      ended.getByLabel("First message of the new session"),
    ).toBeFocused();
    await app.screenshot("ended-session-restart-focus");
    await browser.keyboard.type("Continue with the changelog");
    await browser.keyboard.press("Tab");
    await expect(
      ended.getByRole("button", "Start new session from transcript"),
    ).toBeFocused();
    await browser.keyboard.press("Enter");

    await expect(
      screen.getByText("I read your message: Continue with the changelog"),
    ).toBeVisible();
  });

  test("deletes a session after the confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    const sessionPath = `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`;
    await openConsole({ app, screen }, sessionPath);
    await expect(browser).toHaveURL(sessionPath);
    await expect(screen.getByRole("button", "Delete session")).toBeVisible();
    await screen.getByRole("button", "Delete session").tap();
    await screen
      .getByRole("alertdialog")
      .getByRole("button", "Delete session")
      .tap();

    await expect(browser).toHaveURL("/orgs/acme/sandcrew/sessions");
    await expect(screen.getByRole("list", "Sessions")).not.toContainText(
      "Fix the flaky upload test",
    );

    // The mock API lives in the page, so a full page load would seed the
    // session again. Navigate inside the running console instead.
    await browser.evaluate((path) => {
      window.history.pushState(null, "", path);
      window.dispatchEvent(new PopStateEvent("popstate"));
      return null;
    }, sessionPath);
    await expect(browser).toHaveURL(sessionPath);
    // The deleted session's own URL must now resolve to the not-found state.
    await expect(
      screen.getByText(
        "This item was not found, or you no longer have access to it. (not_found)",
      ),
    ).toBeVisible();
  });

  for (const phase of ["queued", "starting", "resuming"] as const) {
    test(`keeps a session deleted during ${phase} out of the list`, async ({
      app,
      browser,
      screen,
    }) => {
      const path = "/orgs/acme/sandcrew/sessions";
      const resuming = phase === "resuming";
      await openConsole(
        { app, screen },
        resuming ? `${path}/${PAUSED_SESSION}` : `${path}/new`,
      );

      // Hold the mock's 400 ms lifecycle timers while the browser confirms
      // deletion. Leave other timers, including the UI's, running normally.
      await browser.evaluate(() => {
        const timers: Window = window;
        const schedule = timers.setTimeout;
        const pending: Array<() => void> = [];
        window.addEventListener("release-mock-session-step", (event) => {
          const next = pending.shift();
          if (!next) return;
          event.preventDefault();
          next();
        });
        window.addEventListener(
          "restore-mock-session-timers",
          () => {
            timers.setTimeout = schedule;
            pending.splice(0).forEach((next) => next());
          },
          { once: true },
        );
        timers.setTimeout = (callback, delay, ...args: unknown[]) => {
          if (delay === 400 && typeof callback === "function") {
            const handle = schedule(callback, 60_000, ...args);
            pending.push(() => {
              window.clearTimeout(handle);
              callback(...args);
            });
            return handle;
          }
          return schedule(callback, delay, ...args);
        };
        return null;
      });

      if (resuming) {
        await screen.getByRole("button", "Resume again").tap();
        await expect(screen.getByRole("status", "Session state")).toContainText(
          "The session is resuming.",
        );
      } else {
        await screen.getByLabel("First message").fill("Delete during startup");
        await screen.getByRole("button", "Start session").tap();
        await expect(browser).toHaveURL(new RegExp(`${path}/[0-9a-f-]{36}$`));
        if (phase === "starting") {
          await browser.evaluate(() => {
            const pending = new Event("release-mock-session-step", {
              cancelable: true,
            });
            if (window.dispatchEvent(pending)) {
              throw new Error("Expected a pending mock lifecycle step");
            }
            return null;
          });
        }
      }

      const sessionPath = await browser.evaluate(
        () => window.location.pathname,
      );
      await screen.getByRole("button", "Delete session").tap();
      await screen
        .getByRole("alertdialog")
        .getByRole("button", "Delete session")
        .tap();
      await expect(browser).toHaveURL(path);
      const list = screen.getByRole("list", "Sessions");
      await expect(list).toBeVisible();
      await browser.evaluate(async () => {
        window.dispatchEvent(new Event("restore-mock-session-timers"));
        // Allow a stray startup continuation and its next step to publish.
        await new Promise((resolve) => window.setTimeout(resolve, 850));
        return null;
      });
      expect(
        await browser.evaluate(
          (href) =>
            Array.from(document.querySelectorAll("a")).some(
              (link) => link.pathname === href,
            ),
          sessionPath,
        ),
      ).toBe(false);
      await app.screenshot(`deleted-during-${phase}`);
    });
  }

  test("shows the not-found state of a deleted session", async ({
    app,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${DELETED_SESSION}`,
    );

    await expect(
      screen.getByText(
        "This item was not found, or you no longer have access to it. (not_found)",
      ),
    ).toBeVisible();
  });

  test("wraps a long title in the owner chat at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions/new");
    await screen.getByLabel("Label (optional)").tap();
    await browser.keyboard.type(LONG_LABEL);
    await screen.getByLabel("First message").tap();
    await browser.keyboard.type("Hello");
    await screen.getByRole("button", "Start session").tap();

    await expect(screen.getByRole("region", "Transcript")).toBeVisible();
    await expectWrappedChatTitle({ browser, screen });
    await app.screenshot("chat-long-title-320px");
  });

  test("wraps a long title in the metadata view at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${OTHER_LONG_LABEL_SESSION}`,
    );

    await expect(
      screen.getByText(
        "This session belongs to another member. Only its owner can read the chat.",
      ),
    ).toBeVisible();
    await expectWrappedChatTitle({ browser, screen });
    await app.screenshot("metadata-long-title-320px");
  });

  test("navigates Markdown footnotes within each message", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`;
    await openConsole({ app, screen }, path);
    const composer = screen.getByLabel("Message");
    const send = screen.getByRole("button", "Send", { exact: true });
    const labels = ["First footnote", "Second footnote"];
    for (const label of labels) {
      await composer.fill(
        `${label} reference[^note].\n\n[^note]: ${label} text.`,
      );
      await send.tap();
      await expect(
        browser.locator(`.chat-agent .markdown:has-text("${label} reference")`),
      ).toBeVisible();
    }

    for (const label of labels) {
      const message = `.chat-user .markdown:has-text("${label} reference")`;
      const reference = browser.locator(`${message} a[data-footnote-ref]`);
      const back = browser.locator(`${message} a[data-footnote-backref]`);
      const noteTarget = browser.locator(`${message} .footnotes li:target`);
      const referenceTarget = browser.locator(
        `${message} a[data-footnote-ref]:target`,
      );

      await reference.tap();
      await expect(noteTarget).toBeVisible();
      await back.tap();
      await expect(referenceTarget).toBeFocused();

      await browser.keyboard.press("Enter");
      await expect(noteTarget).toBeVisible();
      await browser.keyboard.press("Tab");
      await expect(back).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(referenceTarget).toBeFocused();
      expect(new URL(await browser.url()).pathname).toBe(path);
      await app.screenshot(
        `chat-markdown-${label.toLowerCase().replace(" ", "-")}`,
      );
    }
  });

  test("keeps the side navigation below the header as the header height changes", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 700 });
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    await expect(
      screen.getByRole("navigation", "Organization", { exact: true }),
    ).toBeVisible();
    // Scrolls a tall page and measures the stuck navigation. `wrap` forces the
    // account controls onto their own header row, as long labels do.
    const measure = (wrapped: boolean) =>
      browser.evaluate(async (wrap: boolean) => {
        const header = document.querySelector<HTMLElement>(".dui-topbar");
        const nav = document.querySelector<HTMLElement>(".sidenav");
        const links = document.querySelector<HTMLElement>(".dui-topbar-right");
        const content = nav?.nextElementSibling as HTMLElement | null;
        if (!header || !nav || !links || !content) {
          throw new Error("Layout not found");
        }
        links.style.minWidth = wrap ? "100%" : "";
        content.style.minHeight = "3000px";
        // The header height is published after a resize observation.
        const frame = () =>
          new Promise((resolve) => requestAnimationFrame(resolve));
        await frame();
        await frame();
        window.scrollTo(0, 600);
        await frame();
        const bar = header.getBoundingClientRect();
        return {
          height: bar.height,
          gap: nav.getBoundingClientRect().top - bar.bottom,
          position: getComputedStyle(nav).position,
        };
      }, wrapped);

    const oneRow = await measure(false);
    const wrapped = await measure(true);
    const unwrapped = await measure(false);
    expect(wrapped.height).toBeGreaterThan(oneRow.height);
    for (const layout of [oneRow, wrapped, unwrapped]) {
      expect(layout.position).toBe("sticky");
      expect(layout.gap).toBeGreaterThanOrEqual(0);
    }

    await browser.setViewport({ width: 760, height: 700 });
    await expect(
      screen.getByRole("button", "Open navigation menu"),
    ).toBeVisible();
    await expect(
      screen.getByRole("navigation", "Organization", { exact: true }),
    ).toBeHidden();
    await screen.getByRole("button", "Open navigation menu").tap();
    await expect(
      screen.getByRole("navigation", "Organization", { exact: true }),
    ).toBeVisible();
  });

  for (const width of [1280, 320]) {
    test(`keeps Markdown footnote jump targets below the sticky header at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      const path = `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`;
      await openConsole({ app, screen }, path);
      const composer = screen.getByLabel("Message");
      const send = screen.getByRole("button", "Send", { exact: true });
      // Text above and below the reference lets the browser scroll the target
      // to the top of the viewport, where the sticky header would cover it.
      const filler = Array.from(
        { length: 30 },
        (_, index) => `Filler line ${index}.`,
      ).join("\n\n");
      await composer.fill(
        `${filler}\n\nSticky reference[^sticky].\n\n${filler}\n\n[^sticky]: Sticky note text.`,
      );
      await send.tap();
      // The mock echoes the full message, providing space below the footnote.
      // Wait for the turn to finish so following new output cannot scroll
      // the transcript back to the end during the jump.
      await expect(
        browser.locator('.chat-agent .markdown:has-text("Sticky reference")'),
      ).toBeVisible();
      await expect(screen.getByRole("button", "Stop")).toHaveCount(0);

      const message = '.chat-user .markdown:has-text("Sticky reference")';
      const reference = browser.locator(`${message} a[data-footnote-ref]`);
      const back = browser.locator(`${message} a[data-footnote-backref]`);
      // The distance between the bottom of the header and the top of the
      // target. Negative when the header covers the target.
      const gapBelowHeader = (selector: string) =>
        browser.evaluate((targetSelector: string) => {
          const header = document.querySelector(".dui-topbar");
          const target = [...document.querySelectorAll(targetSelector)].find(
            (element) =>
              element
                .closest(".markdown")
                ?.textContent?.includes("Sticky reference"),
          );
          if (!header || !target) throw new Error("Target not found");
          return (
            target.getBoundingClientRect().top -
            header.getBoundingClientRect().bottom
          );
        }, selector);

      await reference.tap();
      await expect(
        browser.locator(`${message} .footnotes li:target`),
      ).toBeVisible();
      expect(
        await gapBelowHeader(".footnotes li:target"),
      ).toBeGreaterThanOrEqual(0);
      await app.screenshot(`chat-footnote-below-header-${width}px`);

      await back.tap();
      await expect(
        browser.locator(`${message} a[data-footnote-ref]:target`),
      ).toBeFocused();
      expect(
        await gapBelowHeader("a[data-footnote-ref]:target"),
      ).toBeGreaterThanOrEqual(0);
      await app.screenshot(`chat-footnote-reference-below-header-${width}px`);
    });
  }

  test("returns each Markdown footnote link to its own reference", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`;
    await openConsole({ app, screen }, path);
    // The second reference to `note` and the first reference to `note-2`
    // would share one generated ID without unique reference IDs.
    await screen
      .getByLabel("Message")
      .fill(
        "Collide first[^note] second[^note] third[^note-2].\n\n[^note]: Plain note.\n[^note-2]: Suffixed note.",
      );
    await screen.getByRole("button", "Send", { exact: true }).tap();
    const message = '.chat-user .markdown:has-text("Collide first")';
    await expect(
      browser.locator(`${message} .footnotes li`).first(),
    ).toBeVisible();

    const references = browser.locator(`${message} a[data-footnote-ref]`);
    const returns = browser.locator(`${message} a[data-footnote-backref]`);
    // `:has-text` is not CSS, so read the DOM by text for the ID checks.
    const ids = await browser.evaluate(() => {
      const root = [...document.querySelectorAll(".chat-user .markdown")].find(
        (element) => element.textContent?.includes("Collide first"),
      );
      const all = [...(root?.querySelectorAll("[id]") ?? [])].map(
        ({ id }) => id,
      );
      return { total: all.length, unique: new Set(all).size };
    });
    expect(ids.unique).toBe(ids.total);

    // Follow every return link in order. Each one must focus its own
    // reference, which is the reference with the same position in the text.
    for (const index of [0, 1, 2]) {
      await references.nth(index).tap();
      await returns.nth(index).tap();
      await expect(references.nth(index)).toBeFocused();
    }
  });

  test("localizes Markdown footnote labels when the language changes", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`;
    await openConsole({ app, screen }, path);
    await screen
      .getByLabel("Message")
      .fill("Twice[^note] and again[^note].\n\n[^note]: Note text.");
    await screen.getByRole("button", "Send", { exact: true }).tap();
    const message = '.chat-user .markdown:has-text("Twice")';
    // `:has-text` is a locator extension, not CSS, so read the DOM by text.
    const labels = () =>
      browser.evaluate(() => {
        const root = [
          ...document.querySelectorAll(".chat-user .markdown"),
        ].find((element) => element.textContent?.includes("Twice"));
        return {
          heading: root?.querySelector(".footnotes h3")?.textContent ?? null,
          backLinks: [
            ...(root?.querySelectorAll("a[data-footnote-backref]") ?? []),
          ].map((link) => link.getAttribute("aria-label")),
        };
      });
    await expect(browser.locator(`${message} .footnotes h3`)).toBeVisible();
    expect(await labels()).toEqual({
      heading: "Footnotes",
      backLinks: ["Back to reference 1", "Back to reference 1, occurrence 2"],
    });

    await screen.getByRole("combobox", en["common.language"]).tap();
    await screen.getByRole("option", "한국어").tap();
    await expect(
      screen.getByRole("combobox", ko["common.language"]),
    ).toBeEnabled();
    expect(await labels()).toEqual({
      heading: ko["chat.footnotes.label"],
      backLinks: ["참조 1(으)로 돌아가기", "참조 1, 2번째 위치로 돌아가기"],
    });
    await app.screenshot("chat-markdown-footnote-korean");
  });

  for (const width of [320, 1280]) {
    test(`fits a wide Markdown image at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      const imageUrl = new URL("/wide-chat-image.svg", app.baseUrl).href;
      await browser.route(imageUrl, async (route) => {
        await route.fulfill({
          contentType: "image/svg+xml",
          body: '<svg xmlns="http://www.w3.org/2000/svg" width="1600" height="400"><rect width="1600" height="400" fill="steelblue"/><circle cx="800" cy="200" r="140" fill="white"/></svg>',
        });
      });
      await browser.setViewport({ width, height: 720 });
      await openConsole(
        { app, screen },
        `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
      );
      await screen.getByLabel("Message").tap();
      await browser.keyboard.type(`![Wide image fixture](${imageUrl})`);
      await screen.getByRole("button", "Send").tap();

      const imageSelector = '.chat-user img[alt="Wide image fixture"]';
      await expect
        .poll(() =>
          browser.evaluate(
            (selector) =>
              document.querySelector<HTMLImageElement>(selector)
                ?.naturalWidth ?? 0,
            imageSelector,
          ),
        )
        .toBe(1600);
      const layout = await browser.evaluate((selector) => {
        const image = document.querySelector<HTMLImageElement>(selector);
        const message = image?.closest(".markdown");
        if (!image || !message) throw new Error("Markdown image is missing");

        image.scrollIntoView({ block: "center", behavior: "instant" });
        const imageBounds = image.getBoundingClientRect();
        const messageBounds = message.getBoundingClientRect();
        return {
          imageWidth: imageBounds.width,
          aspectRatio: imageBounds.width / imageBounds.height,
          fitsMessage:
            imageBounds.left >= messageBounds.left &&
            imageBounds.right <= messageBounds.right,
          overflow:
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth,
        };
      }, imageSelector);

      expect(layout.fitsMessage).toBe(true);
      expect(layout.imageWidth).toBeGreaterThan(0);
      expect(layout.aspectRatio).toBeCloseTo(4, 2);
      expect(layout.overflow).toBeLessThanOrEqual(0);
      await app.screenshot(`chat-markdown-image-${width}px`);

      const request = screen.getByRole(
        "article",
        "Permission request for go test ./...",
      );
      await request.getByRole("button", "Allow once").tap();
      await expect(request).toContainText("Answer: Allow once");
    });
  }

  test("wraps a long tool diff caption at 320 px and keeps code scrolling", async ({
    app,
    browser,
    screen,
  }) => {
    const longName = `${"a".repeat(116)}.txt`;
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const tool = screen.getByRole("article", "Tool call: Edit long diff path");
    await expect(tool.getByText(longName, { exact: true })).toBeVisible();

    const layout = await browser.evaluate((name) => {
      const article = document.querySelector(
        '[aria-label="Tool call: Edit long diff path"]',
      );
      const figure = article?.querySelector(".diff");
      const caption = figure?.querySelector("figcaption");
      const code = figure?.querySelector(".code-block");
      if (!article || !figure || !caption || !code) {
        throw new Error("The long diff caption is not rendered");
      }
      const range = document.createRange();
      range.selectNodeContents(caption);
      const lines = Array.from(range.getClientRects());
      const card = article.getBoundingClientRect();
      const captionBounds = caption.getBoundingClientRect();
      return {
        captionText: caption.textContent,
        captionLineCount: new Set(lines.map((line) => line.top)).size,
        captionFits:
          captionBounds.left >= card.left - 0.5 &&
          captionBounds.right <= card.right + 0.5 &&
          lines.every(
            (line) =>
              line.left >= captionBounds.left - 0.5 &&
              line.right <= captionBounds.right + 0.5,
          ),
        codeScrolls: code.scrollWidth > code.clientWidth,
        codeFits: code.getBoundingClientRect().right <= card.right + 0.5,
        viewportWidth: window.innerWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
        nameLength: name.length,
      };
    }, longName);

    expect(layout.nameLength).toBeGreaterThanOrEqual(100);
    expect(layout.captionText).toBe(longName);
    expect(layout.captionLineCount).toBeGreaterThan(1);
    expect(layout.captionFits).toBe(true);
    expect(layout.codeScrolls).toBe(true);
    expect(layout.codeFits).toBe(true);
    expect(layout.viewportWidth).toBe(320);
    expect(layout.pageOverflow).toBe(0);

    await tool.scrollIntoView();
    await app.screenshot("chat-tool-diff-caption-320px");
  });

  test("wraps tool locations and plan entries at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const longPath =
      "uploader/internal/integration/storage/retry/scenarios/concurrentmultipartuploadretrytiming_test.go";
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await browser.setViewport({ width: 320, height: 720 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const tool = screen.getByRole("article", "Tool call: Edit upload_test.go");
    await tool.getByRole("button", "Input and output").tap();
    await expect(
      tool.getByText(`${longPath}:12`, { exact: true }),
    ).toBeVisible();
    await expect(
      tool.getByText("uploader/upload_test.go:12", { exact: true }),
    ).toBeVisible();

    const plan = screen.getByRole("article", "Plan", { exact: true });
    const shortEntry = plan.getByRole("listitem").first();
    const longEntry = plan.getByRole("listitem").nth(1);
    await expect(shortEntry).toContainText("Clone the repository");
    await expect(longEntry).toContainText(`Fix the race in ${longPath}`);

    const layout = await browser.evaluate((path) => {
      function measureRows(selector: string) {
        return Array.from(document.querySelectorAll(selector), (row) => {
          const range = document.createRange();
          range.selectNodeContents(row);
          const bounds = row.getBoundingClientRect();
          const lines = Array.from(range.getClientRects());
          return {
            containsLongPath: row.textContent?.includes(path),
            lineCount: new Set(lines.map((line) => line.top)).size,
            textFits: lines.every(
              (line) => line.left >= bounds.left && line.right <= bounds.right,
            ),
          };
        });
      }
      return {
        viewportWidth: window.innerWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
        tool: measureRows(".chat-tool-locations li"),
        plan: measureRows(".chat-plan li"),
      };
    }, longPath);

    for (const rows of [layout.tool, layout.plan]) {
      expect(
        rows.some((row) => row.containsLongPath && row.lineCount > 1),
      ).toBe(true);
      expect(
        rows.some((row) => !row.containsLongPath && row.lineCount > 0),
      ).toBe(true);
      expect(rows.every((row) => row.lineCount > 0 && row.textFits)).toBe(true);
    }
    expect(layout.viewportWidth).toBe(320);
    expect(layout.pageOverflow).toBe(0);

    await tool.getByText(`${longPath}:12`, { exact: true }).scrollIntoView();
    await app.screenshot("chat-tool-locations-320px");
    await longEntry.scrollIntoView();
    await app.screenshot("chat-plan-320px");
  });

  test("preserves consecutive spaces in diff paths and tool locations", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await openConsole({ app, screen }, "/");
    await browser.evaluate(() => {
      window.sessionStorage.setItem("sandcrew.mock-spaced-paths", "true");
      return null;
    });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const tool = screen.getByRole("article", "Tool call: Edit spaced paths");
    await tool.getByRole("button", "Input and output").tap();

    for (const width of [1150, 320]) {
      await browser.setViewport({ width, height: 960 });
      const layout = await browser.evaluate(async () => {
        await new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        );
        const article = document.querySelector(
          '[aria-label="Tool call: Edit spaced paths"]',
        );
        if (!article) throw new Error("The spaced-path tool is not rendered");
        const inspect = (element: Element) => {
          const range = document.createRange();
          range.selectNodeContents(element);
          const selection = window.getSelection();
          selection?.removeAllRanges();
          selection?.addRange(range);
          const selected = selection?.toString() ?? "";
          selection?.removeAllRanges();
          return {
            innerText: (element as HTMLElement).innerText,
            selected,
            width: element.getBoundingClientRect().width,
            whiteSpace: getComputedStyle(element).whiteSpace,
          };
        };
        return {
          captions: Array.from(
            article.querySelectorAll(".diff figcaption code"),
            inspect,
          ),
          locations: Array.from(
            article.querySelectorAll(".chat-tool-locations code"),
            inspect,
          ),
          viewportWidth: window.innerWidth,
          pageOverflow:
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth,
        };
      });

      expect(layout.viewportWidth).toBe(width);
      expect(layout.pageOverflow).toBe(0);
      const expected = ["report a.md", "report  a.md"];
      expect(layout.captions.map((item) => item.innerText)).toEqual(expected);
      expect(layout.captions.map((item) => item.selected)).toEqual(expected);
      expect(layout.locations.map((item) => item.innerText)).toEqual([
        "report a.md:7",
        "report  a.md:7",
      ]);
      expect(layout.locations.map((item) => item.selected)).toEqual([
        "report a.md:7",
        "report  a.md:7",
      ]);
      for (const item of [...layout.captions, ...layout.locations]) {
        expect(item.whiteSpace).toBe("pre-wrap");
      }
      expect(layout.captions[1]!.width).toBeGreaterThan(
        layout.captions[0]!.width,
      );
      expect(layout.locations[1]!.width).toBeGreaterThan(
        layout.locations[0]!.width,
      );
    }
  });

  test("wraps a long word in an expanded thought at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const longWord = "W".repeat(256);
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const thought = screen.getByRole("button", "Thought");
    await expect(thought).toHaveAttribute("aria-expanded", "false");
    await thought.tap();
    await expect(thought).toHaveAttribute("aria-expanded", "true");
    await expect(screen.getByText(longWord, { exact: true })).toBeVisible();

    const layout = await browser.evaluate((word) => {
      const root = document.querySelector(".chat-thought")!;
      const panel = root.querySelector(".disclosure-panel")!;
      const paragraph = Array.from(panel.querySelectorAll("p")).find((p) =>
        p.textContent?.includes(word),
      )!;
      const range = document.createRange();
      range.selectNodeContents(paragraph);
      const lines = Array.from(range.getClientRects());
      const bounds = root.getBoundingClientRect();
      return {
        viewportWidth: window.innerWidth,
        contentWidth: document.documentElement.clientWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
        panelOverflow: panel.scrollWidth - panel.clientWidth,
        rootOverflow: root.scrollWidth - root.clientWidth,
        lineCount: new Set(lines.map((line) => line.top)).size,
        textFits: lines.every(
          (line) => line.left >= bounds.left && line.right <= bounds.right,
        ),
        right: bounds.right,
      };
    }, longWord);

    expect(layout.lineCount).toBeGreaterThan(1);
    expect(layout.textFits).toBe(true);
    expect(layout.panelOverflow).toBeLessThanOrEqual(0);
    expect(layout.rootOverflow).toBeLessThanOrEqual(0);
    expect(layout.viewportWidth).toBe(320);
    expect(layout.right).toBeLessThanOrEqual(layout.contentWidth);
    expect(layout.pageOverflow).toBe(0);

    await thought.scrollIntoView();
    await app.screenshot("chat-thought-320px");
    await thought.tap();
    await expect(thought).toHaveAttribute("aria-expanded", "false");
  });

  test("scrolls a long unknown update payload inside its panel at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await browser.setViewport({ width: 320, height: 960 });
    await openConsole(
      { app, screen },
      `/orgs/acme/sandcrew/sessions/${ACTIVE_SESSION}`,
    );

    const update = screen.getByRole("button", {
      name: "Agent update: usage_update",
    });
    await expect(update).toHaveAttribute("aria-expanded", "false");
    await update.tap();
    await expect(update).toHaveAttribute("aria-expanded", "true");
    await expect(
      screen.getByText(UNKNOWN_UPDATE_JSON, { exact: true }),
    ).toBeVisible();

    const layout = await browser.evaluate(() => {
      const root = document.querySelector(".chat-unknown");
      const panel = root?.querySelector(".disclosure-panel");
      const code = panel?.querySelector(".raw-json .code-block");
      const payload = code?.querySelector("code");
      if (!root || !panel || !code || !payload) {
        throw new Error("The unknown update raw JSON is not rendered");
      }
      return {
        viewportWidth: window.innerWidth,
        contentWidth: document.documentElement.clientWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
        panelOverflow: panel.scrollWidth - panel.clientWidth,
        rootOverflow: root.scrollWidth - root.clientWidth,
        rootRight: root.getBoundingClientRect().right,
        panelRight: panel.getBoundingClientRect().right,
        codeRight: code.getBoundingClientRect().right,
        codeScrolls: code.scrollWidth > code.clientWidth,
        payloadLength: payload.textContent?.length ?? 0,
        payloadLines: (payload.textContent?.match(/\n/gu) ?? []).length,
      };
    });

    expect(layout.payloadLength).toBe(240);
    expect(layout.payloadLines).toBe(0);
    expect(layout.codeScrolls).toBe(true);
    expect(layout.codeRight).toBeLessThanOrEqual(layout.panelRight + 0.5);
    expect(layout.panelOverflow).toBeLessThanOrEqual(0);
    expect(layout.rootOverflow).toBeLessThanOrEqual(0);
    expect(layout.rootRight).toBeLessThanOrEqual(layout.contentWidth);
    expect(layout.viewportWidth).toBe(320);
    expect(layout.pageOverflow).toBe(0);

    await update.scrollIntoView();
    await app.screenshot("chat-unknown-raw-json-320px");
    await update.tap();
    await expect(update).toHaveAttribute("aria-expanded", "false");
  });
});

describe("settings", () => {
  test("saves a credential without showing its value", async ({
    app,
    browser,
    screen,
  }) => {
    await openWithSingleRowPages(
      { app, browser, screen },
      "/orgs/acme/sandcrew/settings",
    );
    await screen.getByRole("button", "Set the Claude Code credential").tap();
    await expect(screen.getByLabel("API key")).toBeFocused();
    await browser.keyboard.type("sk-ant-e2e-secret");
    await screen.getByRole("button", "Save credential").tap();

    const list = screen.getByRole("list", "Your vendor credentials");
    await expect(list).toContainText("API key · set");
    await app.screenshot("paginated-vendor-credentials");
    expect(
      await browser.evaluate(() => ({
        page: document.body.innerText.includes("sk-ant-e2e-secret"),
        storage: JSON.stringify({
          ...window.localStorage,
          ...window.sessionStorage,
        }).includes("sk-ant-e2e-secret"),
      })),
    ).toEqual({ page: false, storage: false });
  });

  test("recovers from Codex file errors in personal settings", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    await screen.getByRole("button", "Set the OpenAI Codex credential").tap();
    await expect(
      screen.getByRole("dialog", "Your OpenAI Codex credential"),
    ).toBeVisible();
    await screen.getByRole("combobox", "Kind").tap();
    await screen.getByRole("option", "Codex auth.json").tap();

    const selectFile = (
      mode: "oversized" | "unreadable" | "malformed" | "pending",
    ) =>
      browser.evaluate((selection) => {
        const input =
          document.querySelector<HTMLInputElement>("#codex-auth-json")!;
        const parts =
          selection === "malformed"
            ? ['{"account":"', new Uint8Array([0xff]), '"}']
            : [selection === "oversized" ? "{}".padEnd(65_537) : "{}"];
        const file = new File(parts, "fixture.json", {
          type: "application/json",
        });
        const read = file.arrayBuffer.bind(file);
        let reads = 0;
        file.arrayBuffer = async () => {
          reads++;
          if (selection === "unreadable") {
            throw new DOMException(
              "Synthetic read failure",
              "NotReadableError",
            );
          }
          if (selection === "pending") {
            await new Promise<void>((resolve) => {
              document.addEventListener(
                "release-fixture-read",
                () => resolve(),
                { once: true },
              );
            });
          }
          return read();
        };
        const transfer = new DataTransfer();
        transfer.items.add(file);
        input.files = transfer.files;
        input.dispatchEvent(new Event("change", { bubbles: true }));
        return reads;
      }, mode);

    const save = screen.getByRole("button", "Save credential");
    expect(await selectFile("oversized")).toBe(0);
    const oversized = screen.getByText("The file is larger than 64 KiB.");
    await expect(oversized).toBeVisible();
    await save.tap();
    await expect(oversized).toBeVisible();

    await selectFile("unreadable");
    const unreadable = screen.getByText("Could not read the file.");
    await expect(unreadable).toBeVisible();
    await save.tap();
    await expect(unreadable).toBeVisible();
    await app.screenshot("codex-read-error-personal");

    await selectFile("malformed");
    await expect(screen.getByText("Selected: fixture.json")).toBeVisible();
    await save.tap();
    const invalidJson = screen.getByText("The file is not valid JSON.");
    await expect(invalidJson).toBeVisible();
    await app.screenshot("codex-invalid-utf8-personal");

    await selectFile("pending");
    const reading = screen.getByText("Reading fixture.json…");
    await expect(reading).toBeVisible();
    await expect(save).toBeDisabled();
    const chooseFile = screen.getByText("Choose the auth.json file.");
    await expect(chooseFile).not.toBeVisible();
    await browser.evaluate(() =>
      document.dispatchEvent(new Event("release-fixture-read")),
    );
    await expect(screen.getByText("Selected: fixture.json")).toBeVisible();
    await expect(reading).not.toBeVisible();
    await expect(save).toBeEnabled();
    await app.screenshot("codex-file-ready-personal");

    await save.tap();
    await expect(
      screen.getByRole("list", "Your vendor credentials"),
    ).toContainText("Codex auth.json · set");
  });

  test("wraps a long selected Codex auth.json filename in the credential dialog at 320 and 390 px", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    await screen.getByRole("button", "Set the OpenAI Codex credential").tap();
    const dialog = screen.getByRole("dialog", "Your OpenAI Codex credential");
    await expect(dialog).toBeVisible();
    await screen.getByRole("combobox", "Kind").tap();
    await screen.getByRole("option", "Codex auth.json").tap();

    const selectFile = (name: string) =>
      browser.evaluate((filename) => {
        const input =
          document.querySelector<HTMLInputElement>("#codex-auth-json")!;
        const file = new File(["{}"], filename, {
          type: "application/json",
        });
        const transfer = new DataTransfer();
        transfer.items.add(file);
        input.files = transfer.files;
        input.dispatchEvent(new Event("change", { bubbles: true }));
        return null;
      }, name);

    await selectFile("sample.json");
    await expect(screen.getByText("Selected: sample.json")).toBeVisible();
    for (const width of [320, 390]) {
      await browser.setViewport({ width, height: 720 });
      await waitForCompactTopBar(browser);
      const shortLayout = await expectSelectedCredentialFileFits(
        browser,
        "sample.json",
        width,
      );
      expect(shortLayout.lineCount).toBe(1);
    }

    const longName = "f".repeat(208);
    await selectFile(longName);
    await expect(screen.getByText(`Selected: ${longName}`)).toBeVisible();
    for (const width of [320, 390]) {
      await browser.setViewport({ width, height: 720 });
      await waitForCompactTopBar(browser);
      const layout = await expectSelectedCredentialFileFits(
        browser,
        longName,
        width,
      );
      expect(layout.lineCount).toBeGreaterThan(1);
    }
    // The dialog stays open; do not submit the selected file.
    await expect(screen.getByRole("button", "Save credential")).toBeVisible();
  });

  test("guides a new Codex session to personal setup and preserves its draft", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandcrew/sessions/new");
    const picker = screen.getByRole("combobox", "Agent");
    const message = screen.getByLabel("First message");
    const start = screen.getByRole("button", "Start session");
    await picker.tap();
    await screen.getByRole("option", "OpenAI Codex").tap();
    await message.tap();
    await browser.keyboard.type("Keep my Codex prompt");
    const guidance = screen.getByText(
      "There is no OpenAI Codex credential for you or the organization. Add one before you start a session.",
    );
    await expect(guidance).toBeVisible();
    await expect(start).toBeDisabled();
    await app.screenshot("codex-new-session-guidance");

    await screen.getByRole("link", "Add a credential in your settings").tap();
    await expect(screen.getByText(en["credentials.notSet.none"])).toBeVisible();
    // The link left the page that it was in, so the focus is on the heading.
    expect(
      await browser.evaluate(() =>
        document.activeElement?.tagName === "H1"
          ? document.activeElement.textContent
          : (document.activeElement?.tagName ?? null),
      ),
    ).toBe("Settings");
    await app.screenshot("codex-personal-settings-guidance");
    await screen.getByRole("button", "Set the OpenAI Codex credential").tap();
    await screen.getByRole("combobox", "Kind").tap();
    await screen.getByRole("option", "Codex auth.json").tap();
    await browser.evaluate(() => {
      const input =
        document.querySelector<HTMLInputElement>("#codex-auth-json")!;
      const transfer = new DataTransfer();
      transfer.items.add(new File(["{}"], "fixture.json"));
      input.files = transfer.files;
      input.dispatchEvent(new Event("change", { bubbles: true }));
      return null;
    });
    await expect(screen.getByText("Selected: fixture.json")).toBeVisible();
    await screen.getByRole("button", "Save credential").tap();
    await expect(
      screen.getByRole("list", "Your vendor credentials"),
    ).toContainText("Codex auth.json · set");
    await waitForDialogExit(browser);
    await screen.getByRole("link", "New session").tap();
    await expect(picker).toContainText("OpenAI Codex");
    await expect(message).toHaveValue("Keep my Codex prompt");
    await expect(start).toBeEnabled();
    await start.tap();
    await expect(screen.getByRole("region", "Transcript")).toBeVisible();
  });

  test("offers only an API key for organization Codex access", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandcrew/settings/organization");
    await screen.getByRole("button", "Set the OpenAI Codex credential").tap();
    const dialog = screen.getByRole(
      "dialog",
      "Organization OpenAI Codex credential",
    );
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole("combobox", "Kind")).toHaveCount(0);
    await expect(dialog.getByLabel("API key")).toBeFocused();
    await app.screenshot("codex-organization-dialog");
    await browser.keyboard.type("fixture-organization-key");
    await dialog.getByRole("button", "Save credential").tap();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "New session").tap();
    await screen.getByRole("combobox", "Agent").tap();
    await screen.getByRole("option", "OpenAI Codex").tap();
    await screen.getByLabel("First message").tap();
    await browser.keyboard.type("Use the shared Codex key");
    await expect(screen.getByRole("button", "Start session")).toBeEnabled();
  });

  test("deletes a shared Codex API key", async ({ app, browser, screen }) => {
    await app.open("/orgs/acme/sandcrew/settings/organization");
    const set = screen.getByRole("button", "Set the OpenAI Codex credential");
    await set.tap();
    const dialog = screen.getByRole(
      "dialog",
      "Organization OpenAI Codex credential",
    );
    await expect(dialog.getByLabel("API key")).toBeFocused();
    await browser.keyboard.type("fixture-organization-key");
    await dialog.getByRole("button", "Save credential").tap();
    await waitForDialogExit(browser);
    const remove = screen.getByRole(
      "button",
      "Delete the OpenAI Codex credential",
    );
    await remove.tap();
    await expect(
      screen.getByText(en["credentials.deleteOrganizationDescription"]),
    ).toBeVisible();
    await screen.getByRole("button", "Delete credential").tap();
    await expect(set).toBeVisible();
    await expect(remove).toHaveCount(0);
  });

  test("rejects a reserved name and saves an ordinary session secret", async ({
    app,
    browser,
    screen,
  }) => {
    await openWithSingleRowPages(
      { app, browser, screen },
      "/orgs/acme/sandcrew/settings",
    );
    await screen.getByRole("button", "Add secret").tap();
    const name = screen.getByLabel("Name");
    const save = screen.getByRole("button", "Save secret");
    await expect(name).toBeFocused();
    await browser.keyboard.type("Codex_home");
    await screen.getByLabel("Value").tap();
    await browser.keyboard.type("npm-e2e-secret");
    await save.tap();
    await expect(
      screen.getByText(
        "This environment variable name is reserved. Choose a different name.",
      ),
    ).toBeVisible();
    await app.screenshot("reserved-session-secret-name");

    await name.tap();
    await name.fill("NPM_TOKEN");
    await save.tap();

    await expect(screen.getByRole("list", "Session secrets")).toContainText(
      "NPM_TOKEN",
    );
    await app.screenshot("paginated-session-secrets");
  });

  test("keeps line breaks in a session secret value", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    await screen.getByRole("button", "Add secret").tap();
    await screen.getByLabel("Name").fill("MULTILINE_TOKEN");
    await screen.getByLabel("Value").tap();
    await browser.keyboard.type("first-fixture-line\nsecond-fixture-line");
    await expect(screen.getByLabel("Value")).toHaveValue(
      "first-fixture-line\nsecond-fixture-line",
    );
    await screen.getByRole("button", "Save secret").tap();
    await waitForDialogExit(browser);
    await expect(screen.getByRole("list", "Session secrets")).toContainText(
      "MULTILINE_TOKEN",
    );
    await app.screenshot("multiline-session-secret-value");
  });

  test("wraps a maximum-length secret name beside usable actions", async ({
    app,
    browser,
    screen,
  }) => {
    const name = "W".repeat(128);
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    await screen.getByRole("button", "Add secret").tap();
    await expect(screen.getByLabel("Name")).toBeFocused();
    await browser.keyboard.type(name);
    await screen.getByLabel("Value").tap();
    await browser.keyboard.type("test-value");
    await screen.getByRole("button", "Save secret").tap();

    const list = screen.getByRole("list", "Session secrets");
    await expect(list).toContainText(name);
    for (const width of [1024, 320]) {
      await browser.setViewport({ width, height: 720 });
      expect(await browser.evaluate(measureListTitle, name)).toEqual({
        width,
        wraps: true,
        textFits: true,
        accessoriesFit: true,
      });
    }

    await list.getByRole("button", `Replace the value of ${name}`).tap();
    await expect(screen.getByRole("dialog", `Replace ${name}`)).toBeVisible();
    await browser.keyboard.press("Escape");
    await waitForDialogExit(browser);
    await list.getByRole("button", `Delete ${name}`).tap();
    await expect(
      screen.getByRole("alertdialog", `Delete ${name}?`),
    ).toBeVisible();
  });

  for (const { language, heading, action, dialog } of [
    {
      language: "English",
      heading: "Session secrets",
      action: "Add secret",
      dialog: "Add a session secret",
    },
    {
      language: "Deutsch",
      heading: "Sitzungs-Secrets",
      action: "Secret hinzufügen",
      dialog: "Sitzungs-Secret hinzufügen",
    },
  ]) {
    test(`fits the session secrets header at 320 px in ${language}`, async ({
      app,
      browser,
      screen,
    }) => {
      await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
      if (language === "Deutsch") {
        await screen.getByRole("combobox", "Language").tap();
        await screen.getByRole("option", language).tap();
      }
      await browser.setViewport({ width: 320, height: 720 });
      await waitForCompactTopBar(browser);

      const section = screen.getByRole("region", heading);
      await expect(section.getByRole("heading", heading)).toBeVisible();
      const addSecret = section.getByRole("button", action);
      await expect(addSecret).toBeVisible();
      const overflow = await browser.evaluate(() => {
        const header = document.querySelector(".section-header");
        if (!header) throw new Error("Session secrets header not found");
        return {
          // Children wider than the header box.
          inner: header.scrollWidth - header.clientWidth,
          // The header box itself extending past the viewport.
          headerRight: header.getBoundingClientRect().right,
          // Page-level horizontal overflow.
          page:
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth,
          viewport: window.innerWidth,
          // The content viewport excludes a classic scrollbar.
          contentWidth: document.documentElement.clientWidth,
        };
      });
      expect(overflow.inner).toBeLessThanOrEqual(0);
      expect(overflow.viewport).toBe(320);
      expect(overflow.headerRight).toBeLessThanOrEqual(overflow.contentWidth);
      expect(overflow.page).toBeLessThanOrEqual(0);

      await addSecret.tap();
      await expect(screen.getByRole("dialog", dialog)).toBeVisible();
    });
  }

  test("reveals the selected settings category on a compact deep link", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    // German labels push the last categories out of the 320 px strip.
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Deutsch").tap();
    await browser.setViewport({ width: 320, height: 610 });
    await openConsole(
      { app, screen },
      "/orgs/acme/sandcrew/settings?tab=notifications",
    );
    await waitForCompactTopBar(browser);

    const selected = screen.getByRole("radio", "Benachrichtigungen");
    await expect(selected).toBeChecked();
    const layout = await browser.evaluate(() => {
      const strip = document.querySelector(".tabs-toolbar");
      const item = strip?.querySelector('[role="radio"][aria-checked="true"]');
      if (!strip || !item) throw new Error("Selected category not found");
      const stripBox = strip.getBoundingClientRect();
      const itemBox = item.getBoundingClientRect();
      return {
        viewport: window.innerWidth,
        stripLeft: stripBox.left,
        stripRight: stripBox.right,
        itemLeft: itemBox.left,
        itemRight: itemBox.right,
        pageScroll: window.scrollY,
      };
    });
    expect(layout.viewport).toBe(320);
    // Sub-pixel scroll positions can leave a fraction of a pixel outside.
    expect(layout.itemLeft).toBeGreaterThanOrEqual(layout.stripLeft - 1);
    expect(layout.itemRight).toBeLessThanOrEqual(layout.stripRight + 1);
    expect(layout.pageScroll).toBe(0);
    await app.screenshot("settings-category-deep-link-320px");
  });

  for (const startWidth of [1280, 980]) {
    test(`keeps the selected settings category visible when the viewport narrows from ${startWidth} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
      // German labels push the last categories out of the 320 px strip.
      await screen.getByRole("combobox", "Language").tap();
      await screen.getByRole("option", "Deutsch").tap();
      await browser.setViewport({ width: startWidth, height: 720 });
      const selected = screen.getByRole("radio", "Benachrichtigungen");
      await selected.tap();
      await expect(selected).toBeChecked();

      const layout = () =>
        browser.evaluate(() => {
          const strip = document.querySelector(".tabs-toolbar");
          const item = strip?.querySelector(
            '[role="radio"][aria-checked="true"]',
          );
          if (!strip || !item) throw new Error("Selected category not found");
          const stripBox = strip.getBoundingClientRect();
          const itemBox = item.getBoundingClientRect();
          return {
            viewport: window.innerWidth,
            stripLeft: stripBox.left,
            stripRight: stripBox.right,
            itemLeft: itemBox.left,
            itemRight: itemBox.right,
            pageScroll: window.scrollY,
          };
        });

      await browser.setViewport({ width: 320, height: 720 });
      await waitForCompactTopBar(browser);
      const resized = await layout();
      expect(resized.viewport).toBe(320);
      // Sub-pixel scroll positions can leave a fraction of a pixel outside.
      expect(resized.itemLeft).toBeGreaterThanOrEqual(resized.stripLeft - 1);
      expect(resized.itemRight).toBeLessThanOrEqual(resized.stripRight + 1);
      expect(resized.pageScroll).toBe(0);

      await openConsole(
        { app, screen },
        "/orgs/acme/sandcrew/settings?tab=notifications",
      );
      await waitForCompactTopBar(browser);
      await expect(
        screen.getByRole("radio", "Benachrichtigungen"),
      ).toBeChecked();
      const reloaded = await layout();
      expect(reloaded.itemLeft).toBeGreaterThanOrEqual(reloaded.stripLeft - 1);
      expect(reloaded.itemRight).toBeLessThanOrEqual(reloaded.stripRight + 1);
      expect(
        Math.abs(resized.itemLeft - reloaded.itemLeft),
      ).toBeLessThanOrEqual(1);
      expect(
        Math.abs(resized.itemRight - reloaded.itemRight),
      ).toBeLessThanOrEqual(1);
    });
  }

  test("shows how to allow notifications that the browser blocks", async ({
    app,
    screen,
  }) => {
    // Headless Chromium blocks notifications unless a test grants them.
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");

    await expect(
      screen.getByText(
        "Notifications are blocked for this site. Allow them in the browser settings to turn them on.",
      ),
    ).toBeVisible();
    await expect(
      screen.getByRole("button", "Turn on notifications on this browser"),
    ).toBeHidden();
  });

  test("registers browser push, reuses the same key, and recovers after rotation", async ({
    app,
    browser,
    screen,
  }) => {
    await openWithSingleRowPages(
      { app, browser, screen },
      "/orgs/acme/sandcrew/settings",
    );
    // Stub the permission prompt and the push service. The service worker
    // registration is real.
    await browser.evaluate(() => {
      Object.defineProperty(navigator, "userAgent", {
        configurable: true,
        value:
          "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36 EdgA/120.0.0.0",
      });
      const state = window as unknown as {
        e2ePermission: NotificationPermission;
        e2ePermissionRequests: number;
        e2ePushAttempts: number;
        e2ePushRemovals: number;
      };
      state.e2ePermission = "default";
      state.e2ePermissionRequests = 0;
      state.e2ePushAttempts = 0;
      state.e2ePushRemovals = 0;
      Object.defineProperty(Notification, "permission", {
        configurable: true,
        get: () => state.e2ePermission,
      });
      Notification.requestPermission = async () => {
        state.e2ePermissionRequests++;
        state.e2ePermission = "granted";
        return "granted";
      };
      let subscription: PushSubscription | null = null;
      PushManager.prototype.getSubscription = async () => subscription;
      PushManager.prototype.subscribe = async (options) => {
        state.e2ePushAttempts++;
        const key = (options?.applicationServerKey as Uint8Array<ArrayBuffer>)
          .buffer;
        if (subscription) {
          const existingKey = new Uint8Array(
            subscription.options.applicationServerKey!,
          );
          const requestedKey = new Uint8Array(key);
          if (
            existingKey.length !== requestedKey.length ||
            existingKey.some((byte, index) => byte !== requestedKey[index])
          ) {
            throw new DOMException(
              "Push options conflict",
              "InvalidStateError",
            );
          }
          return subscription;
        }
        subscription = {
          endpoint:
            state.e2ePushRemovals === 0
              ? "https://push.example.com/send/e2e"
              : "https://rotated.push.example.com/send/e2e",
          options: { applicationServerKey: key, userVisibleOnly: true },
          getKey: (name: string) =>
            new Uint8Array(name === "auth" ? 16 : 65).buffer,
          unsubscribe: async () => {
            state.e2ePushRemovals++;
            subscription = null;
            return true;
          },
        } as PushSubscription;
        return subscription;
      };
      return null;
    });
    // Open the settings again without a page load, so they read the stubs.
    await screen.getByRole("link", "Sessions").tap();
    await screen.getByRole("link", "Settings").tap();
    const turnOn = screen.getByRole(
      "button",
      "Turn on notifications on this browser",
    );
    await expect(turnOn).toBeVisible();
    expect(
      await browser.evaluate(
        () =>
          (window as unknown as { e2ePermissionRequests: number })
            .e2ePermissionRequests,
      ),
    ).toBe(0);

    await turnOn.tap();

    const subscriptions = screen.getByRole(
      "list",
      "Notification subscriptions",
    );
    await expect(subscriptions).toContainText("https://push.example.com");
    await expect(subscriptions).toContainText("Edge on Android");
    await app.screenshot("android-edge-push-subscription");
    expect(
      await browser.evaluate(async () => {
        const registration = await navigator.serviceWorker.getRegistration("/");
        return {
          requests: (window as unknown as { e2ePermissionRequests: number })
            .e2ePermissionRequests,
          script: new URL(
            (
              registration?.installing ??
              registration?.waiting ??
              registration?.active
            )?.scriptURL ?? "about:blank",
          ).pathname,
        };
      }),
    ).toEqual({ requests: 1, script: "/sw.js" });

    await expect(turnOn).toBeEnabled();
    await turnOn.tap();
    await expect(turnOn).toBeEnabled();
    await expect(subscriptions.getByRole("listitem")).toHaveCount(1);
    await app.screenshot("mock-push-endpoint-after-two-opt-ins");

    await browser.evaluate((key) => {
      sessionStorage.setItem("sandcrew.mock-vapid-public-key", key);
      return null;
    }, "BEykwxc6FTSTaojzkvAVSmHWiSVSc_kCLZzZz4HAba_ToDEKMCt-6oP-j27asUgPnmDTIjY985HY7AgO2F-f4A8");
    await turnOn.tap();
    await expect(subscriptions).toContainText(
      "https://rotated.push.example.com",
    );
    await expect(subscriptions.getByRole("listitem")).toHaveCount(2);
    expect(
      await browser.evaluate(() => {
        const state = window as unknown as {
          e2ePushAttempts: number;
          e2ePushRemovals: number;
        };
        return {
          attempts: state.e2ePushAttempts,
          removals: state.e2ePushRemovals,
        };
      }),
    ).toEqual({ attempts: 4, removals: 1 });
    await app.screenshot("mock-push-endpoint-after-vapid-rotation");

    await app.screenshot("paginated-push-subscriptions");
    const confirmation = screen.getByRole("alertdialog");
    await subscriptions.getByRole("button").first().tap();
    await confirmation.getByRole("button", "Turn off").tap();
    await expect(confirmation).toBeHidden();
    await waitForDialogExit(browser);
    await expect(subscriptions.getByRole("listitem")).toHaveCount(1);
    await expect(subscriptions).toContainText(
      "https://rotated.push.example.com",
    );
    await app.screenshot("mock-push-endpoint-after-removal");

    await subscriptions.getByRole("button").first().tap();
    await confirmation.getByRole("button", "Turn off").tap();
    await expect(confirmation).toBeHidden();
    await waitForDialogExit(browser);
    await expect(subscriptions.getByRole("listitem")).toHaveCount(0);
    await expect(
      screen.getByText("No browsers receive notifications"),
    ).toBeVisible();
  });

  test("shows the full push subscription origin at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const origin = "https://updates.push.services.mozilla.com";
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/settings");
    // Stub the permission and the push service, as in the opt-in test.
    await browser.evaluate((endpoint) => {
      Object.defineProperty(navigator, "userAgent", {
        configurable: true,
        value:
          "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0",
      });
      Object.defineProperty(Notification, "permission", {
        configurable: true,
        value: "granted",
      });
      Notification.requestPermission = async () => "granted";
      PushManager.prototype.getSubscription = async () => null;
      PushManager.prototype.subscribe = async () =>
        ({
          endpoint,
          options: { userVisibleOnly: true },
          getKey: (name: string) =>
            new Uint8Array(name === "auth" ? 16 : 65).buffer,
          unsubscribe: async () => true,
        }) as PushSubscription;
      return null;
    }, `${origin}/send/e2e`);
    // Open the settings again without a page load, so they read the stubs.
    await screen.getByRole("link", "Sessions").tap();
    await screen.getByRole("link", "Settings").tap();

    await screen
      .getByRole("button", "Turn on notifications on this browser")
      .tap();
    const list = screen.getByRole("list", "Notification subscriptions");
    await expect(list).toContainText("Firefox on Linux");
    await expect(list).toContainText(origin);

    await browser.setViewport({ width: 320, height: 960 });
    await waitForCompactTopBar(browser);
    await list.scrollIntoView();
    const layout = await browser.evaluate((expectedOrigin) => {
      const list = document.querySelector(
        '[aria-label="Notification subscriptions"]',
      );
      const row = list?.querySelector(".list-row");
      const main = row?.querySelector(".list-main");
      const details = main?.querySelector(".notification-origin");
      if (!list || !row || !main || !details) {
        throw new Error("Subscription origin not shown in the row details");
      }
      if (!details.textContent?.includes(expectedOrigin)) {
        throw new Error("Unexpected subscription origin in the row details");
      }
      const mainBounds = main.getBoundingClientRect();
      const listBounds = list.getBoundingClientRect();
      const range = document.createRange();
      range.selectNodeContents(details);
      const lines = Array.from(range.getClientRects());
      return {
        viewport: window.innerWidth,
        pageOverflow:
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
        listOverflow: list.scrollWidth - list.clientWidth,
        mainOverflow: main.scrollWidth - main.clientWidth,
        lineCount: lines.length,
        linesInsideMain: lines.every(
          (line) =>
            line.left >= mainBounds.left - 0.5 &&
            line.right <= mainBounds.right + 0.5,
        ),
        linesInsideList: lines.every(
          (line) =>
            line.left >= listBounds.left - 0.5 &&
            line.right <= listBounds.right + 0.5,
        ),
      };
    }, origin);
    expect(layout.viewport).toBe(320);
    expect(layout.pageOverflow).toBeLessThanOrEqual(0);
    expect(layout.listOverflow).toBeLessThanOrEqual(0);
    expect(layout.mainOverflow).toBeLessThanOrEqual(0);
    expect(layout.lineCount).toBeGreaterThan(1);
    expect(layout.linesInsideMain).toBe(true);
    expect(layout.linesInsideList).toBe(true);
    await app.screenshot("push-subscription-origin-320px");

    await list
      .getByRole("button", { name: /^Turn off notifications for Firefox/ })
      .tap();
    const dialog = screen.getByRole("alertdialog");
    await expect(dialog).toContainText(origin);
    await settleTransitions(browser);
    const dialogLayout = await browser.evaluate((expectedOrigin) => {
      const dialog = document.querySelector('[role="alertdialog"]');
      const details = dialog?.querySelector(".notification-origin");
      if (!dialog || !details) {
        throw new Error("Subscription origin not shown in the confirmation");
      }
      if (!details.textContent?.includes(expectedOrigin)) {
        throw new Error("Unexpected confirmation origin");
      }
      const dialogBounds = dialog.getBoundingClientRect();
      const range = document.createRange();
      range.selectNodeContents(details);
      const lines = Array.from(range.getClientRects());
      return {
        dialogOverflow: dialog.scrollWidth - dialog.clientWidth,
        lineCount: lines.length,
        linesInsideDialog: lines.every(
          (line) =>
            line.left >= dialogBounds.left - 0.5 &&
            line.right <= dialogBounds.right + 0.5,
        ),
      };
    }, origin);
    expect(dialogLayout.dialogOverflow).toBeLessThanOrEqual(0);
    expect(dialogLayout.lineCount).toBeGreaterThan(1);
    expect(dialogLayout.linesInsideDialog).toBe(true);
    await app.screenshot("push-subscription-origin-dialog-320px");
    await dialog.getByRole("button", { name: "Cancel" }).tap();
    await waitForDialogExit(browser);
  });

  test("shows members that only owners and admins change organization settings", async ({
    app,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      "/orgs/northwind/sandcrew/settings/organization",
    );

    await expect(
      screen.getByText(
        "Only the organization's owners and admins can change its SandCrew settings.",
      ),
    ).toBeVisible();
  });

  test("wraps a 40-character runner profile name in the organization allow list at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const name = "p".repeat(40);
    await app.open("/");
    await browser.evaluate((profileName) => {
      window.sessionStorage.setItem(
        "sandcrew.mock-runner-profile-name",
        profileName,
      );
      return null;
    }, name);
    await openConsole(
      { app, screen },
      "/orgs/acme/sandcrew/settings/organization",
    );
    await browser.setViewport({ width: 320, height: 720 });
    await waitForCompactTopBar(browser);
    await expect(screen.getByRole("checkbox", name)).toBeVisible();
    await expectCheckboxLabelWraps(browser, name);
  });

  test("keeps a 40-character runner profile name and the French management link inside the organization settings card at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    const name = "w".repeat(40);
    await app.open("/");
    await browser.evaluate((profileName) => {
      window.sessionStorage.setItem(
        "sandcrew.mock-runner-profile-name",
        profileName,
      );
      return null;
    }, name);
    await openConsole(
      { app, screen },
      "/orgs/acme/sandcrew/settings/organization",
    );
    await browser.setViewport({ width: 320, height: 720 });
    await waitForCompactTopBar(browser);
    await expect(screen.getByRole("checkbox", name)).toBeVisible();
    await expectCheckboxLabelWraps(browser, name);
    await expectSectionLinkFitsCard(
      browser,
      "Manage runner profiles in SandRun",
    );

    await browser.setViewport({ width: 1024, height: 720 });
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Français").tap();
    await expect(
      screen.getByRole("link", {
        name: "Gérer les profils d’exécuteur dans SandRun",
      }),
    ).toBeVisible();
    await browser.setViewport({ width: 320, height: 720 });
    await waitForCompactTopBar(browser);
    await expectSectionLinkFitsCard(
      browser,
      "Gérer les profils d’exécuteur dans SandRun",
    );
    await expectCheckboxLabelWraps(browser, name);
  });

  test("keeps a profile that another admin allowed while the allow list has unsaved edits", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      "/orgs/acme/sandcrew/settings/organization",
    );
    const linux = screen.getByRole("checkbox", "Linux 4 vCPU");
    const macos = screen.getByRole("checkbox", "macOS 4 vCPU");
    await expect(linux).toBeChecked();
    await expect(macos).toBeChecked();
    await linux.tap();
    await macos.tap();
    await screen.getByRole("button", "Save settings").tap();
    await expect(
      screen.getByRole("region", "Notifications").getByText("Settings saved"),
    ).toBeVisible();
    await expect(linux).not.toBeChecked();

    await linux.tap();
    await expect(linux).toBeChecked();
    await browser.evaluate(async (id) => {
      sessionStorage.setItem("sandcrew.mock-admin-allowed-runner-profile", id);
      // Age the query before simulating a return to the tab.
      const now = Date.now;
      Date.now = () => now() + 11_000;
      try {
        window.dispatchEvent(new Event("visibilitychange"));
        await new Promise((resolve) => setTimeout(resolve, 0));
      } finally {
        Date.now = now;
      }
      return null;
    }, MACOS_PROFILE);
    await expect(macos).toBeChecked();
    await expect(linux).toBeChecked();
    await app.screenshot("organization-settings-allow-list-merged");

    await screen.getByRole("button", "Save settings").tap();
    await expect(screen.getByRole("button", "Save settings")).toBeDisabled();
    await expect(linux).toBeChecked();
    await expect(macos).toBeChecked();
  });

  test("saves the organization settings", async ({ app, browser, screen }) => {
    await openWithSingleRowPages(
      { app, browser, screen },
      "/orgs/acme/sandcrew/settings/organization",
    );
    await expect(screen.getByText("macOS 4 vCPU")).toBeVisible();
    await expect(
      screen.getByText(/does not support this guest OS yet/),
    ).toBeVisible();
    await screen.getByRole("combobox", "Paused-session retention").tap();
    await screen.getByRole("option", "Unlimited").tap();
    await screen.getByRole("button", "Save settings").tap();

    await expect(
      screen.getByRole("region", "Notifications").getByText("Settings saved"),
    ).toBeVisible();
    const save = screen.getByRole("button", "Save settings");
    await expect(save).toBeDisabled();
    const delay = screen.getByLabel("Pause delay in minutes");
    await delay.fill("20");
    await save.tap();
    await expect(save).toBeDisabled();
    await expect(delay).toBeEnabled();
    await expect(delay).toHaveValue("20");
    await expect(
      screen.getByRole("combobox", "Paused-session retention"),
    ).toHaveText("Unlimited");
    await app.screenshot("organization-settings");
  });

  test("keeps the keyboard on the restored page after browser Back", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole(
      { app, screen },
      "/orgs/acme/sandcrew/settings/organization",
    );
    const heading = screen.getByRole("heading", {
      name: "Organization settings",
    });
    await expect(heading).toBeVisible();
    await screen
      .getByRole("navigation", { name: "Organization" })
      .getByRole("link", { name: "Settings", exact: true })
      .press("Enter");
    await expect(
      screen.getByRole("heading", { name: "Settings", exact: true }),
    ).toBeVisible();
    // The navigation moved the focus to the page heading, so the user tabs
    // back to the link that left the page.
    await browser.evaluate(() => {
      document
        .querySelector<HTMLElement>(
          'nav a[href="/orgs/acme/sandcrew/settings"]',
        )
        ?.focus();
      return null;
    });

    await browser.back();
    await expect(heading).toBeVisible();

    const focusedHref = () =>
      browser.evaluate(
        () => document.activeElement?.getAttribute("href") ?? null,
      );
    expect(await focusedHref()).toBe(
      "/orgs/acme/sandcrew/settings/organization",
    );
    await browser.keyboard.press("Enter");
    await expect(heading).toBeVisible();
    expect(await browser.url()).toContain(
      "/orgs/acme/sandcrew/settings/organization",
    );
    await app.screenshot("organization-settings-after-back");
  });

  test("moves the focus to the page heading after an in-console navigation", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    await expect(
      screen.getByRole("heading", { name: "Sessions", level: 1 }),
    ).toBeVisible();
    const focusedHeading = () =>
      browser.evaluate(() =>
        document.activeElement?.tagName === "H1"
          ? document.activeElement.textContent
          : (document.activeElement?.tagName ?? null),
      );

    await screen
      .getByRole("navigation", { name: "Organization" })
      .getByRole("link", { name: "Organization settings", exact: true })
      .press("Enter");

    await expect(
      screen.getByRole("heading", { name: "Organization settings", level: 1 }),
    ).toBeVisible();
    expect(await focusedHeading()).toBe("Organization settings");
    await app.screenshot("heading-focused-after-navigation");
  });

  test("moves the focus to the page heading after a link in the navigation drawer", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 720 });
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    await expect(
      screen.getByRole("heading", { name: "Sessions", level: 1 }),
    ).toBeVisible();
    await screen.getByRole("button", "Open navigation menu").tap();
    await screen
      .getByRole("navigation", "Organization", { exact: true })
      .getByRole("link", { name: "Organization settings", exact: true })
      .tap();

    await expect(
      screen.getByRole("heading", { name: "Organization settings", level: 1 }),
    ).toBeVisible();
    await expect(
      screen.getByRole("navigation", "Organization", { exact: true }),
    ).toBeHidden();
    expect(
      await browser.evaluate(() => document.activeElement?.textContent ?? null),
    ).toBe("Organization settings");
    await app.screenshot("heading-focused-after-drawer-navigation");
  });

  test("adds no history entry when the active link is activated again", async ({
    app,
    browser,
    screen,
  }) => {
    await openConsole({ app, screen }, "/orgs/acme/sandcrew/sessions");
    const link = screen
      .getByRole("navigation", { name: "Organization" })
      .getByRole("link", { name: "Settings", exact: true });
    await link.tap();
    await expect(
      screen.getByRole("heading", { name: "Settings", level: 1, exact: true }),
    ).toBeVisible();
    const length = () => browser.evaluate(() => window.history.length);
    const before = await length();

    await link.tap();
    await link.tap();

    expect(await length()).toBe(before);
    await browser.back();
    await expect(
      screen.getByRole("heading", { name: "Sessions", level: 1 }),
    ).toBeVisible();
  });
});

describe("session permissions", () => {
  test("shows a session that another member opens as metadata only", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      window.sessionStorage.setItem("sandcrew.mock-response-delay-ms", "1500");
      return null;
    });
    await app.open(`/orgs/acme/sandcrew/sessions/${OTHER_SESSION}`);

    await expect(
      screen.getByRole("status", "Loading the session"),
    ).toBeVisible();
    await expect(
      screen.getByRole("heading", "Refactor the billing module", {
        level: 1,
        exact: true,
      }),
    ).toBeVisible();
    await expect(
      screen.getByText(
        "This session belongs to another member. Only its owner can read the chat.",
      ),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Delete session")).toBeHidden();
  });
});

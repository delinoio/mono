// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  DeleteBillingAccountRequestSchema,
  GetBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
  RemoveMemberRequestSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  GetAlertSettingsResponseSchema,
  GetAutoTopUpSettingsResponseSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import { type Browser, type WebRoute, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "./dialog-exit.ts";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  FIXTURE_USER_ID,
  seedFixtureSession,
} from "./fixture-session.ts";

const ACCOUNT_A = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
  name: "Example account A",
};
const ACCOUNT_B = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000002",
  name: "Example account B",
  callerRole: BillingAccountRole.OWNER,
};
const PATH_A = `/billing/${ACCOUNT_A.billingAccountId}`;
const PATH_B = `/billing/${ACCOUNT_B.billingAccountId}`;
// UUIDs are case-insensitive, so a user can reach an account through a URL
// whose spelling differs from the lowercase ID that the API returns.
const UPPERCASE_PATH_A = `/billing/${ACCOUNT_A.billingAccountId.toUpperCase()}`;
const UPPERCASE_PATH_A_QUERY = "?from=upper#detail";
const FAILURE_MESSAGE = "This billing account cannot be removed.";

const actions = [
  {
    method: "DeleteBillingAccount",
    role: BillingAccountRole.OWNER,
    tab: "Settings",
    label: "Delete billing account",
    title: `Delete ${ACCOUNT_A.name}?`,
  },
  {
    method: "RemoveMember",
    role: BillingAccountRole.VIEWER,
    tab: "Members",
    label: "Leave billing account",
    title: "Leave this billing account?",
  },
] as const;

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((complete) => {
    resolve = complete;
  });
  return { promise, resolve };
}

function validateRemovalTarget(
  method: (typeof actions)[number]["method"],
  request: WebRoute["request"],
) {
  const schema =
    method === "DeleteBillingAccount"
      ? DeleteBillingAccountRequestSchema
      : RemoveMemberRequestSchema;
  let target;
  try {
    target = fromBinary(schema, fixtureRequestBytes(request));
  } catch (cause) {
    throw new Error(`${method} could not decode its binary request body`, {
      cause,
    });
  }

  if (target.billingAccountId.toLowerCase() !== ACCOUNT_A.billingAccountId) {
    throw new Error(
      `${method} expected billingAccountId ${ACCOUNT_A.billingAccountId}, received ${JSON.stringify(target.billingAccountId)}`,
    );
  }
  if ("userId" in target && target.userId !== FIXTURE_USER_ID) {
    throw new Error(
      `${method} expected userId ${FIXTURE_USER_ID}, received ${JSON.stringify(target.userId)}`,
    );
  }
}

async function delayRemoval(
  browser: Browser,
  appOrigin: string,
  action: (typeof actions)[number],
  { holdFirstList = false, failDetailAfterDeletion = false } = {},
) {
  await seedFixtureSession(browser, appOrigin);
  await captureFixtureRequestBytes(browser, appOrigin, [action.method]);
  const started = deferred<{ error?: unknown }>();
  const completion = deferred<"success" | "failure">();
  const account = { ...ACCOUNT_A, callerRole: action.role };
  const otherAccounts = failDetailAfterDeletion ? [] : [ACCOUNT_B];
  let removed = false;
  let listReads = 0;
  const firstListStarted = deferred<void>();
  const firstListRelease = deferred<void>();
  const firstListReplied = deferred<void>();

  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const method = new URL(route.request.url).pathname.split("/").pop();
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }

    let body: Uint8Array = new Uint8Array();
    let heldList = false;
    if (method === action.method) {
      try {
        validateRemovalTarget(action.method, route.request);
        started.resolve({});
      } catch (error) {
        started.resolve({ error });
        throw error;
      }
      if ((await completion.promise) === "failure") {
        await route.fulfill({
          status: 400,
          contentType: "application/json",
          headers,
          body: JSON.stringify({
            code: "failed_precondition",
            message: FAILURE_MESSAGE,
          }),
        });
        return;
      }
      removed = true;
    } else if (method === "ListBillingAccounts") {
      listReads += 1;
      body = toBinary(
        ListBillingAccountsResponseSchema,
        create(ListBillingAccountsResponseSchema, {
          billingAccounts: removed
            ? otherAccounts
            : [account, ...otherAccounts],
        }),
      );
      heldList = holdFirstList && listReads === 1;
      if (heldList) {
        firstListStarted.resolve();
        await firstListRelease.promise;
      }
    } else if (method === "GetBillingAccount") {
      const isAccountB = route.request.postData?.includes(
        ACCOUNT_B.billingAccountId,
      );
      if (removed && !isAccountB) {
        await route.fulfill({
          status: failDetailAfterDeletion ? 500 : 404,
          contentType: "application/json",
          headers,
          body: JSON.stringify({
            code: failDetailAfterDeletion ? "internal" : "not_found",
          }),
        });
        return;
      }
      body = toBinary(
        GetBillingAccountResponseSchema,
        create(GetBillingAccountResponseSchema, {
          billingAccount: isAccountB ? ACCOUNT_B : account,
        }),
      );
    } else if (method === "GetAutoTopUpSettings") {
      // The real server returns default settings for an account without saved
      // settings; the settings page treats an omitted settings record as an
      // incomplete read.
      body = toBinary(
        GetAutoTopUpSettingsResponseSchema,
        create(GetAutoTopUpSettingsResponseSchema, {
          settings: {
            enabled: false,
            thresholdUsdMicros: 0n,
            amountUsdMicros: 0n,
            monthlyCapUsdMicros: 0n,
            consecutiveFailures: 0,
            monthToDateUsdMicros: 0n,
          },
        }),
      );
    } else if (method === "GetAlertSettings") {
      body = toBinary(
        GetAlertSettingsResponseSchema,
        create(GetAlertSettingsResponseSchema, {
          settings: { lowBalanceThresholdUsdMicros: 10_000_000n },
        }),
      );
    }
    await route.fulfill({ contentType: "application/proto", headers, body });
    if (heldList) firstListReplied.resolve();
  });

  return {
    async waitForStart() {
      const result = await started.promise;
      if ("error" in result) throw result.error;
    },
    finish: completion.resolve,
    firstListStarted: firstListStarted.promise,
    firstListReplied: firstListReplied.promise,
    releaseFirstList: firstListRelease.resolve,
    listReads: () => listReads,
  };
}

describe("billing account removal navigation", () => {
  for (const path of [PATH_A, UPPERCASE_PATH_A]) {
    test(`Back keeps deleted account settings unavailable from ${path}`, async ({
      app,
      browser,
      screen,
    }) => {
      const deletion = actions[0];
      const removal = await delayRemoval(browser, app.baseUrl, deletion, {
        failDetailAfterDeletion: true,
      });
      const settingsPath = `${path}/settings`;
      const save = screen.getByRole("button", "Save", { exact: true });
      const name = screen.getByRole("textbox", "Billing account name");
      const deleteButton = screen.getByRole("button", deletion.label);
      try {
        await app.open(settingsPath);
        await expect(name).toBeEnabled();
        await expect(save).toHaveCount(3);
        await deleteButton.click();
        const dialog = screen.getByRole("alertdialog", deletion.title);
        await dialog.getByRole("button", deletion.label).click();
        await removal.waitForStart();
        removal.finish("success");
        await expect(browser).toHaveURL(app.baseUrl + "/billing");
        await expect(screen.getByText("No billing accounts yet")).toBeVisible();

        await browser.evaluate(() => {
          history.back();
          return null;
        });
        await expect(browser).toHaveURL(app.baseUrl + settingsPath);
        await expect(
          screen.getByText("Something went wrong. Try again."),
        ).toBeVisible();
        await expect(save).toHaveCount(0);
        await expect(name).toHaveCount(0);
        await expect(deleteButton).toHaveCount(0);
        await expect(
          screen.getByRole("link", "Go to your billing accounts"),
        ).toBeVisible();
      } finally {
        removal.finish("success");
      }
    });
  }

  for (const action of actions) {
    for (const destination of [
      "account B",
      "billing list",
      "another tab on account A",
    ]) {
      test(`${action.label} finishes while viewing ${destination}`, async ({
        app,
        browser,
        screen,
      }) => {
        const removal = await delayRemoval(browser, app.baseUrl, action);
        const listLink = screen.getByRole("link", "Billing accounts", {
          exact: true,
        });
        const accountALink = screen.getByRole(
          "link",
          new RegExp(ACCOUNT_A.name),
        );
        const accountBLink = screen.getByRole(
          "link",
          new RegExp(ACCOUNT_B.name),
        );
        const staysOnAccount = destination === "another tab on account A";
        try {
          await app.open("/billing");
          await accountALink.click();
          await screen.getByRole("link", action.tab).click();
          await screen.getByRole("button", action.label).click();
          const dialog = screen.getByRole("alertdialog", action.title);
          await dialog.getByRole("button", action.label).click();
          await removal.waitForStart();
          await browser.keyboard.press("Escape");
          await expect(dialog).toBeHidden();
          await waitForDialogExit(browser);

          if (staysOnAccount) {
            const overviewLink = screen.getByRole("link", "Overview");
            await overviewLink.click();
            // The detail URL does not change with the tab, so assert the
            // selection to prove the initiating view is no longer mounted.
            await expect(overviewLink).toHaveAttribute("aria-current", "page");
            await expect(
              screen.getByRole("link", action.tab),
            ).not.toHaveAttribute("aria-current", "page");
          } else {
            await listLink.click();
            await expect(accountALink).toBeVisible();
            if (destination === "account B") {
              await accountBLink.click();
              await expect(
                screen.getByRole("heading", ACCOUNT_B.name),
              ).toBeVisible();
            }
          }

          const historyLength = await browser.evaluate(() => history.length);
          const refresh = browser.waitForResponse(
            destination === "account B"
              ? /\/GetBillingAccount$/
              : /\/ListBillingAccounts$/,
          );
          removal.finish("success");
          await (await refresh).body();

          await expect(browser).toHaveURL(
            app.baseUrl + (destination === "account B" ? PATH_B : "/billing"),
          );
          expect(await browser.evaluate(() => history.length)).toBe(
            historyLength + (staysOnAccount ? 1 : 0),
          );
          if (destination === "account B") {
            await expect(
              screen.getByRole("heading", ACCOUNT_B.name),
            ).toBeVisible();
            await app.screenshot(`${action.method}-preserves-account-b`);
            await listLink.click();
          }
          await expect(accountALink).toBeHidden();
          await expect(accountBLink).toBeVisible();
          if (staysOnAccount) {
            await app.screenshot(`${action.method}-returns-to-billing-list`);
          }
        } finally {
          removal.finish("success");
        }
      });
    }

    test(`${action.label} returns to the billing list from an uppercase account URL`, async ({
      app,
      browser,
      screen,
    }) => {
      const removal = await delayRemoval(browser, app.baseUrl, action);
      const accountALink = screen.getByRole("link", new RegExp(ACCOUNT_A.name));
      const accountBLink = screen.getByRole("link", new RegExp(ACCOUNT_B.name));
      try {
        await app.open(UPPERCASE_PATH_A);
        await screen.getByRole("link", action.tab).click();
        await screen.getByRole("button", action.label).click();
        const dialog = screen.getByRole("alertdialog", action.title);
        await dialog.getByRole("button", action.label).click();
        await removal.waitForStart();

        removal.finish("success");

        // The redirect must win over the detail refresh, which now answers
        // not found for the removed account.
        await expect(browser).toHaveURL(app.baseUrl + "/billing");
        await expect(accountBLink).toBeVisible();
        await expect(accountALink).toBeHidden();
        await expect(
          screen.getByText(
            "This item was not found, or you no longer have access to it.",
          ),
        ).toBeHidden();
        await app.screenshot(`${action.method}-uppercase-url-returns-to-list`);
      } finally {
        removal.finish("success");
      }
    });

    test(`${action.label} keeps another account opened from an uppercase account URL`, async ({
      app,
      browser,
      screen,
    }) => {
      const removal = await delayRemoval(browser, app.baseUrl, action);
      try {
        await app.open(UPPERCASE_PATH_A);
        await screen.getByRole("link", action.tab).click();
        await screen.getByRole("button", action.label).click();
        const dialog = screen.getByRole("alertdialog", action.title);
        await dialog.getByRole("button", action.label).click();
        await removal.waitForStart();
        await browser.keyboard.press("Escape");
        await expect(dialog).toBeHidden();

        // Open account B with a query and a fragment through a history
        // traversal while the removal is still pending.
        await browser.evaluate(
          ({ path, suffix }) => {
            history.pushState(null, "", path + suffix);
            window.dispatchEvent(new PopStateEvent("popstate"));
            return null;
          },
          { path: PATH_B, suffix: UPPERCASE_PATH_A_QUERY },
        );
        await expect(screen.getByRole("heading", ACCOUNT_B.name)).toBeVisible();
        const historyLength = await browser.evaluate(() => history.length);
        const refresh = browser.waitForResponse(/\/GetBillingAccount$/);
        removal.finish("success");
        await (await refresh).body();

        await expect(browser).toHaveURL(
          app.baseUrl + PATH_B + UPPERCASE_PATH_A_QUERY,
        );
        await expect(screen.getByRole("heading", ACCOUNT_B.name)).toBeVisible();
        expect(await browser.evaluate(() => history.length)).toBe(
          historyLength,
        );
        await app.screenshot(`${action.method}-uppercase-url-keeps-account-b`);
      } finally {
        removal.finish("success");
      }
    });

    test(`${action.label} replaces a pending first list read`, async ({
      app,
      browser,
      screen,
    }) => {
      const removal = await delayRemoval(browser, app.baseUrl, action, {
        holdFirstList: true,
      });
      const accountALink = screen.getByRole("link", new RegExp(ACCOUNT_A.name));
      const accountBLink = screen.getByRole("link", new RegExp(ACCOUNT_B.name));
      try {
        await app.open(PATH_A);
        await screen.getByRole("link", action.tab).click();
        await screen.getByRole("button", action.label).click();
        const dialog = screen.getByRole("alertdialog", action.title);
        await dialog.getByRole("button", action.label).click();
        await removal.waitForStart();
        await browser.keyboard.press("Escape");
        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);

        expect(removal.listReads()).toBe(0);
        await screen
          .getByRole("link", "Billing accounts", { exact: true })
          .click();
        await removal.firstListStarted;
        const historyLength = await browser.evaluate(() => history.length);
        removal.finish("success");

        // The list must render the new snapshot while the old one is held.
        await expect(accountBLink).toBeVisible();
        await expect(accountALink).toBeHidden();
        expect(removal.listReads()).toBe(2);

        removal.releaseFirstList();
        await removal.firstListReplied;
        await browser.evaluate(
          () =>
            new Promise<number>((resolve) => {
              requestAnimationFrame(() => requestAnimationFrame(resolve));
            }),
        );
        await expect(accountBLink).toBeVisible();
        await expect(accountALink).toBeHidden();
        await expect(browser).toHaveURL(app.baseUrl + "/billing");
        expect(await browser.evaluate(() => history.length)).toBe(
          historyLength,
        );
        await app.screenshot(
          `${action.method}-billing-list-after-late-first-read`,
        );
      } finally {
        removal.finish("success");
        removal.releaseFirstList();
      }
    });

    test(`${action.label} keeps a failed confirmation open`, async ({
      app,
      browser,
      screen,
    }) => {
      const removal = await delayRemoval(browser, app.baseUrl, action);
      try {
        await app.open(PATH_A);
        await screen.getByRole("link", action.tab).click();
        await screen.getByRole("button", action.label).click();
        const dialog = screen.getByRole("alertdialog", action.title);
        await dialog.getByRole("button", action.label).click();
        await removal.waitForStart();

        const historyLength = await browser.evaluate(() => history.length);
        removal.finish("failure");

        await expect(dialog.getByText(FAILURE_MESSAGE)).toBeVisible();
        await expect(browser).toHaveURL(
          `${app.baseUrl}${PATH_A}/${action.tab.toLowerCase()}`,
        );
        expect(await browser.evaluate(() => history.length)).toBe(
          historyLength,
        );
        await app.screenshot(`${action.method}-failure`);
      } finally {
        removal.finish("failure");
      }
    });
  }
});

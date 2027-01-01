// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  CreateBillingAccountRequestSchema,
  CreateBillingAccountResponseSchema,
  GetBillingAccountRequestSchema,
  GetBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";
import { sentRequests, trackFixtureRequests } from "./request-settlement.ts";

const existingAccount = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
  name: "Acme Robotics",
  callerRole: BillingAccountRole.OWNER,
};
const newAccount = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000002",
  name: "Northwind",
  callerRole: BillingAccountRole.OWNER,
};

/** Waits two animation frames so the app processes a delivered response. */
function nextFrames(browser: Browser) {
  return browser.evaluate(
    () =>
      new Promise<number>((resolve) => {
        requestAnimationFrame(() => requestAnimationFrame(resolve));
      }),
  );
}

async function deferBillingCreate(
  browser: Browser,
  holdList: "initial" | "refresh" | "none",
  failCreate = false,
  accountToCreate = newAccount,
) {
  let markCreateStarted!: () => void;
  let markHeldListStarted!: () => void;
  let releaseCreate!: () => void;
  let releaseList!: () => void;
  let markHeldListSettled!: () => void;
  const createStarted = new Promise<void>((resolve) => {
    markCreateStarted = resolve;
  });
  const heldListStarted = new Promise<void>((resolve) => {
    markHeldListStarted = resolve;
  });
  // Settles when the browser request of the held list read has been answered
  // or aborted, so a test can tell that its late response is out of the way.
  const heldListSettled = new Promise<void>((resolve) => {
    markHeldListSettled = resolve;
  });
  const createGate = new Promise<void>((resolve) => {
    releaseCreate = resolve;
  });
  const listGate = new Promise<void>((resolve) => {
    releaseList = resolve;
  });
  let creates = 0;
  let reads = 0;
  let created = false;
  const submittedNames: string[] = [];
  let heldListDone = false;
  void heldListSettled.then(() => {
    heldListDone = true;
  });
  // Procedures of the requests whose fulfillment attempt is over.
  const answered: string[] = [];
  await browser.route(API_ORIGIN + "/**", async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }

    const method = new URL(route.request.url).pathname.split("/").pop();
    // Belongs to this request only, so that no other request can settle the
    // barrier of the held list read.
    let held = false;
    let body: Uint8Array<ArrayBufferLike> = new Uint8Array();
    switch (method) {
      case "CreateBillingAccount":
        creates += 1;
        submittedNames.push(
          fromBinary(
            CreateBillingAccountRequestSchema,
            Buffer.from(route.request.postData ?? ""),
          ).name,
        );
        markCreateStarted();
        await createGate;
        if (failCreate) {
          await route.fulfill({
            status: 429,
            headers,
            json: { code: "resource_exhausted", message: "busy" },
          });
          return;
        }
        created = true;
        body = toBinary(
          CreateBillingAccountResponseSchema,
          create(CreateBillingAccountResponseSchema, {
            billingAccount: accountToCreate,
          }),
        );
        break;
      case "ListBillingAccounts":
        reads += 1;
        body = toBinary(
          ListBillingAccountsResponseSchema,
          create(ListBillingAccountsResponseSchema, {
            billingAccounts: created
              ? [existingAccount, accountToCreate]
              : [existingAccount],
          }),
        );
        if (holdList === (reads === 1 ? "initial" : "refresh")) {
          held = true;
          markHeldListStarted();
          await listGate;
        }
        break;
      case "GetBillingAccount": {
        const { billingAccountId } = fromBinary(
          GetBillingAccountRequestSchema,
          Buffer.from(route.request.postData ?? ""),
        );
        const accounts = created
          ? [existingAccount, accountToCreate]
          : [existingAccount];
        const account = accounts.find(
          (account) => account.billingAccountId === billingAccountId,
        );
        if (!account) {
          await route.fulfill({
            status: 404,
            headers,
            json: { code: "not_found", message: "billing account not found" },
          });
          return;
        }
        body = toBinary(
          GetBillingAccountResponseSchema,
          create(GetBillingAccountResponseSchema, { billingAccount: account }),
        );
        break;
      }
    }
    try {
      await route.fulfill({ contentType: "application/proto", headers, body });
    } finally {
      // A list read that the app cancelled cannot be fulfilled; its settlement
      // is still the end of that request.
      answered.push(method!);
      if (held) markHeldListSettled();
    }
  });
  return {
    createStarted,
    heldListStarted,
    heldListSettled,
    isHeldListSettled: () => heldListDone,
    answered: () => answered,
    releaseCreate,
    releaseList,
    submittedNames,
    counts() {
      return { creates, reads };
    },
  };
}

describe("billing account creation", () => {
  for (const width of [320, 1280]) {
    test(`shows an account ID for an invisible name at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await seedFixtureSession(browser, app.baseUrl);
      const invisibleAccount = { ...newAccount, name: "\u200B" };
      const id = invisibleAccount.billingAccountId;
      const billing = await deferBillingCreate(
        browser,
        "none",
        false,
        invisibleAccount,
      );
      billing.releaseCreate();

      await app.open("/billing");
      await expect(screen.getByRole("link", /Acme Robotics/)).toBeVisible();
      await screen.getByRole("button", "Create billing account").click();
      await screen.getByRole("textbox", "Name").fill(invisibleAccount.name);
      await screen.getByRole("button", "Create", { exact: true }).click();

      await expect(browser).toHaveURL(`${app.baseUrl}/billing/${id}`);
      expect(billing.submittedNames).toEqual([invisibleAccount.name]);
      await expect(screen.getByRole("heading", id, { level: 1 })).toBeVisible();
      await expect(
        screen.getByRole("button", `${id}, Switch billing account`),
      ).toBeVisible();

      await app.open("/");
      await expect(screen.getByRole("link", `${id} Owner`)).toBeVisible();

      await app.open("/billing");
      const ordinaryLink = screen.getByRole("link", /Acme Robotics/);
      const fallbackLink = screen.getByRole("link", `${id} Owner`);
      await expect(fallbackLink).toBeVisible();
      const search = screen.getByRole("searchbox", "Search billing accounts");
      await search.fill(id);
      await expect(ordinaryLink).toBeHidden();
      await expect(fallbackLink).toBeVisible();
      await search.fill("");
      await ordinaryLink.click();
      await screen
        .getByRole("button", `${existingAccount.name}, Switch billing account`)
        .click();
      const item = screen.getByRole("menuitem", id, { exact: true });
      await expect(item).toBeVisible();
      await item.click();
      await expect(browser).toHaveURL(`${app.baseUrl}/billing/${id}`);
      await screen.getByRole("link", "Settings").click();
      await expect(screen.getByRole("link", id, { exact: true })).toBeVisible();
    });
  }

  for (const leave of [true, false]) {
    test(
      leave
        ? "preserves browser Back and refreshes billing after a late create"
        : "opens the created account while the list refresh is held",
      async ({ app, browser, screen }) => {
        await seedFixtureSession(browser, app.baseUrl);
        await trackFixtureRequests(browser, app.baseUrl);
        const billing = await deferBillingCreate(
          browser,
          leave ? "none" : "refresh",
        );
        try {
          await app.open("/");
          await screen.getByRole("link", "Manage billing").click();
          await expect(screen.getByRole("link", /Acme Robotics/)).toBeVisible();
          await screen.getByRole("button", "Create billing account").click();
          await screen.getByRole("textbox", "Name").fill(newAccount.name);
          await screen.getByRole("button", "Create", { exact: true }).click();
          await billing.createStarted;

          if (leave) {
            await browser.evaluate(() => {
              window.history.back();
              return null;
            });
            await expect(
              screen.getByRole("heading", "Delino Accounts", { level: 1 }),
            ).toBeVisible();
            await expect(screen.getByRole("dialog")).toBeHidden();
          }
          const historyLength = await browser.evaluate(
            () => window.history.length,
          );
          const listReads = await sentRequests(browser, "ListBillingAccounts");
          const response = browser.waitForResponse(/\/CreateBillingAccount$/);
          billing.releaseCreate();
          await (await response).body();

          if (leave) {
            // Let the app process the completed response before checking navigation.
            await nextFrames(browser);
            await expect(browser).toHaveURL(app.baseUrl + "/");
            expect(await browser.evaluate(() => window.history.length)).toBe(
              historyLength,
            );
            await app.screenshot("home-after-late-create");

            await browser.evaluate(() => {
              window.history.forward();
              return null;
            });
            await expect(browser).toHaveURL(app.baseUrl + "/billing");
            await expect(screen.getByRole("link", /Northwind/)).toBeVisible();
            await app.screenshot("billing-list-after-late-create");
          } else {
            // The account page reads no list, so leaving the list page cancels
            // the refresh, sometimes before the route receives it. Waiting for
            // the route would then hang. Check that the app sent it.
            await expect
              .poll(() => sentRequests(browser, "ListBillingAccounts"))
              .toBe(listReads + 1);
            await expect(browser).toHaveURL(
              `${app.baseUrl}/billing/${newAccount.billingAccountId}`,
            );
            await expect(
              screen.getByRole("heading", newAccount.name, { level: 1 }),
            ).toBeVisible();
            await expect(screen.getByRole("dialog")).toBeHidden();
            await app.screenshot("new-account-during-list-refresh");
          }
          expect(billing.counts().creates).toBe(1);
          if (leave) expect(billing.counts().reads).toBe(2);
        } finally {
          billing.releaseCreate();
          billing.releaseList();
        }
      },
    );
  }

  for (const succeeds of [true, false]) {
    test(
      succeeds
        ? "replaces the first list read when a dismissed create succeeds"
        : "keeps the first list read when creation fails",
      async ({ app, browser, screen }) => {
        await seedFixtureSession(browser, app.baseUrl);
        const billing = await deferBillingCreate(browser, "initial", !succeeds);
        try {
          await app.open("/billing");
          await billing.heldListStarted;
          await screen.getByRole("button", "Create billing account").click();
          const name = screen.getByRole("textbox", "Name");
          await name.fill(newAccount.name);
          await screen.getByRole("button", "Create", { exact: true }).click();
          await billing.createStarted;
          const entry = await browser.evaluate(() => [
            location.href,
            history.length,
          ]);
          const created = screen.getByRole("link", /Northwind.*Owner/);

          if (succeeds) {
            await browser.keyboard.press("Escape");
            await expect(screen.getByRole("dialog")).toBeHidden();
            billing.releaseCreate();
            await expect(created).toBeVisible();
          } else {
            billing.releaseCreate();
            await expect(
              screen.getByRole("dialog").getByRole("alert"),
            ).toBeVisible();
            await expect(name).toHaveValue(newAccount.name);
          }

          // The create and the fresh list read are over, but they are not the
          // held read, so its barrier must still be pending.
          if (succeeds) {
            await expect
              .poll(billing.answered)
              .toEqual([
                "GetPreferences",
                "CreateBillingAccount",
                "ListBillingAccounts",
              ]);
          }
          expect(billing.isHeldListSettled()).toBe(false);

          // Let the held first read answer before the final checks: its body
          // holds only the old rows, so a late response must not replace the
          // refreshed rows. Without this barrier the rows asserted below are
          // already on screen before the held response arrives.
          billing.releaseList();
          await billing.heldListSettled;
          await nextFrames(browser);
          await expect(screen.getByText(existingAccount.name)).toBeVisible();
          if (succeeds) {
            await expect(created).toBeVisible();
          } else {
            await expect(created).toBeHidden();
          }
          expect(billing.counts()).toEqual({
            creates: 1,
            reads: succeeds ? 2 : 1,
          });
          expect(
            await browser.evaluate(() => [location.href, history.length]),
          ).toEqual(entry);
          await app.screenshot(
            succeeds
              ? "list-after-dismissed-create"
              : "list-after-create-error",
          );
        } finally {
          billing.releaseCreate();
          billing.releaseList();
        }
      },
    );
  }
});

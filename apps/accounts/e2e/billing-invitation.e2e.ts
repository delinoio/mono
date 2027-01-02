// SPDX-License-Identifier: Apache-2.0
import {
  create,
  fromBinary,
  type MessageInitShape,
  toBinary,
} from "@bufbuild/protobuf";
import {
  AcceptInvitationRequestSchema,
  AcceptInvitationResponseSchema,
  BillingAccountRole,
  CreateInvitationRequestSchema,
  GetBillingAccountRequestSchema,
  GetBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { PENDING_INVITATION_KEY } from "../src/invitation.ts";
import {
  API_ORIGIN,
  LOGTO_APP_ID,
  seedFixtureSession,
} from "./fixture-session.ts";
import { stubLogto } from "./logto-stub.ts";
import {
  renderingTurns,
  trackFixtureRequests,
  waitForHandledRequest,
  waitForIdleRequests,
} from "./request-settlement.ts";

const INVITATION_PATH = "/billing/invitations/accept";
const FIRST_TOKEN = "bai_fixture_first";
const REPLACEMENT_TOKEN = "bai_fixture_replacement";
const ACCOUNT = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
  name: "Example account",
  callerRole: BillingAccountRole.VIEWER,
};
const REPLACEMENT_ACCOUNT = {
  ...ACCOUNT,
  billingAccountId: "0193a1b2-0000-7000-8000-000000000002",
  name: "Replacement account",
};

async function captureAcceptances(
  browser: Browser,
  {
    holdFirst = false,
    holdFirstList = false,
    firstResponse = { billingAccount: ACCOUNT },
    firstFailure,
  }: {
    holdFirst?: boolean;
    holdFirstList?: boolean;
    firstResponse?: MessageInitShape<
      typeof AcceptInvitationResponseSchema
    > | null;
    /** Answers only the first acceptance attempt with this Connect error. */
    firstFailure?: { status: number; code: string };
  } = {},
) {
  let markFirstListStarted!: () => void;
  let releaseFirstList!: () => void;
  const firstListStarted = new Promise<void>((resolve) => {
    markFirstListStarted = resolve;
  });
  const firstListGate = new Promise<void>((resolve) => {
    releaseFirstList = resolve;
  });
  let markFirstListDelivered!: () => void;
  // Resolves once the browser received the response of the held first list
  // read. That response carries the snapshot taken before the acceptance.
  const firstListDelivered = new Promise<void>((resolve) => {
    markFirstListDelivered = resolve;
  });
  const accepted: string[] = [];
  const joined: (typeof ACCOUNT)[] = [];
  let listReads = 0;
  let markFirstStarted!: () => void;
  let releaseFirst!: () => void;
  let markFirstDelivered!: () => void;
  // Resolves once the browser received the first response.
  const firstDelivered = new Promise<void>((resolve) => {
    markFirstDelivered = resolve;
  });
  const firstStarted = new Promise<void>((resolve) => {
    markFirstStarted = resolve;
  });
  const firstGate = new Promise<void>((resolve) => {
    releaseFirst = resolve;
  });
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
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
    // Identifies the first list read by its own request, so a later read that
    // starts while it is held cannot take its place.
    let isFirstListRead = false;
    let body: Uint8Array<ArrayBufferLike> = new Uint8Array();
    if (method === "AcceptInvitation") {
      const { invitationToken } = fromBinary(
        AcceptInvitationRequestSchema,
        Buffer.from(route.request.postData ?? ""),
      );
      accepted.push(invitationToken);
      const first = invitationToken === FIRST_TOKEN;
      const account = first ? ACCOUNT : REPLACEMENT_ACCOUNT;
      const response = first ? firstResponse : { billingAccount: account };
      if (first) {
        markFirstStarted();
        if (holdFirst) await firstGate;
      }
      if (first && accepted.length === 1 && firstFailure !== undefined) {
        await route.fulfill({
          status: firstFailure.status,
          headers,
          json: { code: firstFailure.code, message: "unavailable" },
        });
        return;
      }
      if (response === null) {
        await route.fulfill({
          status: 404,
          headers,
          json: { code: "not_found", message: "invitation not found" },
        });
        return;
      }
      joined.push(account);
      body = toBinary(
        AcceptInvitationResponseSchema,
        create(AcceptInvitationResponseSchema, response),
      );
    } else if (method === "GetBillingAccount") {
      const { billingAccountId } = fromBinary(
        GetBillingAccountRequestSchema,
        Buffer.from(route.request.postData ?? ""),
      );
      const account =
        billingAccountId === REPLACEMENT_ACCOUNT.billingAccountId
          ? REPLACEMENT_ACCOUNT
          : ACCOUNT;
      body = toBinary(
        GetBillingAccountResponseSchema,
        create(GetBillingAccountResponseSchema, { billingAccount: account }),
      );
    } else if (method === "ListBillingAccounts") {
      listReads += 1;
      isFirstListRead = listReads === 1;
      body = toBinary(
        ListBillingAccountsResponseSchema,
        create(ListBillingAccountsResponseSchema, { billingAccounts: joined }),
      );
      if (holdFirstList && isFirstListRead) {
        markFirstListStarted();
        await firstListGate;
      }
    }
    await route.fulfill({ contentType: "application/proto", headers, body });
    if (method === "AcceptInvitation" && accepted.at(-1) === FIRST_TOKEN) {
      markFirstDelivered();
    }
    if (isFirstListRead) {
      markFirstListDelivered();
    }
  });
  return {
    accepted,
    firstStarted,
    firstDelivered,
    releaseFirst,
    firstListStarted,
    firstListDelivered,
    releaseFirstList,
    listReads: () => listReads,
  };
}

async function openInvitationLink(browser: Browser, token: string) {
  await browser.evaluate((token) => {
    location.hash = `token=${token}`;
    return null;
  }, token);
  await expect.poll(() => browser.evaluate(() => location.hash)).toBe("");
}

/**
 * Waits until the console has handled the first acceptance response: the
 * browser received it, and the rendering turns that follow have run. A result
 * that the console wrongly applies navigates in the same turn.
 */
async function firstAcceptanceHandled(
  browser: Browser,
  fixture: { firstDelivered: Promise<void> },
) {
  await fixture.firstDelivered;
  await renderingTurns(browser);
}

/**
 * Waits until the console has handled the held first list response: the
 * browser received it, and the rendering turns that follow have run. A result
 * that the console wrongly applies replaces the rows in the same turn.
 */
async function firstListHandled(
  browser: Browser,
  fixture: { firstListDelivered: Promise<void> },
) {
  await fixture.firstListDelivered;
  await renderingTurns(browser);
}

function storedToken(browser: Browser) {
  return browser.evaluate(
    (key) => sessionStorage.getItem(key),
    PENDING_INVITATION_KEY,
  );
}

describe("billing invitation sign-in", () => {
  for (const session of [
    "legacy-only",
    "current with legacy fallback",
  ] as const) {
    test(`consumes the ${session} callback and keeps the invitation on an idle visit`, async ({
      app,
      browser,
      screen,
    }) => {
      const logto = await stubLogto(browser);
      logto.release(200);

      const legacyKey = `logto:${LOGTO_APP_ID}`;
      const currentKey = `${legacyKey}:signInSession`;
      const otherLegacyKey = "logto:other-e2e";
      const otherCurrentKey = `${otherLegacyKey}:signInSession`;
      await browser.addInitScript(
        ({
          appOrigin,
          currentKey,
          legacyKey,
          otherCurrentKey,
          otherLegacyKey,
          invitationKey,
          token,
          session,
        }) => {
          if (
            location.origin !== appOrigin ||
            location.pathname !== "/callback"
          )
            return;
          if (!new URLSearchParams(location.search).has("code")) return;

          const pending = {
            redirectUri: `${appOrigin}/callback`,
            codeVerifier: "fixture-verifier",
            state: "fixture-state",
          };
          sessionStorage.setItem(invitationKey, token);
          sessionStorage.setItem(otherLegacyKey, JSON.stringify(pending));
          sessionStorage.setItem(otherCurrentKey, JSON.stringify(pending));
          if (session === "legacy-only") {
            sessionStorage.setItem(legacyKey, JSON.stringify(pending));
          } else {
            sessionStorage.setItem(currentKey, JSON.stringify(pending));
            sessionStorage.setItem(
              legacyKey,
              JSON.stringify({ ...pending, state: "previous-attempt" }),
            );
          }
        },
        {
          appOrigin: app.baseUrl,
          currentKey,
          legacyKey,
          otherCurrentKey,
          otherLegacyKey,
          invitationKey: PENDING_INVITATION_KEY,
          token: FIRST_TOKEN,
          session,
        },
      );

      const accept = screen.getByRole("button", "Accept invitation");
      await app.open("/callback?code=fixture-code&state=fixture-state");
      await expect(accept).toBeVisible();
      expect(await browser.evaluate(() => location.pathname)).toBe(
        INVITATION_PATH,
      );
      await app.open("/callback");
      await expect(accept).toBeVisible();
      expect(await browser.evaluate(() => location.pathname)).toBe(
        INVITATION_PATH,
      );
      expect(await storedToken(browser)).toBe(FIRST_TOKEN);

      const storage = await browser.evaluate(
        ({
          currentKey,
          legacyKey,
          otherCurrentKey,
          otherLegacyKey,
          tokens,
        }) => {
          const session = localStorage.getItem(`${legacyKey}:accountsSession`);
          const prefix = `${legacyKey}:accountsSession:${session}`;
          const accessTokens = localStorage.getItem(`${prefix}:accessToken`);
          return {
            current: sessionStorage.getItem(currentKey),
            legacy: sessionStorage.getItem(legacyKey),
            otherApp: [otherCurrentKey, otherLegacyKey].every(
              (key) => sessionStorage.getItem(key) !== null,
            ),
            tokens: {
              id:
                !!session &&
                localStorage.getItem(`${prefix}:idToken`) === tokens.id_token,
              refresh:
                !!session &&
                localStorage.getItem(`${prefix}:refreshToken`) ===
                  tokens.refresh_token,
              access:
                !!session &&
                accessTokens !== null &&
                Object.values(
                  JSON.parse(accessTokens) as Record<string, { token: string }>,
                ).some(({ token }) => token === tokens.access_token),
            },
            unscopedTokens: ["idToken", "accessToken", "refreshToken"].some(
              (key) => localStorage.getItem(`${legacyKey}:${key}`) !== null,
            ),
          };
        },
        {
          currentKey,
          legacyKey,
          otherCurrentKey,
          otherLegacyKey,
          tokens: logto.tokens,
        },
      );
      expect(storage).toEqual({
        current: null,
        legacy: null,
        otherApp: true,
        tokens: { id: true, refresh: true, access: true },
        unscopedTokens: false,
      });
    });
  }

  test("keeps the route selected with Back while the sign-in exchange is held", async ({
    app,
    browser,
    screen,
  }) => {
    const logto = await stubLogto(browser);
    try {
      await browser.addInitScript(
        ({ appOrigin, key }) => {
          if (
            location.origin !== appOrigin ||
            location.pathname !== "/callback"
          )
            return;
          if (!new URLSearchParams(location.search).has("code")) return;
          sessionStorage.setItem(
            key,
            JSON.stringify({
              redirectUri: `${appOrigin}/callback`,
              codeVerifier: "fixture-verifier",
              state: "fixture-state",
            }),
          );
        },
        {
          appOrigin: app.baseUrl,
          key: `logto:${LOGTO_APP_ID}:signInSession`,
        },
      );
      await app.open("/callback?code=fixture-code&state=fixture-state");
      await logto.started;
      // Put the home entry before the callback entry, then go Back to it in the
      // same document while the exchange waits.
      await browser.evaluate(() => {
        history.replaceState(null, "", "/");
        history.pushState(null, "", "/callback?code=fixture-code");
        history.back();
        return null;
      });
      await expect
        .poll(() => browser.evaluate(() => location.pathname))
        .toBe("/");
      const entries = await browser.evaluate(() => history.length);
      logto.release(200);
      await expect
        .poll(() => browser.evaluate(() => localStorage.length))
        .toBeGreaterThan(0);
      expect(await browser.evaluate(() => location.pathname)).toBe("/");
      expect(await browser.evaluate(() => history.length)).toBe(entries);
      await expect(
        screen.getByRole("button", "Accept invitation"),
      ).toBeHidden();
    } finally {
      logto.release(200);
    }
  });

  for (const replacement of [
    "during sign-in",
    "same token during sign-in",
    "before sign-in",
    "after sign-in fails",
    "none",
  ]) {
    const usesFirstToken =
      replacement === "none" || replacement === "same token during sign-in";
    test(`resumes the correct invitation (${replacement})`, async ({
      app,
      browser,
      screen,
    }) => {
      const logto = await stubLogto(browser);
      const { accepted } = await captureAcceptances(browser);
      const signIn = screen.getByRole("button", "Sign in to accept");
      try {
        await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
        if (replacement === "before sign-in") {
          await openInvitationLink(browser, REPLACEMENT_TOKEN);
          await expect.poll(() => storedToken(browser)).toBe(null);
        }
        await signIn.click();
        await logto.started;
        if (
          replacement === "during sign-in" ||
          replacement === "same token during sign-in"
        ) {
          const token = usesFirstToken ? FIRST_TOKEN : REPLACEMENT_TOKEN;
          await expect.poll(() => storedToken(browser)).toBe(FIRST_TOKEN);
          await openInvitationLink(browser, token);
          await expect.poll(() => storedToken(browser)).toBe(token);
        }
        if (replacement === "after sign-in fails") {
          logto.release(503);
          await expect(
            screen.getByText("Sign-in did not start.", { exact: false }),
          ).toBeVisible();
          await openInvitationLink(browser, REPLACEMENT_TOKEN);
          await expect.poll(() => storedToken(browser)).toBe(null);
          await signIn.click();
        }
      } finally {
        logto.release(200);
      }

      const accept = screen.getByRole("button", "Accept invitation");
      await expect(accept).toBeVisible();
      await expect
        .poll(() => browser.evaluate(() => location.pathname))
        .toBe(INVITATION_PATH);
      expect(accepted).toEqual([]);

      await browser.reload();
      await expect(accept).toBeVisible();
      expect(accepted).toEqual([]);
      if (replacement === "during sign-in") {
        await app.screenshot(
          "replacement-invitation-after-callback-and-reload",
        );
      }
      await accept.click();
      await expect(
        screen.getByRole(
          "heading",
          usesFirstToken ? ACCOUNT.name : REPLACEMENT_ACCOUNT.name,
          { level: 1 },
        ),
      ).toBeVisible();
      expect(accepted).toEqual([
        usesFirstToken ? FIRST_TOKEN : REPLACEMENT_TOKEN,
      ]);
      await expect.poll(() => storedToken(browser)).toBe(null);
    });
  }
});

describe("billing invitation acceptance", () => {
  test("keeps the first acceptance pending after switching away and back", async ({
    app,
    browser,
    screen,
  }) => {
    await seedFixtureSession(browser, app.baseUrl);
    const fixture = await captureAcceptances(browser, { holdFirst: true });
    const accept = screen.getByRole("button", "Accept invitation");
    try {
      await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
      await accept.click();
      await fixture.firstStarted;
      await expect(accept).toBeDisabled();

      await openInvitationLink(browser, REPLACEMENT_TOKEN);
      await expect(accept).toBeEnabled();
      await openInvitationLink(browser, FIRST_TOKEN);
      await app.screenshot("first-invitation-reopened-after-replacement");
      await expect(accept).toBeDisabled();
      await expect(accept).toHaveAttribute("aria-busy", "true");
      await browser.evaluate(() => {
        document
          .querySelector<HTMLButtonElement>("main .actions button")
          ?.click();
        return null;
      });
      expect(fixture.accepted).toEqual([FIRST_TOKEN]);

      fixture.releaseFirst();
      await expect(
        screen.getByRole("heading", ACCOUNT.name, { level: 1 }),
      ).toBeVisible();
      expect(await browser.evaluate(() => location.pathname)).toBe(
        `/billing/${ACCOUNT.billingAccountId}`,
      );
      expect(fixture.accepted).toEqual([FIRST_TOKEN]);
      await app.screenshot("reopened-invitation-accepted-account");
    } finally {
      fixture.releaseFirst();
    }
  });

  test("keeps acceptance pending when the same invitation reopens", async ({
    app,
    browser,
    screen,
  }) => {
    await seedFixtureSession(browser, app.baseUrl);
    const fixture = await captureAcceptances(browser, { holdFirst: true });
    const accept = screen.getByRole("button", "Accept invitation");
    try {
      await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
      await accept.click();
      await fixture.firstStarted;
      await expect(accept).toBeDisabled();

      await openInvitationLink(browser, FIRST_TOKEN);
      await expect(accept).toBeDisabled();
      await browser.evaluate(() => {
        document
          .querySelector<HTMLButtonElement>("main .actions button")
          ?.click();
        return null;
      });
      await app.screenshot("same-invitation-pending-after-reopen");
      expect(fixture.accepted).toEqual([FIRST_TOKEN]);

      fixture.releaseFirst();
      await expect(
        screen.getByRole("heading", ACCOUNT.name, { level: 1 }),
      ).toBeVisible();
      expect(await browser.evaluate(() => location.pathname)).toBe(
        `/billing/${ACCOUNT.billingAccountId}`,
      );
      expect(fixture.accepted).toEqual([FIRST_TOKEN]);
      await app.screenshot("same-invitation-accepted-account");
    } finally {
      fixture.releaseFirst();
    }
  });

  for (const reopen of [true, false]) {
    test(`${reopen ? "reopening the same invitation link keeps" : "the held acceptance keeps"} one history entry so Back returns to the billing list`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, { holdFirst: true });
      const accept = screen.getByRole("button", "Accept invitation");
      const label = reopen ? "reopened" : "control";
      try {
        await app.open("/billing");
        await expect(screen.getByText("No billing accounts yet")).toBeVisible();
        const listEntries = await browser.evaluate(() => history.length);
        await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
        await expect(accept).toBeVisible();
        const invitationEntries = await browser.evaluate(() => history.length);
        expect(invitationEntries).toBe(listEntries + 1);
        await accept.click();
        await fixture.firstStarted;
        await expect(accept).toBeDisabled();

        if (reopen) {
          // Opening the identical invitation link again in the same tab.
          await browser.evaluate((url) => {
            location.href = url;
            return null;
          }, `${app.baseUrl}${INVITATION_PATH}#token=${FIRST_TOKEN}`);
          await renderingTurns(browser);
          await expect
            .poll(() => browser.evaluate(() => location.hash))
            .toBe("");
        }
        await expect(accept).toBeDisabled();
        expect(await browser.evaluate(() => history.length)).toBe(
          invitationEntries,
        );
        expect(fixture.accepted).toEqual([FIRST_TOKEN]);
        await app.screenshot(`invitation-${label}-pending`);

        fixture.releaseFirst();
        await expect(
          screen.getByRole("heading", ACCOUNT.name, { level: 1 }),
        ).toBeVisible();
        expect(await browser.evaluate(() => location.pathname)).toBe(
          `/billing/${ACCOUNT.billingAccountId}`,
        );
        expect(await browser.evaluate(() => history.length)).toBe(
          invitationEntries,
        );
        expect(fixture.accepted).toEqual([FIRST_TOKEN]);
        await app.screenshot(`invitation-${label}-account`);

        await browser.back();
        await expect(
          screen.getByRole("link", /Example account.*Viewer/),
        ).toBeVisible();
        expect(await browser.evaluate(() => location.pathname)).toBe(
          "/billing",
        );
        expect(await browser.evaluate(() => history.length)).toBe(
          invitationEntries,
        );
        await app.screenshot(`invitation-${label}-back-to-list`);
      } finally {
        fixture.releaseFirst();
      }
    });
  }

  for (const eventFirst of [false, true]) {
    test(`keeps the replacement invitation when hashchange runs ${eventFirst ? "before" : "after"} the first success`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, { holdFirst: true });
      const accept = screen.getByRole("button", "Accept invitation");
      const replacementHash = `#token=${REPLACEMENT_TOKEN}`;
      try {
        await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
        await accept.click();
        await fixture.firstStarted;
        await expect(accept).toBeDisabled();
        if (!eventFirst) await app.screenshot("first-invitation-pending");
        await browser.evaluate((hash) => {
          history.replaceState(null, "", hash);
          return null;
        }, replacementHash);
        const dispatchHashChange = () =>
          browser.evaluate(() => {
            window.dispatchEvent(new HashChangeEvent("hashchange"));
            return null;
          });
        if (eventFirst) await dispatchHashChange();
        const historyLength = await browser.evaluate(() => history.length);
        fixture.releaseFirst();
        // Prove that the console handled the first success before any
        // assertion on the address: a late navigation cannot pass unseen.
        await firstAcceptanceHandled(browser, fixture);
        await expect(accept).toBeEnabled();
        expect(await browser.evaluate(() => location.pathname)).toBe(
          INVITATION_PATH,
        );
        expect(await browser.evaluate(() => history.length)).toBe(
          historyLength,
        );
        if (!eventFirst) {
          expect(await browser.evaluate(() => location.hash)).toBe(
            replacementHash,
          );
          await dispatchHashChange();
        }
        await expect.poll(() => browser.evaluate(() => location.hash)).toBe("");
        expect(await browser.evaluate(() => location.pathname)).toBe(
          INVITATION_PATH,
        );
        await expect(accept).toBeEnabled();
        if (!eventFirst) await app.screenshot("replacement-invitation-ready");
        await accept.click();
        await expect(
          screen.getByRole("heading", REPLACEMENT_ACCOUNT.name, { level: 1 }),
        ).toBeVisible();
        expect(fixture.accepted).toEqual([FIRST_TOKEN, REPLACEMENT_TOKEN]);
      } finally {
        fixture.releaseFirst();
      }
    });
  }

  test("keeps the invitation page when the success belongs to an earlier visit", async ({
    app,
    browser,
    screen,
  }) => {
    await seedFixtureSession(browser, app.baseUrl);
    const fixture = await captureAcceptances(browser, { holdFirst: true });
    const accept = screen.getByRole("button", "Accept invitation");
    try {
      await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
      await accept.click();
      await fixture.firstStarted;
      await expect(accept).toBeDisabled();

      // Leave and return in one task. The router handles `popstate` outside
      // React's event system, so React batches both updates and the invitation
      // page stays mounted for a later route visit.
      await browser.evaluate((invitationPath) => {
        history.pushState(null, "", "/billing");
        window.dispatchEvent(new PopStateEvent("popstate"));
        history.pushState(null, "", invitationPath);
        window.dispatchEvent(new PopStateEvent("popstate"));
        return null;
      }, INVITATION_PATH);
      await app.screenshot("invitation-after-leave-and-return");
      const historyLength = await browser.evaluate(() => history.length);

      fixture.releaseFirst();
      await firstAcceptanceHandled(browser, fixture);
      await expect(accept).toBeEnabled();
      expect(await browser.evaluate(() => location.pathname)).toBe(
        INVITATION_PATH,
      );
      expect(await browser.evaluate(() => location.hash)).toBe("");
      expect(await browser.evaluate(() => history.length)).toBe(historyLength);
      expect(fixture.accepted).toEqual([FIRST_TOKEN]);
      await app.screenshot("earlier-visit-success-ignored");

      // The membership change still reaches the account list.
      await screen.getByRole("link", "Not now").click();
      await expect(
        screen.getByRole("link", ACCOUNT.name, { exact: false }),
      ).toBeVisible();
    } finally {
      fixture.releaseFirst();
    }
  });

  for (const [description, hash] of [
    ["empty fragment", ""],
    ["tokenless fragment", "#anchor"],
    ["same-token fragment", `#token=${FIRST_TOKEN}`],
  ]) {
    test(`opens the accepted account with history replacement (${description})`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, { holdFirst: true });
      try {
        await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
        const accept = screen.getByRole("button", "Accept invitation");
        const historyLength = await browser.evaluate(() => history.length);
        await accept.click();
        await fixture.firstStarted;
        await browser.evaluate((path) => {
          history.replaceState(null, "", path);
          return null;
        }, INVITATION_PATH + hash);
        if (!hash) await app.screenshot("current-invitation-pending");
        fixture.releaseFirst();
        await expect(
          screen.getByRole("heading", ACCOUNT.name, { level: 1 }),
        ).toBeVisible();
        expect(await browser.evaluate(() => location.pathname)).toBe(
          `/billing/${ACCOUNT.billingAccountId}`,
        );
        expect(await browser.evaluate(() => history.length)).toBe(
          historyLength,
        );
        expect(fixture.accepted).toEqual([FIRST_TOKEN]);
        if (!hash) await app.screenshot("current-invitation-account");
      } finally {
        fixture.releaseFirst();
      }
    });
  }

  for (const [description, firstResponse] of [
    ["omitted account", {}],
    ["empty account", { billingAccount: {} }],
    ["whitespace ID", { billingAccount: { billingAccountId: " \t " } }],
  ] as const) {
    test(`recovers a successful invitation with a missing routing ID (${description})`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, { firstResponse });
      await app.open("/billing");
      await expect(screen.getByText("No billing accounts yet")).toBeVisible();
      expect(fixture.listReads()).toBe(1);
      // Enter through the sign-in return path without reloading the query client.
      await browser.evaluate(
        ({ key, token, path }) => {
          sessionStorage.setItem(key, token);
          history.pushState(null, "", path);
          window.dispatchEvent(new PopStateEvent("popstate"));
          return null;
        },
        {
          key: PENDING_INVITATION_KEY,
          token: FIRST_TOKEN,
          path: INVITATION_PATH,
        },
      );
      const accept = screen.getByRole("button", "Accept invitation");
      await expect(accept).toBeVisible();
      const screenshotName = description.replace(" ", "-").toLowerCase();
      await app.screenshot(`before-${screenshotName}-recovery`);
      await accept.click();
      await expect(screen.getByRole("main").getByRole("alert")).toHaveText(
        "You may have joined the billing account.",
      );
      await expect(accept).toHaveCount(0);
      expect(await browser.evaluate(() => location.pathname)).toBe(
        INVITATION_PATH,
      );
      expect(await storedToken(browser)).toBe(null);
      expect(fixture.accepted).toEqual([FIRST_TOKEN]);
      expect(fixture.listReads()).toBe(1);
      await app.screenshot(`after-${screenshotName}-recovery`);
      await screen.getByRole("link", "Go to your billing accounts").click();
      await expect(
        screen.getByRole("link", /Example account.*Viewer/),
      ).toBeVisible();
      expect(await browser.evaluate(() => location.pathname)).toBe("/billing");
      expect(fixture.listReads()).toBe(2);
    });
  }

  for (const succeeds of [true, false]) {
    const outcome = succeeds ? "success" : "failure";
    test(`preserves the open billing list route after a late acceptance ${outcome}`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
      await trackFixtureRequests(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, {
        holdFirst: true,
        firstResponse: succeeds ? { billingAccount: ACCOUNT } : null,
      });
      try {
        await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
        await screen.getByRole("button", "Accept invitation").click();
        await fixture.firstStarted;
        await screen.getByRole("link", "Return to billing accounts").click();
        const empty = screen.getByText("No billing accounts yet");
        await expect(empty).toBeVisible();
        expect(fixture.listReads()).toBe(1);
        const entry = await browser.evaluate(() => [
          location.href,
          history.length,
        ]);
        await app.screenshot(`billing-list-before-acceptance-${outcome}`);
        fixture.releaseFirst();
        if (succeeds) {
          await expect(
            screen.getByRole("link", /Example account.*Viewer/),
          ).toBeVisible();
        } else {
          // Sample after the app has handled the failure, including any
          // follow-up that it wrongly starts.
          await waitForHandledRequest(browser, "AcceptInvitation");
          await waitForIdleRequests(browser);
          await expect(empty).toBeVisible();
        }
        expect(fixture.listReads()).toBe(succeeds ? 2 : 1);
        expect(fixture.accepted).toEqual([FIRST_TOKEN]);
        expect(
          await browser.evaluate(() => [location.href, history.length]),
        ).toEqual(entry);
        await app.screenshot(`billing-list-after-acceptance-${outcome}`);
      } finally {
        fixture.releaseFirst();
      }
    });
  }

  for (const succeeds of [true, false]) {
    test(
      succeeds
        ? "replaces the first list read when acceptance succeeds after returning to billing accounts"
        : "keeps the first list read when acceptance fails after returning to billing accounts",
      async ({ app, browser, screen }) => {
        await seedFixtureSession(browser, app.baseUrl);
        await trackFixtureRequests(browser, app.baseUrl);
        const fixture = await captureAcceptances(browser, {
          holdFirst: true,
          holdFirstList: true,
          firstResponse: succeeds ? { billingAccount: ACCOUNT } : null,
        });
        try {
          await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
          await screen.getByRole("button", "Accept invitation").click();
          await fixture.firstStarted;
          await screen.getByRole("link", "Return to billing accounts").click();
          await fixture.firstListStarted;
          expect(fixture.listReads()).toBe(1);
          const entry = await browser.evaluate(() => [
            location.href,
            history.length,
          ]);
          const joined = screen.getByRole("link", /Example account.*Viewer/);
          fixture.releaseFirst();
          // The held list read stays pending, so wait for this request only.
          await waitForHandledRequest(browser, "AcceptInvitation");
          if (succeeds) {
            await expect(joined).toBeVisible();
          }

          fixture.releaseFirstList();
          await firstListHandled(browser, fixture);
          await waitForIdleRequests(browser);
          if (succeeds) {
            await expect(joined).toBeVisible();
          } else {
            await expect(
              screen.getByText("No billing accounts yet"),
            ).toBeVisible();
          }
          expect(fixture.listReads()).toBe(succeeds ? 2 : 1);
          expect(fixture.accepted).toEqual([FIRST_TOKEN]);
          expect(
            await browser.evaluate(() => [location.href, history.length]),
          ).toEqual(entry);
          await app.screenshot(
            succeeds
              ? "list-after-late-acceptance"
              : "list-after-acceptance-error",
          );
        } finally {
          fixture.releaseFirst();
          fixture.releaseFirstList();
        }
      },
    );
  }
});

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type InvitationActionView = {
  buttonFocused: boolean;
  buttonTop: number;
  buttonBottom: number;
  buttonVisible: boolean;
  alertTop: number | null;
  alertBottom: number | null;
  alertVisible: boolean;
  scrollY: number;
  viewportHeight: number;
};

/** Reports where the acceptance action and its failure alert sit. */
function invitationActionView(): InvitationActionView {
  const button = Array.from(
    document.querySelectorAll<HTMLButtonElement>("main button"),
  ).find((candidate) => candidate.textContent?.trim() === "Accept invitation");
  const alert = document.querySelector<HTMLElement>('main [role="alert"]');
  const buttonBox = button?.getBoundingClientRect();
  const alertBox = alert?.getBoundingClientRect();
  const inViewport = (box: DOMRect | undefined) =>
    box !== undefined &&
    box.top >= -0.5 &&
    box.bottom <= window.innerHeight + 0.5 &&
    box.left >= -0.5 &&
    box.right <= window.innerWidth + 0.5;
  return {
    buttonFocused: button !== undefined && document.activeElement === button,
    buttonTop: buttonBox?.top ?? -1,
    buttonBottom: buttonBox?.bottom ?? -1,
    buttonVisible: inViewport(buttonBox),
    alertTop: alertBox?.top ?? null,
    alertBottom: alertBox?.bottom ?? null,
    alertVisible: inViewport(alertBox),
    scrollY: window.scrollY,
    viewportHeight: window.innerHeight,
  };
}

describe("billing invitation acceptance focus", () => {
  for (const [width, height] of [
    [320, 440],
    [620, 320],
  ] as const) {
    test(`keeps the error and focused accept button visible after a retryable failure at ${width}x${height}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height });
      await seedFixtureSession(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, {
        firstFailure: { status: 503, code: "unavailable" },
      });
      await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);

      const accept = screen.getByRole("button", "Accept invitation");
      await expect(accept).toBeVisible();
      await accept.focus();
      await expect(accept).toBeFocused();
      const before = await browser.evaluate(invitationActionView);
      expect(before.buttonFocused, "the accept button starts focused").toBe(
        true,
      );
      expect(
        before.buttonVisible,
        "the accept button starts fully visible",
      ).toBe(true);
      expect(before.scrollY).toBe(0);

      await browser.keyboard.press("Enter");
      await expect(screen.getByRole("main").getByRole("alert")).toHaveText(
        "Delino Accounts is not available right now. Try again in a moment.",
      );
      await expect
        .poll(async () => {
          const view = await browser.evaluate(invitationActionView);
          return view.buttonFocused && view.buttonVisible && view.alertVisible;
        })
        .toBe(true);
      const after = await browser.evaluate(invitationActionView);
      expect(after.buttonFocused, "the retry action keeps focus").toBe(true);
      expect(after.viewportHeight).toBe(height);
      expect(after.buttonTop).toBeGreaterThanOrEqual(0);
      expect(after.buttonBottom).toBeLessThanOrEqual(after.viewportHeight);
      expect(after.alertTop).toBeGreaterThanOrEqual(0);
      expect(after.alertBottom).toBeLessThanOrEqual(after.viewportHeight);
      expect(after.scrollY).toBeGreaterThan(0);
      expect(fixture.accepted).toEqual([FIRST_TOKEN]);

      await browser.keyboard.press("Enter");
      await expect(
        screen.getByRole("heading", ACCOUNT.name, { level: 1 }),
      ).toBeVisible();
      expect(fixture.accepted).toEqual([FIRST_TOKEN, FIRST_TOKEN]);
    });
  }

  for (const width of [1280, 320]) {
    test(`moves focus to the recovery heading after an incomplete success at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await seedFixtureSession(browser, app.baseUrl);
      await captureAcceptances(browser, { firstResponse: {} });
      await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);

      const accept = screen.getByRole("button", "Accept invitation");
      await expect(accept).toBeVisible();
      await accept.focus();
      await expect(accept).toBeFocused();
      await browser.keyboard.press("Enter");

      await expect(screen.getByRole("main").getByRole("alert")).toHaveText(
        "You may have joined the billing account.",
      );
      await expect(accept).toHaveCount(0);
      const heading = screen.getByRole("heading", "Join the billing account", {
        level: 1,
      });
      await expect(heading).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(
        screen.getByRole("link", "Go to your billing accounts"),
      ).toBeFocused();
      expect(await browser.evaluate(() => location.pathname)).toBe(
        INVITATION_PATH,
      );
    });

    test(`moves focus to the replacement accept button when another invitation replaces the focused pending button at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await seedFixtureSession(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, { holdFirst: true });
      try {
        await app.open(`${INVITATION_PATH}#token=${FIRST_TOKEN}`);
        const accept = screen.getByRole("button", "Accept invitation");
        await expect(accept).toBeVisible();
        await accept.focus();
        await browser.keyboard.press("Enter");
        await fixture.firstStarted;
        await expect(accept).toBeDisabled();
        await expect(accept).toBeFocused();

        await openInvitationLink(browser, REPLACEMENT_TOKEN);
        const replacement = screen.getByRole("button", "Accept invitation");
        await expect(replacement).toBeEnabled();
        await expect(replacement).toBeFocused();

        await browser.keyboard.press("Enter");
        await expect(
          screen.getByRole("heading", REPLACEMENT_ACCOUNT.name, { level: 1 }),
        ).toBeVisible();
        expect(fixture.accepted).toEqual([FIRST_TOKEN, REPLACEMENT_TOKEN]);
      } finally {
        fixture.releaseFirst();
      }
    });
  }
});

test("malformed invitation emails stay in the dialog without an RPC", async ({
  app,
  browser,
  screen,
}) => {
  const billingAccountId = "0193a1b2-0000-7000-8000-000000000001";
  await seedFixtureSession(browser, app.baseUrl);
  const invitationRequests: string[] = [];
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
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
    if (method === "CreateInvitation") {
      invitationRequests.push(route.request.postData ?? "");
    }
    const body =
      method === "GetBillingAccount"
        ? toBinary(
            GetBillingAccountResponseSchema,
            create(GetBillingAccountResponseSchema, {
              billingAccount: {
                billingAccountId,
                name: "Example account",
                callerRole: BillingAccountRole.OWNER,
              },
            }),
          )
        : new Uint8Array();
    await route.fulfill({ contentType: "application/proto", headers, body });
  });

  await app.open(`/billing/${billingAccountId}`);
  await screen.getByRole("link", "Members").click();
  await screen.getByRole("button", "Invite by email").click();
  const dialog = screen.getByRole("dialog", "Invite by email");
  const email = dialog.getByRole("textbox", "Email");
  const send = dialog.getByRole("button", "Send invitation");
  for (const [address, screenshot] of [
    ["a..b@example.test", "invitation-email-double-dot"],
    ["<a@b>", "invitation-email-angle-brackets"],
    ["‹a@b›", "invitation-email-angle-quotes"],
  ] as const) {
    await email.fill(address);
    await send.click();
    await expect(dialog).toBeVisible();
    await expect(email).toHaveAttribute("aria-invalid", "true");
    await expect(
      dialog.getByText("Enter an email address like name@example.com."),
    ).toBeVisible();
    expect(invitationRequests).toHaveLength(0);
    await app.screenshot(screenshot);
  }

  await email.fill("a.b@example.test");
  await send.click();
  await expect(dialog).toBeHidden();
  expect(invitationRequests).toHaveLength(1);
  // The route API exposes the protobuf body as a string. This request is ASCII.
  const sent = fromBinary(
    CreateInvitationRequestSchema,
    new TextEncoder().encode(invitationRequests[0]),
  );
  expect(sent.email).toBe("a.b@example.test");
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

      await seedFixtureSession(browser, app.baseUrl);
      const fixture = await captureAcceptances(browser, {
        firstResponse: null,
      });

      const invitation = `${app.baseUrl}${"/".repeat(slashes)}billing/invitations/accept?source=fixture`;
      const initialUrl = `${invitation}#token=${FIRST_TOKEN}`;
      await app.open(initialUrl);
      const accept = screen.getByRole("button", "Accept invitation");
      await expect(accept).toBeVisible();
      await expectAddress(invitation, initialUrl);
      await accept.tap();
      const error = screen.getByRole("main").getByRole("alert");
      await expect(error).toBeVisible();
      await app.screenshot("accounts-before-replacement");
      await browser.evaluate((token) => {
        location.replace(`#token=${token}`);
        return null;
      }, REPLACEMENT_TOKEN);
      await expect(error).toBeHidden();
      await expectAddress(invitation, initialUrl);
      await app.screenshot("accounts-after-replacement");
      await accept.tap();
      await expect(
        screen.getByRole("heading", REPLACEMENT_ACCOUNT.name, { level: 1 }),
      ).toBeVisible();
      expect(fixture.accepted).toEqual([FIRST_TOKEN, REPLACEMENT_TOKEN]);
    });
  }
});

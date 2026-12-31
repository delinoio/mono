// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { screen } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { click, setupBillingTest } from "./testing/billing-harness.ts";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

setupBillingTest();

describe("sign-in", () => {
  test.each(["/", "/billing", "/billing/account"])(
    "starts sign-in once on entry to %s",
    async (path) => {
      const { signIns } = renderApp(path, { signedIn: false, strict: true });
      await screen.findByRole("button", { name: "Sign in with Delino" });
      expect(signIns).toHaveLength(1);
    },
  );

  test("a build without Logto shows that sign-in is not configured", async () => {
    renderApp("/billing", {
      signedIn: false,
      config: {
        apiOrigin: "https://accounts.api.test",
        logto: undefined,
      },
    });
    expect(
      await screen.findByText("Sign-in is not configured for this build."),
    ).toBeTruthy();
  });

  test("the home page keeps the billing link while signed out", async () => {
    renderApp("/", { signedIn: false });
    expect(
      await screen.findByRole("heading", { name: "Delino Accounts", level: 1 }),
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Manage billing" }).getAttribute("href"),
    ).toBe("/billing");
    expect(
      screen.getByRole("link", { name: /Manage account/ }).getAttribute("href"),
    ).toBe("/account");
    expect(
      screen
        .getByRole("link", { name: "Manage passkeys" })
        .getAttribute("href"),
    ).toBe("/account/security");
  });

  test("an unknown path shows the not-found page", async () => {
    renderApp("/billing/a/b");
    expect(
      await screen.findByRole("heading", { name: "Page not found" }),
    ).toBeTruthy();
  });
});

describe("ended session", () => {
  const SESSION_ENDED = "Your session ended. Sign in again.";

  test("an Unauthenticated answer offers the sign-in redirect and no retry", async () => {
    const api = createFakeApi();
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("token expired", Code.Unauthenticated),
    );
    const { signIns } = renderApp("/billing", { api });
    expect(await screen.findByText(SESSION_ENDED)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(signIns).toHaveLength(0);
    await click(screen.getByRole("button", { name: "Sign in with Delino" }));
    expect(signIns).toHaveLength(1);
  });

  test("a token source without a token offers the sign-in redirect", async () => {
    // The Logto SDK keeps isAuthenticated true after a failed refresh, and
    // the app's own transport then throws Unauthenticated before any request.
    const { signIns } = renderApp("/billing", {
      appTransport: true,
      getAccessToken: async () => undefined,
    });
    expect(await screen.findByText(SESSION_ENDED)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    await click(screen.getByRole("button", { name: "Sign in with Delino" }));
    expect(signIns).toHaveLength(1);
  });

  test("an Unavailable answer keeps the retry button and offers no sign-in", async () => {
    const api = createFakeApi();
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("down", Code.Unavailable),
    );
    const { signIns } = renderApp("/billing", { api });
    expect(
      await screen.findByText(/Delino Accounts is not available/),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Sign in with Delino" })).toBe(
      null,
    );
    await click(screen.getByRole("button", { name: "Try again" }));
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    expect(signIns).toHaveLength(0);
  });
});

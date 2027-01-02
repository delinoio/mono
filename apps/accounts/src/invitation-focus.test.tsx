// SPDX-License-Identifier: Apache-2.0
import { describe, expect, rs, test } from "@rstest/core";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { holdAcceptance, setupBillingTest } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  INVITATION_TOKEN,
  OUTSIDER,
  OUTSIDER_EMAIL,
} from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * The invitation page replaces its acceptance controls after an incomplete
 * success and when another invitation link replaces the selected token.
 * Keyboard focus must not drop to the page body in either transition.
 */

const INVITATION_PATH = "/billing/invitations/accept";
const REPLACEMENT_TOKEN = "bai_replacement-token";

setupBillingTest();

describe("invitation acceptance focus", () => {
  test.each([
    ["omitted account", {}],
    ["empty account", { billingAccount: {} }],
    ["whitespace account ID", { billingAccount: { billingAccountId: " \t " } }],
  ] as const)(
    "moves focus to the recovery heading after an incomplete success (%s)",
    async (_name, response) => {
      const api = createFakeApi();
      const held = holdAcceptance();
      api.transport = createRouterTransport(({ service }) => {
        service(BillingAccountService, {
          async acceptInvitation() {
            await held.promise;
            return response;
          },
        });
      });
      renderApp(`${INVITATION_PATH}#token=${INVITATION_TOKEN}`, { api });
      try {
        const accept = await screen.findByRole<HTMLButtonElement>("button", {
          name: "Accept invitation",
        });
        await act(async () => accept.focus());
        expect(document.activeElement).toBe(accept);
        await act(async () => {
          fireEvent.click(accept);
        });
        expect(accept.hasAttribute("data-pending")).toBe(true);
        expect(document.activeElement).toBe(accept);

        held.resolve();
        const main = within(screen.getByRole("main"));
        const alert = await main.findByRole("alert");
        expect(alert.textContent).toBe(
          "You may have joined the billing account.",
        );
        const heading = main.getByRole("heading", {
          name: "Join the billing account",
          level: 1,
        });
        await waitFor(() => expect(document.activeElement).toBe(heading));
        expect(heading.tabIndex).toBe(-1);
        expect(
          screen.getByRole("link", { name: "Go to your billing accounts" }),
        ).toBeTruthy();
      } finally {
        held.resolve();
      }
    },
  );

  test("moves focus to the replacement accept button when another invitation replaces the focused pending button", async () => {
    const api = createFakeApi();
    api.userId = OUTSIDER;
    api.addInvitationToken(
      INVITATION_TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.VIEWER,
      OUTSIDER_EMAIL,
    );
    const held = holdAcceptance();
    api.gates.set(`AcceptInvitation:${INVITATION_TOKEN}`, held.promise);
    renderApp(`${INVITATION_PATH}#token=${INVITATION_TOKEN}`, { api });
    try {
      const accept = await screen.findByRole<HTMLButtonElement>("button", {
        name: "Accept invitation",
      });
      await act(async () => accept.focus());
      await act(async () => {
        fireEvent.click(accept);
      });
      expect(accept.hasAttribute("data-pending")).toBe(true);
      expect(document.activeElement).toBe(accept);

      await act(async () => {
        window.location.hash = `token=${REPLACEMENT_TOKEN}`;
        window.dispatchEvent(new HashChangeEvent("hashchange"));
      });
      await settle(30);
      const replacement = screen.getByRole<HTMLButtonElement>("button", {
        name: "Accept invitation",
      });
      expect(replacement).not.toBe(accept);
      expect(replacement.disabled).toBe(false);
      await waitFor(() => expect(document.activeElement).toBe(replacement));
    } finally {
      api.gates.delete(`AcceptInvitation:${INVITATION_TOKEN}`);
      held.resolve();
    }
  });

  test("keeps focus on another control when a replacement invitation arrives", async () => {
    const api = createFakeApi();
    const held = holdAcceptance();
    api.gates.set(`AcceptInvitation:${INVITATION_TOKEN}`, held.promise);
    renderApp(`${INVITATION_PATH}#token=${INVITATION_TOKEN}`, { api });
    try {
      const accept = await screen.findByRole<HTMLButtonElement>("button", {
        name: "Accept invitation",
      });
      await act(async () => accept.focus());
      await act(async () => {
        fireEvent.click(accept);
      });
      const language = screen.getByRole("combobox", { name: "Language" });
      await act(async () => language.focus());

      await act(async () => {
        window.location.hash = `token=${REPLACEMENT_TOKEN}`;
        window.dispatchEvent(new HashChangeEvent("hashchange"));
      });
      await settle(30);
      expect(
        screen.getByRole("button", { name: "Accept invitation" }),
      ).not.toBe(accept);
      expect(document.activeElement).toBe(language);
    } finally {
      api.gates.delete(`AcceptInvitation:${INVITATION_TOKEN}`);
      held.resolve();
    }
  });

  test("reveals the focused accept button when a retryable failure inserts the alert", async () => {
    const api = createFakeApi();
    api.failNext.set(
      "AcceptInvitation",
      new ConnectError("down", Code.Unavailable),
    );
    renderApp(`${INVITATION_PATH}#token=${INVITATION_TOKEN}`, { api });
    const accept = await screen.findByRole<HTMLButtonElement>("button", {
      name: "Accept invitation",
    });
    const scrollIntoView = rs.fn();
    accept.scrollIntoView = scrollIntoView;
    await act(async () => accept.focus());
    expect(document.activeElement).toBe(accept);

    await act(async () => {
      fireEvent.click(accept);
    });

    const main = within(screen.getByRole("main"));
    const alert = await main.findByRole("alert");
    expect(alert.textContent).toBe(
      "Delino Accounts is not available right now. Try again in a moment.",
    );
    expect(document.activeElement).toBe(accept);
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
  });

  test("keeps focus on another control when an incomplete success arrives", async () => {
    const api = createFakeApi();
    const held = holdAcceptance();
    api.transport = createRouterTransport(({ service }) => {
      service(BillingAccountService, {
        async acceptInvitation() {
          await held.promise;
          return {};
        },
      });
    });
    renderApp(`${INVITATION_PATH}#token=${INVITATION_TOKEN}`, { api });
    try {
      const accept = await screen.findByRole<HTMLButtonElement>("button", {
        name: "Accept invitation",
      });
      await act(async () => accept.focus());
      await act(async () => {
        fireEvent.click(accept);
      });
      const language = screen.getByRole("combobox", { name: "Language" });
      await act(async () => language.focus());

      held.resolve();
      const main = within(screen.getByRole("main"));
      expect((await main.findByRole("alert")).textContent).toBe(
        "You may have joined the billing account.",
      );
      expect(document.activeElement).toBe(language);
    } finally {
      held.resolve();
    }
  });
});

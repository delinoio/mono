// SPDX-License-Identifier: Apache-2.0
import { describe, expect, rs, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
import {
  ProductBillingAction,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { createQueryClient } from "./api.ts";
import {
  calls,
  click,
  openTab,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  createFakeApi,
  type FakeApi,
} from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

const PERSONAL_SLUG = "alex-kim";
const PERSONAL_HINT = "Unlink your personal organization to continue.";

setupBillingTest();

function deletionStatusReads(api: FakeApi) {
  return api.calls.filter((call) => call.method === "GetAccountDeletionStatus")
    .length;
}

/**
 * Models the server's personal organization billing flag: linking the
 * personal slug sets it and unlinking later clears it.
 */
function syncPersonalBilling(api: FakeApi) {
  const unary = api.transport.unary.bind(api.transport);
  api.transport.unary = async (method, ...args) => {
    const response = await unary(method, ...args);
    if (method.name === "SetProductBilling") {
      const request = args[3] as {
        organizationSlug: string;
        action: ProductBillingAction;
      };
      if (request.organizationSlug === PERSONAL_SLUG) {
        api.personalBillingLinked =
          request.action === ProductBillingAction.LINK;
      }
    }
    return response;
  };
}

function personalLinks(api: FakeApi) {
  const account = api.accounts.get(ACCOUNT_ID)!;
  const seed = account.linked[0]!;
  const organizationId = `directory-${PERSONAL_SLUG}`;
  account.linked = [
    ServiceId.OWNSAND,
    ServiceId.SANDRUN,
    ServiceId.SANDFLOW,
    ServiceId.GATEWAY,
  ].map((service) => ({
    ...seed,
    service,
    organizationId,
    organizationName: PERSONAL_SLUG,
    organizationSlug: PERSONAL_SLUG,
    status: {
      ...seed.status!,
      service,
      organizationId,
    },
  }));
}

async function navigateToOrganizations() {
  const nav = await screen.findByRole("navigation", {
    name: "Accounts navigation",
  });
  await click(within(nav).getByRole("link", { name: "Billing accounts" }));
  await click(await screen.findByRole("link", { name: /Acme Robotics/ }));
  await openTab("Organizations");
  await settle();
}

async function returnToDangerZone() {
  const nav = await screen.findByRole("navigation", {
    name: "Accounts navigation",
  });
  await click(within(nav).getByRole("link", { name: "Danger zone" }));
}

function deleteButton() {
  return screen.getByRole("button", {
    name: "Delete account",
  }) as HTMLButtonElement;
}

describe("Danger zone personal organization billing refresh", () => {
  test("clears the blocker after unlinking the personal organization without reloading", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    api.userId = ADMIN;
    api.personalBillingLinked = true;
    personalLinks(api);
    syncPersonalBilling(api);

    renderApp("/account/danger", { api, queryClient: createQueryClient() });
    await screen.findByText("Personal organization billing");
    await waitFor(() => {
      expect(deleteButton().disabled).toBe(true);
      expect(
        screen.getByRole("button", {
          name: "Delete account",
          description: PERSONAL_HINT,
        }),
      ).toBeTruthy();
    });
    expect(deletionStatusReads(api)).toBe(1);

    await navigateToOrganizations();
    await type(
      screen.getByRole("textbox", { name: "Organization slug" }),
      PERSONAL_SLUG,
    );
    await click(screen.getByRole("button", { name: "Unlink services" }));
    await waitFor(() =>
      expect(calls(api, "SetProductBilling")).toMatchObject([
        {
          organizationSlug: PERSONAL_SLUG,
          action: ProductBillingAction.UNLINK,
        },
      ]),
    );
    await screen.findByText("No linked organizations");

    await returnToDangerZone();
    await waitFor(() => {
      expect(deletionStatusReads(api)).toBe(2);
      expect(deleteButton().disabled).toBe(false);
    });
    expect(screen.queryByText("Personal organization billing")).toBeNull();
    expect(screen.queryByText(PERSONAL_HINT)).toBeNull();
    expect(calls(api, "DeleteAccount")).toHaveLength(0);
  });

  test("adds the blocker after linking the personal organization without reloading", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    api.userId = ADMIN;
    api.personalBillingLinked = false;
    api.accounts.get(ACCOUNT_ID)!.linked = [];
    syncPersonalBilling(api);

    renderApp("/account/danger", { api, queryClient: createQueryClient() });
    await waitFor(() => {
      expect(deleteButton().disabled).toBe(false);
    });
    expect(screen.queryByText("Personal organization billing")).toBeNull();
    expect(deletionStatusReads(api)).toBe(1);

    await navigateToOrganizations();
    await screen.findByText("No linked organizations");
    await type(
      screen.getByRole("textbox", { name: "Organization slug" }),
      PERSONAL_SLUG,
    );
    await click(screen.getByRole("button", { name: "Link services" }));
    await waitFor(() =>
      expect(calls(api, "SetProductBilling")).toMatchObject([
        {
          organizationSlug: PERSONAL_SLUG,
          action: ProductBillingAction.LINK,
        },
      ]),
    );

    await returnToDangerZone();
    await waitFor(() => {
      expect(deletionStatusReads(api)).toBe(2);
      expect(deleteButton().disabled).toBe(true);
    });
    expect(
      await screen.findByText("Personal organization billing"),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "Delete account",
        description: PERSONAL_HINT,
      }),
    ).toBeTruthy();
    expect(calls(api, "DeleteAccount")).toHaveLength(0);
  });
});

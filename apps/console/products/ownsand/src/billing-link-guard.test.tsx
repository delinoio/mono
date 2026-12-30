// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  BillingService,
  type GetBillingStatusResponse,
  type ListLinkableBillingAccountsResponse,
} from "@delino/ownsand-protos/v1/billing_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/** Records each request per method name on top of the unlinked mock API. */
function unlinkedTransport() {
  const mock = createMockTransport({
    billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
  });
  const linkRequests: unknown[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "LinkBillingAccount") {
        linkRequests.push(rest[3]);
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, linkRequests };
}

test.each([true, false])(
  "shared billing uses Accounts when linked is %s",
  async (linked) => {
    const slug = linked ? "studio" : "018f0000-0000-7000-8000-00000000abcd";
    const organizationPath = linked ? "/orgs/studio" : `/orgs/~${slug}`;
    renderConsole(`${organizationPath}/ownsand/settings?tab=billing`, {
      mount: { organizationPath, organizationId: MOCK_IDS.acme },
      transport: linked ? createMockTransport() : unlinkedTransport().transport,
    });
    const section = within(
      await screen.findByRole("region", { name: "Billing" }, WAIT),
    );
    expect(await section.findByText(slug, {}, WAIT)).toBeTruthy();
    expect(
      (
        await section.findByRole("link", { name: /Manage billing/ })
      ).getAttribute("href"),
    ).toBe("https://accounts.delino.io/billing");
    if (linked) {
      expect(await section.findByRole("table", {}, WAIT)).toBeTruthy();
    } else {
      expect(
        (
          await section.findByRole(
            "link",
            { name: "Link a billing account" },
            WAIT,
          )
        ).getAttribute("href"),
      ).toBe("https://accounts.delino.io/billing");
    }
    expect(
      section.queryByRole("button", { name: /link (a )?billing account/i }),
    ).toBeNull();
  },
  TEST_SETUP_MS,
);

async function openLinkDialog() {
  const opener = await screen.findByRole(
    "button",
    { name: "Link a billing account" },
    WAIT,
  );
  await act(async () => {
    fireEvent.click(opener);
  });
  const dialog = await screen.findByRole(
    "dialog",
    { name: "Link a billing account" },
    WAIT,
  );
  // Find outside act: a findBy wait inside act logs act warnings.
  const [first] = await within(dialog).findAllByRole("radio", {}, WAIT);
  await act(async () => {
    fireEvent.click(first!);
  });
  await settle();
  return dialog;
}

describe("billing link submit guard", () => {
  test(
    "a cached linked status stops the link request before the dialog rerenders",
    async () => {
      const { transport, linkRequests } = unlinkedTransport();
      const queryClient = new QueryClient({
        defaultOptions: {
          queries: { retry: false, staleTime: Infinity },
          mutations: { retry: false },
        },
      });
      renderConsole(SETTINGS, { transport, queryClient });
      const dialog = await openLinkDialog();

      const [statusQuery] = queryClient.getQueryCache().findAll({
        queryKey: createConnectQueryKey({
          schema: BillingService.method.getBillingStatus,
          cardinality: undefined,
        }),
      });
      const queryKey = statusQuery!.queryKey;
      const unlinked =
        queryClient.getQueryData<GetBillingStatusResponse>(queryKey);
      expect(unlinked?.billing?.linked).toBe(false);

      // The cache write and the click run in one turn, so no render happens
      // between them and only the submit-time read can see the link.
      await act(async () => {
        queryClient.setQueryData<GetBillingStatusResponse>(queryKey, {
          ...unlinked!,
          billing: { ...unlinked!.billing!, linked: true },
        });
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      await settle(100);

      expect(linkRequests).toHaveLength(0);
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "an unlinked cached status sends one request with the selected account",
    async () => {
      const { transport, linkRequests } = unlinkedTransport();
      renderConsole(SETTINGS, { transport });
      const dialog = await openLinkDialog();

      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      await screen.findByRole(
        "button",
        { name: "Unlink billing account" },
        WAIT,
      );

      expect(linkRequests).toHaveLength(1);
      expect(linkRequests[0]).toMatchObject({
        organizationId: MOCK_IDS.acme,
        billingAccountId: MOCK_IDS.acmeBillingAccount,
      });
    },
    TEST_SETUP_MS + 10_000,
  );
});

const newQueryClient = () =>
  new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });

/** The cached query of the accounts that the open link dialog lists. */
function accountsQuery(queryClient: QueryClient) {
  // The closed dialog leaves a skipped query without data in the cache.
  const query = queryClient
    .getQueryCache()
    .findAll({
      queryKey: createConnectQueryKey({
        schema: BillingService.method.listLinkableBillingAccounts,
        cardinality: undefined,
      }),
    })
    .find((candidate) => candidate.state.data !== undefined);
  return query!;
}

/**
 * Replaces the cached account list with the accounts that `keep` accepts and
 * submits in the same turn, so the dialog cannot render the new list first.
 */
async function replaceAccountsAndSubmit(
  queryClient: QueryClient,
  dialog: HTMLElement,
  keep: (billingAccountId: string) => boolean,
) {
  const { queryKey } = accountsQuery(queryClient);
  const current =
    queryClient.getQueryData<ListLinkableBillingAccountsResponse>(queryKey)!;
  await act(async () => {
    queryClient.setQueryData<ListLinkableBillingAccountsResponse>(queryKey, {
      ...current,
      billingAccounts: current.billingAccounts.filter((account) =>
        keep(account.billingAccountId),
      ),
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
  });
  await settle(100);
}

describe("billing link account list guard", () => {
  test(
    "keeps dialog focus while the account list has a terminal error and restores a radio after recovery",
    async () => {
      const mock = unlinkedTransport();
      let failList = false;
      const transport: Transport = {
        ...mock.transport,
        async unary(method, ...rest) {
          if (failList && method.name === "ListLinkableBillingAccounts") {
            throw new ConnectError(
              "account list denied",
              Code.PermissionDenied,
            );
          }
          return mock.transport.unary(method, ...rest);
        },
      };
      const queryClient = newQueryClient();
      renderConsole(SETTINGS, { transport, queryClient });
      const dialog = await openLinkDialog();
      const [radio] = within(dialog).getAllByRole("radio");
      await act(async () => {
        radio!.focus();
      });

      const { queryKey } = accountsQuery(queryClient);
      failList = true;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey, exact: true });
      });
      await within(dialog).findByRole("alert", {}, WAIT);
      expect(document.activeElement).not.toBe(document.body);
      expect(dialog.contains(document.activeElement)).toBe(true);

      failList = false;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey, exact: true });
      });
      const [restoredRadio] = await within(dialog).findAllByRole(
        "radio",
        {},
        WAIT,
      );
      await waitFor(
        () => expect(document.activeElement).toBe(restoredRadio),
        WAIT,
      );
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a list that omits the selected account stops the request before the dialog rerenders",
    async () => {
      const { transport, linkRequests } = unlinkedTransport();
      const queryClient = newQueryClient();
      renderConsole(SETTINGS, { transport, queryClient });
      const dialog = await openLinkDialog();

      await replaceAccountsAndSubmit(
        queryClient,
        dialog,
        (id) => id !== MOCK_IDS.acmeBillingAccount,
      );

      expect(linkRequests).toHaveLength(0);
      expect(
        within(dialog).getByText("Choose a billing account."),
      ).toBeTruthy();
      const [remaining, ...others] = within(dialog).getAllByRole("radio");
      expect(others).toHaveLength(0);
      expect(remaining!.getAttribute("aria-checked")).toBe("false");

      await act(async () => {
        fireEvent.click(remaining!);
      });
      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      await screen.findByRole(
        "button",
        { name: "Unlink billing account" },
        WAIT,
      );

      expect(linkRequests).toHaveLength(1);
      expect(linkRequests[0]).toMatchObject({
        billingAccountId: MOCK_IDS.labBillingAccount,
      });
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a new list that keeps the selected account sends one request for it",
    async () => {
      const { transport, linkRequests } = unlinkedTransport();
      const queryClient = newQueryClient();
      renderConsole(SETTINGS, { transport, queryClient });
      const dialog = await openLinkDialog();

      await replaceAccountsAndSubmit(
        queryClient,
        dialog,
        (id) => id === MOCK_IDS.acmeBillingAccount,
      );

      expect(linkRequests).toHaveLength(1);
      expect(linkRequests[0]).toMatchObject({
        billingAccountId: MOCK_IDS.acmeBillingAccount,
      });
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a terminal list error in the cache stops the request before the dialog rerenders",
    async () => {
      const { transport, linkRequests } = unlinkedTransport();
      const queryClient = newQueryClient();
      renderConsole(SETTINGS, { transport, queryClient });
      const dialog = await openLinkDialog();

      await act(async () => {
        accountsQuery(queryClient).setState({
          status: "error",
          error: new ConnectError("denied", Code.PermissionDenied),
        });
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      await settle(100);

      expect(linkRequests).toHaveLength(0);
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a transient list failure keeps the cached selection submittable",
    async () => {
      const mock = unlinkedTransport();
      let failList = false;
      const transport: Transport = {
        ...mock.transport,
        async unary(method, ...rest) {
          if (failList && method.name === "ListLinkableBillingAccounts") {
            throw new ConnectError("list unavailable", Code.Unavailable);
          }
          return mock.transport.unary(method, ...rest);
        },
      };
      const queryClient = newQueryClient();
      renderConsole(SETTINGS, { transport, queryClient });
      const dialog = await openLinkDialog();

      const { queryKey } = accountsQuery(queryClient);
      failList = true;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey, exact: true });
      });
      await within(dialog).findByText(/The last refresh failed/, {}, WAIT);

      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      await screen.findByRole(
        "button",
        { name: "Unlink billing account" },
        WAIT,
      );

      expect(mock.linkRequests).toHaveLength(1);
      expect(mock.linkRequests[0]).toMatchObject({
        billingAccountId: MOCK_IDS.acmeBillingAccount,
      });
    },
    TEST_SETUP_MS + 10_000,
  );
});

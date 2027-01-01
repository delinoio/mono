// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  BillingMeter,
  BillingService,
  type GetBillingStatusResponse,
  type GetBillingUsageResponse,
  type UnlinkBillingAccountRequest,
} from "@delino/ownsand-protos/v1/billing_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import {
  DEFAULT_WAIT_MS,
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
  USAGE_TABLE_NAME,
} from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };
const UNLINK_ERROR_WAIT_MS = 3_000;

const ADMIN = "user-admin-jun";
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;
/** The UTC month boundary that the account change crosses. */
const JANUARY_MS = Date.UTC(2027, 0, 1);
/** Long enough that the console's rollover timer does not fire in a test. */
const BEFORE_JANUARY_MS = JANUARY_MS - 3_600_000;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  rs.useRealTimers();
});

/**
 * A transport whose GetBillingUsage fails with `unavailable` while
 * `state.failUsage` is set. It records every request per method name.
 */
function usageFailingTransport(mock: Transport = createMockTransport()) {
  const state = { failUsage: true, calls: {} as Record<string, number> };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      state.calls[method.name] = (state.calls[method.name] ?? 0) + 1;
      if (method.name === "GetBillingUsage" && state.failUsage) {
        throw new ConnectError("usage is unavailable", Code.Unavailable);
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, state };
}

const billing = () => screen.findByRole("region", { name: "Billing" });

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

describe("the unlink action without usage", () => {
  test(
    "the owner can unlink while the usage is loading",
    async () => {
      const mock = createMockTransport();
      const status = await createClient(BillingService, mock).getBillingStatus({
        organizationId: MOCK_IDS.acme,
      });
      expect(status.billingAccountId).toBe(MOCK_IDS.acmeBillingAccount);
      const unlinkRequests: UnlinkBillingAccountRequest[] = [];
      const recording: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "UnlinkBillingAccount") {
            unlinkRequests.push(rest[3] as UnlinkBillingAccountRequest);
          }
          return mock.unary(method, ...rest);
        },
      };
      const { transport, calls } = holdingTransport(
        ["GetBillingUsage"],
        undefined,
        recording,
      );
      renderConsole(SETTINGS, { transport });
      const section = await billing();
      await within(section).findByRole("status", {
        name: "Loading the billing usage",
      });
      await waitFor(() => expect(calls.GetBillingUsage).toHaveLength(1), WAIT);
      const unlink = within(section).getByRole("button", {
        name: "Unlink billing account",
      });
      await click(unlink);
      const dialog = await screen.findByRole("alertdialog");
      expect(
        within(dialog).getByRole("heading", {
          name: "Unlink the billing account?",
        }),
      ).toBeTruthy();

      // The confirmation must submit while the usage request is still held.
      await click(
        within(dialog).getByRole("button", { name: "Unlink billing account" }),
      );
      await within(section).findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      );
      expect(unlinkRequests).toHaveLength(1);
      expect(unlinkRequests[0]!.organizationId).toBe(MOCK_IDS.acme);
      expect(unlinkRequests[0]!.expectedBillingAccountId).toBe(
        status.billingAccountId,
      );
      expect(calls.GetBillingUsage).toHaveLength(1);
      expect(screen.queryByRole("alertdialog")).toBeNull();

      await act(async () => {
        for (const call of calls.GetBillingUsage) call.settle();
      });
    },
    WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "the owner can open the confirmation after a usage error, and the retry stays",
    async () => {
      const { transport, state } = usageFailingTransport();
      renderConsole(SETTINGS, { transport });
      const section = await billing();
      const retry = await within(section).findByRole("button", {
        name: "Try again",
      });
      const unlink = within(section).getByRole("button", {
        name: "Unlink billing account",
      });
      await click(unlink);
      const dialog = await screen.findByRole("alertdialog");
      expect(
        within(dialog).getByRole("heading", {
          name: "Unlink the billing account?",
        }),
      ).toBeTruthy();
      await click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      expect(state.calls.UnlinkBillingAccount).toBeUndefined();

      // The retry loads the usage, and the unlink action stays.
      state.failUsage = false;
      await click(retry);
      await within(section).findByText(
        "Acme Robotics billing",
        undefined,
        WAIT,
      );
      expect(
        within(section).getByRole("button", { name: "Unlink billing account" }),
      ).toBeTruthy();
      expect(
        within(section).queryByRole("button", { name: "Try again" }),
      ).toBeNull();
    },
    2 * WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "confirming after a usage error unlinks once and shows the unlinked view",
    async () => {
      const { transport, state } = usageFailingTransport();
      renderConsole(SETTINGS, { transport });
      const section = await billing();
      // The unlink action does not depend on the usage, so wait for the
      // usage error itself before the confirmation.
      const notice = await within(section).findByRole("alert", undefined, WAIT);
      expect(notice.textContent).toContain(
        "OwnSand is not available right now.",
      );
      within(notice).getByRole("button", { name: "Try again" });
      await click(
        within(section).getByRole("button", { name: "Unlink billing account" }),
      );
      const dialog = await screen.findByRole("alertdialog");
      // The error is still on the page at the time of the confirmation.
      expect(notice.isConnected).toBe(true);
      await click(
        within(dialog).getByRole("button", { name: "Unlink billing account" }),
      );
      await within(section).findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      );
      expect(state.calls.UnlinkBillingAccount).toBe(1);
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(
        within(section).queryByRole("button", {
          name: "Unlink billing account",
        }),
      ).toBeNull();
      expect(
        within(section).queryByRole("button", { name: "Try again" }),
      ).toBeNull();
    },
    WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test.each(["status refresh", "cached status and confirm click"])(
    "an external unlink dismisses the confirmation after a %s",
    async (update) => {
      const mock = createMockTransport();
      const client = createClient(BillingService, mock);
      const { transport, seen } = holdingTransport([], undefined, mock);
      const { queryClient } = renderConsole(SETTINGS, { transport });
      const content = within(await billing());
      await content.findByText("Acme Robotics billing", undefined, WAIT);
      await click(
        content.getByRole("button", { name: "Unlink billing account" }),
      );
      const dialog = await screen.findByRole("alertdialog", {
        name: "Unlink Acme Robotics billing?",
      });

      const organization = { organizationId: MOCK_IDS.acme };
      await client.unlinkBillingAccount(organization);
      const statusQuery = {
        queryKey: createConnectQueryKey({
          schema: BillingService.method.getBillingStatus,
          cardinality: undefined,
        }),
      };
      if (update === "status refresh") {
        await act(() => queryClient.invalidateQueries(statusQuery));
      } else {
        const status = await client.getBillingStatus(organization);
        const confirm = within(dialog).getByRole("button", {
          name: "Unlink billing account",
        });
        // The click reads the updated cache before React can close the dialog.
        await act(async () => {
          queryClient.setQueriesData(statusQuery, status);
          fireEvent.click(confirm);
        });
      }

      await content.findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      );
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(seen.UnlinkBillingAccount).toBeUndefined();
    },
    2 * WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "relinking hides stale usage and preserves the captured unlink target",
    async () => {
      // Read the first account before a UTC month boundary and the second
      // one after it. Only the clock is synthetic; the timers stay real.
      rs.useFakeTimers({ toFake: ["Date"] });
      rs.setSystemTime(BEFORE_JANUARY_MS);
      const mock = createMockTransport();
      const client = createClient(BillingService, mock);
      const organizationId = MOCK_IDS.acme;
      const accountA = MOCK_IDS.acmeBillingAccount;
      const accountB = MOCK_IDS.labBillingAccount;
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      const requestedIds: (string | undefined)[] = [];
      let statusCalls = 0;
      let holdUsage = false;
      let failUsage = false;
      const fixture: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus") statusCalls++;
          if (method.name === "UnlinkBillingAccount") {
            requestedIds.push(
              (rest[3] as UnlinkBillingAccountRequest).expectedBillingAccountId,
            );
          }
          if (method.name === "GetBillingUsage" && failUsage) {
            throw new ConnectError("usage is unavailable", Code.Unavailable);
          }
          const response = await mock.unary(method, ...rest);
          if (method.name === "GetBillingUsage") {
            const usage =
              response.message as unknown as GetBillingUsageResponse;
            if (usage.billingAccountId === accountB) {
              usage.meterUsages = [
                {
                  ...usage.meterUsages[0]!,
                  meter: BillingMeter.CLASS_A_RPC,
                  quantity: 9_999n,
                  amountUsdMicros: 2_500_000n,
                },
              ];
            }
          }
          return response;
        },
      };
      const { transport, calls, seen } = holdingTransport(
        ["GetBillingUsage"],
        () => holdUsage,
        fixture,
      );
      renderConsole(SETTINGS, { transport, queryClient });
      const section = await billing();
      const content = within(section);
      const previousTable = { name: "Usage in December 2026 (UTC)" };
      const currentTable = { name: "Usage in January 2027 (UTC)" };
      await content.findByText("Acme Robotics billing", undefined, WAIT);
      expect(content.getByText("42,517.3 credits")).toBeTruthy();
      expect(content.getByText("1,166.794 credits")).toBeTruthy();
      expect(content.getByRole("table", previousTable)).toBeTruthy();

      // The dialog's captured name is outside the usage section.
      const expectPreviousUsageHidden = () => {
        expect(content.queryByText("Acme Robotics billing")).toBeNull();
        expect(content.queryByText("42,517.3 credits")).toBeNull();
        expect(content.queryByText("1,166.794 credits")).toBeNull();
        expect(content.queryByRole("table", previousTable)).toBeNull();
      };
      const unlink = () =>
        content.getByRole("button", { name: "Unlink billing account" });
      const retry = { name: "Try again" };
      const confirm = (dialog: HTMLElement) =>
        click(
          within(dialog).getByRole("button", {
            name: "Unlink billing account",
          }),
        );

      const refreshStatus = () =>
        act(() =>
          queryClient.invalidateQueries({
            queryKey: createConnectQueryKey({
              schema: BillingService.method.getBillingStatus,
              cardinality: undefined,
            }),
          }),
        );
      await refreshStatus();
      expect(seen.GetBillingUsage).toBe(1);
      expect(content.getByText("Acme Robotics billing")).toBeTruthy();

      await click(unlink());
      const opening = await screen.findByRole("alertdialog", {
        name: "Unlink Acme Robotics billing?",
      });
      await client.unlinkBillingAccount({ organizationId });
      await client.linkBillingAccount({
        organizationId,
        billingAccountId: accountB,
      });
      holdUsage = true;
      await refreshStatus();
      await content.findByRole("status", {
        name: "Loading the billing usage",
      });
      await waitFor(() => expect(calls.GetBillingUsage).toHaveLength(1), WAIT);
      expectPreviousUsageHidden();
      expect(
        within(opening).getByRole("heading", {
          name: "Unlink Acme Robotics billing?",
        }),
      ).toBeTruthy();

      holdUsage = false;
      failUsage = true;
      await act(async () => {
        calls.GetBillingUsage![0]!.settle(
          new ConnectError("usage is unavailable", Code.Unavailable),
        );
      });
      await content.findByRole("button", retry);
      expectPreviousUsageHidden();

      const priorStatusCalls = statusCalls;
      await confirm(opening);
      await screen.findByText(
        "The linked billing account changed. Review the current account and confirm again.",
      );
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      expect(statusCalls).toBeGreaterThan(priorStatusCalls);
      expect(requestedIds).toEqual([accountA]);
      expect(
        (await client.getBillingStatus({ organizationId })).billingAccountId,
      ).toBe(accountB);
      expectPreviousUsageHidden();
      expect(content.getAllByRole("button", retry)).toHaveLength(1);

      await click(unlink());
      const newOpening = await screen.findByRole("alertdialog", {
        name: "Unlink the billing account?",
      });
      await click(within(newOpening).getByRole("button", { name: "Cancel" }));
      failUsage = false;
      rs.setSystemTime(JANUARY_MS + 5_000);
      await click(await content.findByRole("button", retry));
      await content.findByText("Research lab credits", undefined, WAIT);
      expect(content.getByText("-1,234.567 credits (debt)")).toBeTruthy();
      expect(
        content.getByText("2,500 credits", { selector: "dd" }),
      ).toBeTruthy();
      expect(
        within(content.getByRole("table", currentTable)).getByText(
          "9,999 calls",
        ),
      ).toBeTruthy();
      expectPreviousUsageHidden();
      expect(content.queryByRole("button", retry)).toBeNull();

      await click(unlink());
      await confirm(
        await screen.findByRole("alertdialog", {
          name: "Unlink Research lab credits?",
        }),
      );
      await content.findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      );
      expect(requestedIds).toEqual([accountA, accountB]);
    },
    4 * WAIT.timeout + 8 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test("relinking back to a cached account requests fresh usage", async () => {
    const mock = createMockTransport();
    const client = createClient(BillingService, mock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const { transport, seen } = holdingTransport([], undefined, mock);
    const organizationId = MOCK_IDS.acme;
    const relink = async (billingAccountId: string) => {
      await client.unlinkBillingAccount({ organizationId });
      await client.linkBillingAccount({ organizationId, billingAccountId });
      await act(() =>
        queryClient.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: BillingService.method.getBillingStatus,
            cardinality: undefined,
          }),
        }),
      );
    };

    renderConsole(SETTINGS, { transport, queryClient });
    const content = within(await billing());
    await content.findByText("Acme Robotics billing");
    await relink(MOCK_IDS.labBillingAccount);
    await content.findByText("Research lab credits");
    await relink(MOCK_IDS.acmeBillingAccount);
    await content.findByText("Acme Robotics billing");
    await waitFor(() => expect(seen.GetBillingUsage).toBe(3), WAIT);
    expect(content.queryByText("Research lab credits")).toBeNull();
  });

  test("a transient refresh failure keeps usage for the same account", async () => {
    const { transport, state } = usageFailingTransport();
    state.failUsage = false;
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    renderConsole(SETTINGS, { transport, queryClient });
    const content = within(await billing());
    await content.findByText("Acme Robotics billing");

    state.failUsage = true;
    await act(() =>
      queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: BillingService.method.getBillingUsage,
          cardinality: undefined,
        }),
      }),
    );
    await content.findByRole("button", { name: "Try again" });
    expect(content.getByText("Acme Robotics billing")).toBeTruthy();
    expect(content.getByRole("table", { name: USAGE_TABLE_NAME })).toBeTruthy();
  });

  test(
    "a transient usage refresh failure keeps the account name in the unlink confirmation",
    async () => {
      rs.useFakeTimers({ toFake: ["Date"] });
      const mock = createMockTransport();
      let failUsage: Code | undefined;
      const calls = { usage: 0, unlink: 0 };
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingUsage") {
            calls.usage += 1;
            if (failUsage !== undefined) {
              throw new ConnectError("usage refresh failed", failUsage);
            }
          }
          if (method.name === "UnlinkBillingAccount") calls.unlink += 1;
          return mock.unary(method, ...rest);
        },
      };
      // The default console stale time. A tab return after it refreshes both
      // the status and the usage.
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false, staleTime: 10_000 } },
      });
      renderConsole(SETTINGS, { transport, queryClient });
      const content = within(await billing());
      const unlink = () =>
        content.getByRole("button", { name: "Unlink billing account" });
      const openAndCancel = async (name: string) => {
        await click(unlink());
        const dialog = await screen.findByRole("alertdialog", { name });
        await click(within(dialog).getByRole("button", { name: "Cancel" }));
        await waitFor(
          () => expect(screen.queryByRole("alertdialog")).toBeNull(),
          WAIT,
        );
      };
      const tabReturn = async () => {
        rs.setSystemTime(Date.now() + 11_000);
        await act(async () => {
          window.dispatchEvent(new Event("visibilitychange"));
        });
      };

      await content.findByText("Acme Robotics billing", undefined, WAIT);
      await openAndCancel("Unlink Acme Robotics billing?");

      failUsage = Code.Internal;
      const beforeFailure = calls.usage;
      await tabReturn();
      await waitFor(() => expect(calls.usage).toBe(beforeFailure + 1), WAIT);
      await content.findByRole("button", { name: "Try again" });
      expect(content.getByText("Acme Robotics billing")).toBeTruthy();
      await openAndCancel("Unlink Acme Robotics billing?");

      // A terminal error hides the loaded account, so the confirmation falls
      // back to the unnamed title.
      failUsage = Code.PermissionDenied;
      const beforeTerminal = calls.usage;
      await tabReturn();
      await waitFor(() => expect(calls.usage).toBe(beforeTerminal + 1), WAIT);
      await waitFor(
        () => expect(content.queryByText("Acme Robotics billing")).toBeNull(),
        WAIT,
      );
      await openAndCancel("Unlink the billing account?");

      failUsage = undefined;
      const beforeRecovery = calls.usage;
      await tabReturn();
      await waitFor(() => expect(calls.usage).toBe(beforeRecovery + 1), WAIT);
      await content.findByText("Acme Robotics billing", undefined, WAIT);
      await waitFor(
        () =>
          expect(
            content.queryByRole("button", { name: "Try again" }),
          ).toBeNull(),
        WAIT,
      );
      await openAndCancel("Unlink Acme Robotics billing?");
      expect(calls.unlink).toBe(0);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test("an admin sees usage when status omits the account ID", async () => {
    const transport = createMockTransport({ userId: ADMIN });
    const client = createClient(BillingService, transport);
    const status = await client.getBillingStatus({
      organizationId: MOCK_IDS.acme,
    });
    expect(status.billingAccountId).toBeUndefined();
    renderConsole(SETTINGS, { transport });
    const content = within(await billing());
    await content.findByText("Acme Robotics billing");
    expect(content.getByRole("table", { name: USAGE_TABLE_NAME })).toBeTruthy();
  });

  test(
    "an admin relink requests usage for the new link",
    async () => {
      const mock = createMockTransport({ userId: ADMIN });
      let linked = true;
      let accountName = "Acme Robotics billing";
      const linkedAccount: Transport = {
        ...mock,
        async unary(method, ...rest) {
          const response = await mock.unary(method, ...rest);
          if (method.name === "GetBillingStatus") {
            (response.message as GetBillingStatusResponse).billing!.linked =
              linked;
          }
          if (method.name === "GetBillingUsage") {
            (response.message as GetBillingUsageResponse).billingAccountName =
              accountName;
          }
          return response;
        },
      };
      let holdUsage = false;
      const { transport, calls, seen } = holdingTransport(
        ["GetBillingUsage"],
        () => holdUsage,
        linkedAccount,
      );
      // The cached usage stays fresh for the whole test.
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false, staleTime: Infinity } },
      });
      const readStatus = () =>
        act(() =>
          queryClient.invalidateQueries({
            queryKey: createConnectQueryKey({
              schema: BillingService.method.getBillingStatus,
              cardinality: undefined,
            }),
          }),
        );

      renderConsole(SETTINGS, { transport, queryClient });
      const content = within(await billing());
      await content.findByText("Acme Robotics billing", undefined, WAIT);

      linked = false;
      await readStatus();
      await content.findByText(/No billing account is linked/, undefined, WAIT);
      expect(seen.GetBillingUsage).toBe(1);

      linked = true;
      accountName = "Research lab credits";
      holdUsage = true;
      await readStatus();
      await waitFor(() => expect(calls.GetBillingUsage).toHaveLength(1), WAIT);
      await content.findByRole("status", { name: "Loading the billing usage" });
      expect(content.queryByText("Acme Robotics billing")).toBeNull();
      expect(
        content.queryByRole("table", { name: USAGE_TABLE_NAME }),
      ).toBeNull();

      await act(async () => calls.GetBillingUsage![0]!.settle());
      await content.findByText("Research lab credits", undefined, WAIT);
      expect(seen.GetBillingUsage).toBe(2);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test("an unlinked organization skips usage", async () => {
    const { transport, state } = usageFailingTransport(
      createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
      }),
    );
    renderConsole(SETTINGS, { transport });
    const section = await billing();
    await within(section).findByRole("button", {
      name: "Link a billing account",
    });
    expect(state.calls.GetBillingUsage).toBeUndefined();
  });

  test("the owner cannot confirm with a status that has no linked account ID", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        return method.name === "GetBillingStatus"
          ? {
              ...response,
              message: { ...response.message, billingAccountId: undefined },
            }
          : response;
      },
    };
    renderConsole(SETTINGS, { transport });
    const section = await billing();
    const unlink = await within(section).findByRole("button", {
      name: "Unlink billing account",
    });
    expect((unlink as HTMLButtonElement).disabled).toBe(true);
    await click(unlink);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  test(
    "the owner can unlink after a transient status refresh failure",
    async () => {
      const mock = createMockTransport();
      let failStatus = false;
      const unlinkRequests: UnlinkBillingAccountRequest[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus" && failStatus) {
            throw new ConnectError("status is unavailable", Code.Unavailable);
          }
          if (method.name === "UnlinkBillingAccount") {
            unlinkRequests.push(rest[3] as UnlinkBillingAccountRequest);
          }
          return mock.unary(method, ...rest);
        },
      };
      const { queryClient } = renderConsole(SETTINGS, { transport });
      const section = await billing();
      const content = within(section);
      await content.findByText("Acme Robotics billing", undefined, WAIT);

      failStatus = true;
      await act(() =>
        queryClient.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: BillingService.method.getBillingStatus,
            cardinality: undefined,
          }),
        }),
      );
      await content.findByText(/The last refresh failed/, undefined, WAIT);

      await click(
        content.getByRole("button", { name: "Unlink billing account" }),
      );
      const dialog = await screen.findByRole("alertdialog");
      expect(unlinkRequests).toHaveLength(0);
      failStatus = false;
      await click(
        within(dialog).getByRole("button", { name: "Unlink billing account" }),
      );
      await content.findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      );
      expect(unlinkRequests).toHaveLength(1);
      expect(unlinkRequests[0]!.expectedBillingAccountId).toBe(
        MOCK_IDS.acmeBillingAccount,
      );
    },
    2 * WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a terminal status refresh failure leaves no unlink action",
    async () => {
      const mock = createMockTransport();
      let failStatus = false;
      const unlinkRequests: UnlinkBillingAccountRequest[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus" && failStatus) {
            throw new ConnectError("no access", Code.PermissionDenied);
          }
          if (method.name === "UnlinkBillingAccount") {
            unlinkRequests.push(rest[3] as UnlinkBillingAccountRequest);
          }
          return mock.unary(method, ...rest);
        },
      };
      const { queryClient } = renderConsole(SETTINGS, { transport });
      const content = within(await billing());
      await content.findByRole(
        "button",
        { name: "Unlink billing account" },
        WAIT,
      );

      failStatus = true;
      await act(() =>
        queryClient.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: BillingService.method.getBillingStatus,
            cardinality: undefined,
          }),
        }),
      );
      await waitFor(
        () =>
          expect(
            content.queryByRole("button", { name: "Unlink billing account" }),
          ).toBeNull(),
        WAIT,
      );
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(unlinkRequests).toHaveLength(0);
    },
    2 * WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a failed unlink keeps the confirmation open with the error",
    async () => {
      const base = usageFailingTransport();
      const transport: Transport = {
        ...base.transport,
        async unary(method, ...rest) {
          if (method.name === "UnlinkBillingAccount") {
            throw new ConnectError("the unlink failed", Code.Unavailable);
          }
          return base.transport.unary(method, ...rest);
        },
      };
      renderConsole(SETTINGS, { transport });
      const section = await billing();
      await click(
        await within(section).findByRole("button", {
          name: "Unlink billing account",
        }),
      );
      const dialog = await screen.findByRole("alertdialog");
      await click(
        within(dialog).getByRole("button", { name: "Unlink billing account" }),
      );
      await waitFor(
        () =>
          expect(
            screen.getByRole("alertdialog").querySelector(".notice-error"),
          ).not.toBeNull(),
        { timeout: UNLINK_ERROR_WAIT_MS },
      );
      expect(
        within(section).queryByRole("button", {
          name: "Link a billing account",
        }),
      ).toBeNull();
    },
    UNLINK_ERROR_WAIT_MS + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test("an admin has no unlink action after a usage error", async () => {
    const { transport } = usageFailingTransport(
      createMockTransport({ userId: ADMIN }),
    );
    renderConsole(SETTINGS, { transport });
    const section = await billing();
    await within(section).findByRole("button", { name: "Try again" });
    expect(
      within(section).queryByRole("button", { name: "Unlink billing account" }),
    ).toBeNull();
  });
});

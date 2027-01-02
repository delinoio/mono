// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  focusManager,
  type InfiniteData,
  onlineManager,
  QueryClient,
} from "@tanstack/react-query";
import {
  EnrollmentTokenState,
  InvitationState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  MemberService,
  type ListInvitationsResponse,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  DeviceService,
  type EnrollmentToken,
  type ListEnrollmentTokensResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { toast } from "delino-ui/toast";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  FIRST_REVOCATION_ID,
  INVITATION_PREFIX,
  revokeCollisionTransport,
  SECOND_REVOCATION_ID,
  TOKEN_PREFIX,
} from "./mock/revoke-collision-fixture.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  onlineManager.setOnline(true);
  // The toaster and its announcers are module state outside the rendered tree.
  // Remove the live regions: the UI SDK writes an announcement 100 ms after
  // the toast, and a cleared region would receive a pending write in the next
  // test.
  toast.dismiss();
  for (const announcer of document.querySelectorAll(
    "[data-ui-sdk-announcer]",
  )) {
    announcer.remove();
  }
});

/** A transport that counts the revoke requests and fails the first `failures`. */
function revokeTransport(method: string, failures = 0) {
  const mock = createMockTransport();
  const state = { calls: 0 };
  const transport: Transport = {
    ...mock,
    async unary(m, ...rest) {
      if (m.name === method) {
        state.calls += 1;
        if (state.calls <= failures) {
          throw new ConnectError("revoke failed", Code.Unavailable);
        }
      }
      return mock.unary(m, ...rest);
    },
  };
  return { transport, state };
}

async function press(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

const noticeIn = (dialog: HTMLElement) => dialog.querySelector(".notice-error");

test.each([InvitationState.ACCEPTED, InvitationState.EXPIRED])(
  "blocks a stale confirmation click after the list cache changes to state %s",
  async (invitationState) => {
    const { transport, state } = revokeTransport("RevokeInvitation");
    const queryClient = new QueryClient();
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`, { transport, queryClient });

    await press(
      await screen.findByRole("button", {
        name: "Revoke Member invitation osi_7f3a",
      }),
    );
    const confirm = within(await screen.findByRole("alertdialog")).getByRole(
      "button",
      { name: "Revoke invitation" },
    );
    const list = queryClient.getQueryCache().find({
      queryKey: createConnectQueryKey({
        schema: MemberService.method.listInvitations,
        cardinality: "infinite",
      }),
      exact: false,
    });
    expect(list).toBeDefined();

    await act(async () => {
      queryClient.setQueryData<InfiniteData<ListInvitationsResponse>>(
        list!.queryKey,
        (data) =>
          data && {
            ...data,
            pages: data.pages.map((page) => ({
              ...page,
              invitations: page.invitations.map((invitation) => ({
                ...invitation,
                state: invitationState,
              })),
            })),
          },
      );
      // React still shows the old confirmation when this click arrives.
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });

    expect(state.calls).toBe(0);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  },
);

interface EnrollmentTokenTarget {
  queryClient: QueryClient;
  state: { calls: number };
  confirm: HTMLElement;
  /** Writes a new state for the selected token into the cached list. */
  changeState: (next: EnrollmentTokenState) => void;
  /** Drops the selected token from the cached list. */
  omitToken: () => void;
}

/** Opens the confirmation for the first pending enrollment token. */
async function openTokenConfirmation(): Promise<EnrollmentTokenTarget> {
  const { transport, state } = revokeTransport("RevokeEnrollmentToken");
  const { enrollmentToken } = await createClient(
    DeviceService,
    transport,
  ).createEnrollmentToken({
    organizationId: MOCK_IDS.acme,
    ttl: { seconds: 3600n },
  });
  const queryClient = new QueryClient();
  renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
    transport,
    queryClient,
  });
  const prefix = enrollmentToken.slice(0, 8);
  await press(
    await screen.findByRole("button", {
      name: new RegExp(`Revoke.*${prefix}`),
    }),
  );
  const confirm = within(await screen.findByRole("alertdialog")).getByRole(
    "button",
    { name: "Revoke token" },
  );
  const updateTokens = (
    update: (tokens: EnrollmentToken[]) => EnrollmentToken[],
  ) => {
    const list = queryClient.getQueryCache().find({
      queryKey: createConnectQueryKey({
        schema: DeviceService.method.listEnrollmentTokens,
        cardinality: "infinite",
      }),
      exact: false,
    });
    expect(list).toBeDefined();
    queryClient.setQueryData<InfiniteData<ListEnrollmentTokensResponse>>(
      list!.queryKey,
      (data) =>
        data && {
          ...data,
          pages: data.pages.map((page) => ({
            ...page,
            tokens: update(page.tokens),
          })),
        },
    );
  };
  const changeState = (next: EnrollmentTokenState) =>
    updateTokens((tokens) =>
      tokens.map((token) =>
        token.tokenPrefix === prefix ? { ...token, state: next } : token,
      ),
    );
  const omitToken = () => updateTokens(() => []);
  return { queryClient, state, confirm, changeState, omitToken };
}

describe.each([
  EnrollmentTokenState.USED,
  EnrollmentTokenState.EXPIRED,
  EnrollmentTokenState.REVOKED,
])("an enrollment token whose loaded row changes to state %s", (tokenState) => {
  test("blocks a stale confirmation click before React renders", async () => {
    const { state, confirm, changeState } = await openTokenConfirmation();

    await act(async () => {
      changeState(tokenState);
      // React still shows the old confirmation when this click arrives.
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });

    expect(state.calls).toBe(0);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  test("closes the open confirmation without a click", async () => {
    const { state, changeState } = await openTokenConfirmation();

    await act(async () => changeState(tokenState));

    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(state.calls).toBe(0);
  });
});

describe("an enrollment token that a complete refresh omits", () => {
  test("blocks a stale confirmation click before React renders", async () => {
    const { state, confirm, omitToken } = await openTokenConfirmation();

    await act(async () => {
      omitToken();
      // React still shows the old confirmation when this click arrives.
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });

    expect(state.calls).toBe(0);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  test("closes the open confirmation without a click", async () => {
    const { state, omitToken } = await openTokenConfirmation();

    await act(async () => omitToken());

    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(state.calls).toBe(0);
  });
});

/** A transport whose ListEnrollmentTokens returns one controlled row. */
function tokenListTransport() {
  const mock = createMockTransport();
  const state = {
    revokes: 0,
    rows: [] as EnrollmentToken[],
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "RevokeEnrollmentToken") state.revokes += 1;
      if (method.name === "ListEnrollmentTokens") {
        const response = await mock.unary(method, ...rest);
        return {
          ...response,
          message: {
            ...response.message,
            tokens: state.rows,
            nextPageToken: "",
          },
        };
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, state };
}

/** Opens the confirmation for one pending row of a controlled token list. */
async function openTokenListConfirmation() {
  const { transport, state } = tokenListTransport();
  const { token } = await createClient(
    DeviceService,
    transport,
  ).createEnrollmentToken({
    organizationId: MOCK_IDS.acme,
    ttl: { seconds: 3600n },
  });
  expect(token).toBeDefined();
  const target = token!;
  state.rows = [target];
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
    transport,
    queryClient,
  });
  await press(
    await screen.findByRole("button", {
      name: new RegExp(`Revoke.*${target.tokenPrefix}`),
    }),
  );
  const confirm = within(await screen.findByRole("alertdialog")).getByRole(
    "button",
    { name: "Revoke token" },
  );
  return { queryClient, state, confirm, token: target };
}

describe.each([
  ["revoked", EnrollmentTokenState.REVOKED],
  ["used", EnrollmentTokenState.USED],
  ["expired", EnrollmentTokenState.EXPIRED],
  ["omitted", undefined],
] as const)(
  "an enrollment token whose window-focus refresh shows it %s",
  (_label, nextState) => {
    test("retires the stale confirmation and sends no revocation", async () => {
      const { queryClient, state, confirm, token } =
        await openTokenListConfirmation();
      state.rows =
        nextState === undefined ? [] : [{ ...token, state: nextState }];

      const queryKey = createConnectQueryKey({
        schema: DeviceService.method.listEnrollmentTokens,
        cardinality: "infinite",
      });
      const list = queryClient.getQueryCache().find({
        queryKey,
        exact: false,
      });
      expect(list).toBeDefined();
      const previousData = list!.state.data;

      let settle!: () => void;
      const refreshed = new Promise<void>((resolve) => {
        settle = resolve;
      });
      let stop: () => void = () => {};
      const check = () => {
        if (
          list!.state.data !== previousData &&
          list!.state.fetchStatus === "idle"
        ) {
          stop();
          settle();
        }
      };
      stop = queryClient.getQueryCache().subscribe((event) => {
        if (event.query === list) check();
      });
      check();

      try {
        await act(async () => {
          focusManager.setFocused(false);
          focusManager.setFocused(true);
          await refreshed;
          // The refresh reached the cache while the old confirmation stays up.
          expect(confirm.isConnected).toBe(true);
          fireEvent.click(confirm);
        });
      } finally {
        focusManager.setFocused(undefined);
      }

      expect(state.revokes).toBe(0);
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    });
  },
);

/** A transport that can hold its token list read and refuses every revocation. */
function offlineTokenListTransport() {
  const mock = createMockTransport();
  const state = {
    revocations: 0,
    rows: [] as EnrollmentToken[],
    holdList: false,
    heldList: false,
    releaseList: undefined as (() => void) | undefined,
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "RevokeEnrollmentToken") {
        state.revocations += 1;
        throw new ConnectError("revocation refused", Code.Unavailable);
      }
      if (method.name === "ListEnrollmentTokens") {
        if (state.holdList) {
          state.holdList = false;
          state.heldList = true;
          await new Promise<void>((resolve) => {
            state.releaseList = resolve;
          });
        }
        const response = await mock.unary(method, ...rest);
        return {
          ...response,
          message: {
            ...response.message,
            tokens: state.rows,
            nextPageToken: "",
          },
        };
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, state };
}

describe.each([
  ["used", EnrollmentTokenState.USED],
  ["expired", EnrollmentTokenState.EXPIRED],
] as const)(
  "an enrollment token whose held refresh marks it %s while revocation is queued offline",
  (_label, nextState) => {
    test("discards the queued revocation before reconnect", async () => {
      const { transport, state } = offlineTokenListTransport();
      const { token } = await createClient(
        DeviceService,
        transport,
      ).createEnrollmentToken({
        organizationId: MOCK_IDS.acme,
        ttl: { seconds: 3600n },
      });
      expect(token).toBeDefined();
      const target = token!;
      state.rows = [target];
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      await press(
        await screen.findByRole("button", {
          name: new RegExp(`Revoke.*${target.tokenPrefix}`),
        }),
      );
      const confirm = within(await screen.findByRole("alertdialog")).getByRole(
        "button",
        { name: "Revoke token" },
      );

      state.holdList = true;
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await waitFor(() => expect(state.heldList).toBe(true));

      await act(async () => onlineManager.setOnline(false));
      await press(confirm);
      expect(state.revocations).toBe(0);
      expect(screen.getByRole("alertdialog")).toBeTruthy();

      state.rows = [{ ...target, state: nextState }];
      await act(async () => state.releaseList?.());
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

      await act(async () => onlineManager.setOnline(true));
      await settle(60);
      expect(state.revocations).toBe(0);
    });
  },
);

interface Flow {
  name: string;
  method: string;
  path: string;
  /** The row's visible state after a revoke, and the dialog's names. */
  prefix: string;
  title: string;
  confirm: string;
  success: string;
  /** Prepares the page and returns the transport. */
  prepare: (transport: Transport) => Promise<void>;
  /** The text that identifies the row after the revoke succeeded. */
  revokedText: RegExp;
}

const FLOWS: Flow[] = [
  {
    name: "enrollment token",
    method: "RevokeEnrollmentToken",
    path: `/orgs/${MOCK_IDS.acme}/enrollment-tokens`,
    prefix: "ose_",
    title: "Revoke token",
    confirm: "Revoke token",
    success: "Token revoked.",
    prepare: async (transport) => {
      await createClient(DeviceService, transport).createEnrollmentToken({
        organizationId: MOCK_IDS.acme,
        ttl: { seconds: 3600n },
      });
    },
    revokedText: /Revoked/,
  },
  {
    name: "invitation",
    method: "RevokeInvitation",
    path: `/orgs/${MOCK_IDS.acme}/members`,
    prefix: "osi_7f3a",
    title: "Revoke invitation",
    confirm: "Revoke invitation",
    success: "Invitation revoked.",
    prepare: async () => {},
    revokedText: /No pending invitations/,
  },
];

describe.each(FLOWS)("revoking a $name", (flow) => {
  async function start(failures = 0) {
    const { transport, state } = revokeTransport(flow.method, failures);
    await flow.prepare(transport);
    renderConsole(flow.path, { transport });
    await screen.findByRole("heading", { level: 1 });
    await settle(60);
    return state;
  }

  /** The row's Revoke button; a pending row is the only one with it. */
  const revokeButton = () => screen.getByRole("button", { name: /Revoke/ });

  async function open() {
    await press(revokeButton());
    return screen.findByRole("alertdialog", {
      name: new RegExp(`^${flow.title} ${flow.prefix}.*…\\?$`),
    });
  }

  test("asks first, with Cancel focused, and sends no request until confirmed", async () => {
    const state = await start();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    const dialog = await open();
    expect(state.calls).toBe(0);
    expect(document.activeElement).toBe(
      within(dialog).getByRole("button", { name: "Cancel" }),
    );
    expect(
      within(dialog).getByRole("button", { name: flow.confirm }),
    ).toBeTruthy();
  });

  test("Cancel and Escape change nothing", async () => {
    const state = await start();
    let dialog = await open();
    await press(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    dialog = await open();
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(state.calls).toBe(0);
    expect(revokeButton()).toBeTruthy();
  });

  test("confirming revokes once and shows the success toast", async () => {
    const state = await start();
    const dialog = await open();
    await press(within(dialog).getByRole("button", { name: flow.confirm }));
    expect(state.calls).toBe(1);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(await screen.findByText(flow.revokedText)).toBeTruthy();
    expect(screen.getAllByText(flow.success).length).toBeGreaterThan(0);
  });

  test("a failed revoke keeps the dialog open with the notice and retries on a second confirm", async () => {
    const state = await start(1);
    const dialog = await open();
    await press(within(dialog).getByRole("button", { name: flow.confirm }));
    expect(state.calls).toBe(1);
    const still = screen.getByRole("alertdialog");
    expect(noticeIn(still)?.textContent).toContain("not available right now");
    // The failure shows in the dialog only, not as a toast.
    expect(screen.queryAllByText(/not available right now/)).toHaveLength(1);
    await press(within(still).getByRole("button", { name: flow.confirm }));
    expect(state.calls).toBe(2);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(await screen.findByText(flow.revokedText)).toBeTruthy();
  });
});

describe.each([
  {
    path: "enrollment-tokens",
    list: "Enrollment tokens",
    prefix: TOKEN_PREFIX,
    otherPrefix: "ose_34cd",
    action: "Revoke enrollment token",
    confirm: "Revoke token",
    idField: "enrollmentTokenId",
  },
  {
    path: "members",
    list: "Pending invitations",
    prefix: INVITATION_PREFIX,
    otherPrefix: "osi_34cd",
    action: "Revoke Member invitation",
    confirm: "Revoke invitation",
    idField: "invitationId",
  },
])("$list with repeated prefixes", (flow) => {
  const title = (id?: string) =>
    `${flow.confirm} ${flow.prefix}…${id ? ` (${id})` : ""}?`;
  const button = (id?: string) =>
    screen.findByRole("button", {
      name: `${flow.action} ${flow.prefix}${id ? ` (${id})` : ""}`,
    });
  const dialog = (id?: string) =>
    screen.findByRole("alertdialog", { name: title(id) });

  function start(options?: Parameters<typeof revokeCollisionTransport>[1]) {
    const { transport, requests } = revokeCollisionTransport(
      createMockTransport(),
      options,
    );
    renderConsole(`/orgs/${MOCK_IDS.acme}/${flow.path}`, { transport });
    return requests;
  }

  function holdPage() {
    let release!: () => void;
    const continuation = new Promise<void>((resolve) => {
      release = resolve;
    });
    return { release, waitForContinuation: () => continuation };
  }

  test("names both rows and confirms only the selected record", async () => {
    const requests = start();
    for (const id of [FIRST_REVOCATION_ID, SECOND_REVOCATION_ID]) {
      const action = await button(id);
      const row = action.closest("li")!;
      expect(within(row).getByText(id)).toBeTruthy();
      expect(within(row).getAllByRole("button")).toEqual([action]);
      expect(action.textContent).toBe("Revoke");
    }

    await press(await button(FIRST_REVOCATION_ID));
    await press(
      within(await dialog(FIRST_REVOCATION_ID)).getByRole("button", {
        name: "Cancel",
      }),
    );
    expect(requests).toEqual([]);

    await press(await button(SECOND_REVOCATION_ID));
    await press(
      within(await dialog(SECOND_REVOCATION_ID)).getByRole("button", {
        name: flow.confirm,
      }),
    );
    expect(requests).toEqual([
      { organizationId: MOCK_IDS.acme, [flow.idField]: SECOND_REVOCATION_ID },
    ]);
    expect(await button()).toBeTruthy();
  });

  test("updates an open confirmation when another page introduces a collision", async () => {
    const { release, waitForContinuation } = holdPage();
    const requests = start({ waitForContinuation });
    await press(await button());
    expect(await dialog()).toBeTruthy();

    await act(async () => release());
    const updated = await dialog(FIRST_REVOCATION_ID);
    expect(within(updated).getByRole("button", { name: "Cancel" })).toBe(
      document.activeElement,
    );
    await press(within(updated).getByRole("button", { name: flow.confirm }));
    expect(requests).toEqual([
      { organizationId: MOCK_IDS.acme, [flow.idField]: FIRST_REVOCATION_ID },
    ]);
    expect(await button()).toBeTruthy();
  });

  test.each(["unique", "duplicate", "inactive"] as const)(
    "keeps the usual copy when the continuation is %s",
    async (variant) => {
      const { release, waitForContinuation } = holdPage();
      start({ variant, waitForContinuation });
      await press(await button());
      expect(await dialog()).toBeTruthy();

      await act(async () => release());
      await waitFor(() =>
        expect(screen.queryByText(/^Loading more /)).toBeNull(),
      );
      await press(
        within(await dialog()).getByRole("button", { name: "Cancel" }),
      );
      expect(await button()).toBeTruthy();
      expect(screen.queryByText(FIRST_REVOCATION_ID)).toBeNull();
      expect(screen.queryByText(SECOND_REVOCATION_ID)).toBeNull();
      if (variant === "unique") {
        await press(
          screen.getByRole("button", {
            name: `${flow.action} ${flow.otherPrefix}`,
          }),
        );
        expect(
          await screen.findByRole("alertdialog", {
            name: `${flow.confirm} ${flow.otherPrefix}…?`,
          }),
        ).toBeTruthy();
      }
    },
  );
});

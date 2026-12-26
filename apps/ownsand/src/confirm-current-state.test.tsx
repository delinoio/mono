// SPDX-License-Identifier: Apache-2.0
// A confirmation button can be clicked after the query cache changes and
// before React renders that change. Each handler must read the current cache
// when it submits, not the props of the last render.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { DescMethodUnary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  type ConnectQueryKey,
} from "@connectrpc/connect-query";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  type ListMembersResponse,
  MemberService,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  type GetOrganizationResponse,
  OrganizationService,
} from "@delino/ownsand-protos/v1/organization_pb";
import { type InfiniteData, QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
  settle,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

function newQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
}

/** How a list query failed: the first page or refresh, or a later page. */
enum FailedRequest {
  FirstPage = "first-page",
  Continuation = "continuation",
}

/** The cached query of an infinite list, found by its method. */
function cachedList(queryClient: QueryClient, queryKey: ConnectQueryKey) {
  const query = queryClient.getQueryCache().find({ queryKey, exact: false });
  expect(query).toBeDefined();
  return query!;
}

/**
 * Puts a failure in the cache the way a list request does, with the loaded
 * rows kept. `setState` notifies the observers, but React renders the change
 * only after the current `act` callback returns.
 */
function failCachedList(
  queryClient: QueryClient,
  queryKey: ConnectQueryKey,
  code: Code,
  failedRequest: FailedRequest,
) {
  cachedList(queryClient, queryKey).setState({
    status: "error",
    fetchStatus: "idle",
    error: new ConnectError("the request failed", code),
    fetchMeta:
      failedRequest === FailedRequest.Continuation
        ? { fetchMore: { direction: "forward" } }
        : null,
  });
}

describe.each([
  {
    page: "API keys",
    path: "api-keys",
    list: "API keys",
    schema: ApiKeyService.method.listApiKeys,
    action: /^Revoke API key/,
    confirm: "Revoke key",
    mutation: "RevokeApiKey",
    mockOptions: undefined,
  },
  {
    page: "enrollment tokens",
    path: "enrollment-tokens",
    list: "Enrollment tokens",
    schema: DeviceService.method.listEnrollmentTokens,
    action: /^Revoke enrollment token/,
    confirm: "Revoke token",
    mutation: "RevokeEnrollmentToken",
    mockOptions: { extraEnrollmentTokens: 1 },
  },
])("$page revoke confirmation", (fixture) => {
  const queryKey = createConnectQueryKey({
    schema: fixture.schema as DescMethodUnary,
    cardinality: "infinite",
  });

  async function openConfirmation() {
    const { transport, seen } = holdingTransport(
      [],
      () => false,
      createMockTransport(fixture.mockOptions),
    );
    const queryClient = newQueryClient();
    renderConsole(`/orgs/${MOCK_IDS.acme}/${fixture.path}`, {
      transport,
      queryClient,
    });
    const list = await screen.findByRole("list", { name: fixture.list }, WAIT);
    await act(async () => {
      fireEvent.click(
        within(list).getAllByRole("button", { name: fixture.action })[0]!,
      );
    });
    const dialog = await screen.findByRole("alertdialog", {}, WAIT);
    const confirm = within(dialog).getByRole("button", {
      name: fixture.confirm,
    });
    return { queryClient, seen, confirm };
  }

  /** Fails the cache and clicks Confirm before React renders the failure. */
  async function confirmDuringFailure(
    queryClient: QueryClient,
    confirm: HTMLElement,
    code: Code,
    failedRequest: FailedRequest,
  ) {
    await act(async () => {
      failCachedList(queryClient, queryKey, code, failedRequest);
      // React still shows the old confirmation when this click arrives.
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });
    await settle(60);
  }

  test.each(
    [FailedRequest.FirstPage, FailedRequest.Continuation].flatMap(
      (failedRequest) =>
        [Code.NotFound, Code.PermissionDenied, Code.Unauthenticated].map(
          (code) => [failedRequest, code] as const,
        ),
    ),
  )(
    "sends no request and drops the selection after a terminal %s error (code %s)",
    async (failedRequest, code) => {
      const { queryClient, seen, confirm } = await openConfirmation();

      await confirmDuringFailure(queryClient, confirm, code, failedRequest);

      expect(seen[fixture.mutation]).toBeUndefined();
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );

      // Recovery shows the list again, and the user must select again.
      await act(async () => {
        await queryClient.refetchQueries({ queryKey });
      });
      const list = await screen.findByRole(
        "list",
        { name: fixture.list },
        WAIT,
      );
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(seen[fixture.mutation]).toBeUndefined();
      await act(async () => {
        fireEvent.click(
          within(list).getAllByRole("button", { name: fixture.action })[0]!,
        );
      });
      expect(await screen.findByRole("alertdialog", {}, WAIT)).toBeTruthy();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test.each([FailedRequest.FirstPage, FailedRequest.Continuation])(
    "still revokes after a transient %s error",
    async (failedRequest) => {
      const { queryClient, seen, confirm } = await openConfirmation();

      await confirmDuringFailure(
        queryClient,
        confirm,
        Code.Unavailable,
        failedRequest,
      );

      expect(seen[fixture.mutation]).toBe(1);
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("ownership transfer confirmation", () => {
  const queryKey = createConnectQueryKey({
    schema: MemberService.method.listMembers,
    cardinality: "infinite",
  });

  async function openConfirmation() {
    const { transport, calls, seen } = holdingTransport(
      ["TransferOwnership"],
      () => true,
    );
    const queryClient = newQueryClient();
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`, {
      transport,
      queryClient,
    });
    const picker = await screen.findByRole(
      "combobox",
      { name: "New owner" },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(picker);
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("option", { name: "Jun Park" }, WAIT),
      );
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Transfer" }));
    });
    const dialog = await screen.findByRole(
      "alertdialog",
      { name: "Make Jun Park the owner?" },
      WAIT,
    );
    const confirm = within(dialog).getByRole("button", {
      name: "Transfer ownership",
    });
    return { queryClient, calls, seen, confirm };
  }

  /** Changes the cached roster and clicks Confirm before React renders it. */
  async function confirmDuring(confirm: HTMLElement, change: () => void) {
    await act(async () => {
      change();
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });
    await settle(60);
  }

  function changeRoster(
    queryClient: QueryClient,
    change: (
      members: ListMembersResponse["members"],
    ) => ListMembersResponse["members"],
  ) {
    queryClient.setQueryData<InfiniteData<ListMembersResponse>>(
      cachedList(queryClient, queryKey).queryKey,
      (data) =>
        data && {
          ...data,
          pages: data.pages.map((page) => ({
            ...page,
            members: change(page.members),
          })),
        },
    );
  }

  test(
    "sends no request after the roster drops the selected member",
    async () => {
      const { queryClient, calls, seen, confirm } = await openConfirmation();

      await confirmDuring(confirm, () =>
        changeRoster(queryClient, (members) =>
          members.filter(({ userId }) => userId !== ADMIN),
        ),
      );

      expect(seen.TransferOwnership).toBeUndefined();
      expect(calls.TransferOwnership).toBeUndefined();
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      expect(
        screen
          .getByRole("button", { name: "Transfer" })
          .hasAttribute("disabled"),
      ).toBe(true);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "sends no request after the selected member became the owner",
    async () => {
      const { queryClient, seen, confirm } = await openConfirmation();

      await confirmDuring(confirm, () =>
        changeRoster(queryClient, (members) =>
          members.map((member) =>
            member.userId === ADMIN ? { ...member, role: Role.OWNER } : member,
          ),
        ),
      );

      expect(seen.TransferOwnership).toBeUndefined();
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test.each([FailedRequest.FirstPage, FailedRequest.Continuation])(
    "sends no request after a terminal %s error",
    async (failedRequest) => {
      const { queryClient, seen, confirm } = await openConfirmation();

      await confirmDuring(confirm, () =>
        failCachedList(
          queryClient,
          queryKey,
          Code.PermissionDenied,
          failedRequest,
        ),
      );

      expect(seen.TransferOwnership).toBeUndefined();
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      expect(screen.queryByRole("button", { name: "Transfer" })).toBeNull();
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "submits the current member after a transient error with cached data",
    async () => {
      const { queryClient, calls, confirm } = await openConfirmation();

      await confirmDuring(confirm, () =>
        failCachedList(
          queryClient,
          queryKey,
          Code.Unavailable,
          FailedRequest.FirstPage,
        ),
      );

      await waitFor(
        () => expect(calls.TransferOwnership).toHaveLength(1),
        WAIT,
      );
      expect(calls.TransferOwnership![0]!.input).toMatchObject({
        organizationId: MOCK_IDS.acme,
        userId: ADMIN,
      });
      await act(async () => calls.TransferOwnership![0]!.settle());
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "submits the ID of the member that the current roster lists",
    async () => {
      const { queryClient, calls, confirm } = await openConfirmation();

      await confirmDuring(confirm, () =>
        changeRoster(queryClient, (members) =>
          members.map((member) =>
            member.userId === ADMIN
              ? { ...member, displayName: "Jun Park (renamed)" }
              : member,
          ),
        ),
      );

      await waitFor(
        () => expect(calls.TransferOwnership).toHaveLength(1),
        WAIT,
      );
      expect(calls.TransferOwnership![0]!.input).toMatchObject({
        organizationId: MOCK_IDS.acme,
        userId: ADMIN,
      });
      await act(async () => calls.TransferOwnership![0]!.settle());
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("leave confirmation", () => {
  const organizationId = MOCK_IDS.northwind;
  const queryKey = createConnectQueryKey({
    schema: OrganizationService.method.getOrganization,
    input: { organizationId },
    cardinality: "finite",
  });

  async function openConfirmation() {
    const { transport, calls, seen } = holdingTransport(["RemoveMember"]);
    const queryClient = newQueryClient();
    renderConsole(`/orgs/${organizationId}/members`, {
      transport,
      queryClient,
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Leave organization" }, WAIT),
      );
    });
    const dialog = await screen.findByRole("alertdialog", {}, WAIT);
    const confirm = within(dialog).getByRole("button", {
      name: "Leave organization",
    });
    return { queryClient, calls, seen, confirm };
  }

  function setCallerRole(queryClient: QueryClient, callerRole: Role) {
    queryClient.setQueryData<GetOrganizationResponse>(
      cachedList(queryClient, queryKey).queryKey as typeof queryKey,
      (data) =>
        data && {
          ...data,
          organization: { ...data.organization!, callerRole },
        },
    );
  }

  test(
    "sends no request after the caller became the owner",
    async () => {
      const { queryClient, seen, confirm } = await openConfirmation();

      await act(async () => {
        setCallerRole(queryClient, Role.OWNER);
        // React still shows the old confirmation when this click arrives.
        expect(confirm.isConnected).toBe(true);
        fireEvent.click(confirm);
      });
      await settle(60);

      expect(seen.RemoveMember).toBeUndefined();
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );

      // Restored eligibility needs a new confirmation.
      await act(async () => setCallerRole(queryClient, Role.ADMIN));
      const opener = await screen.findByRole(
        "button",
        { name: "Leave organization" },
        WAIT,
      );
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(seen.RemoveMember).toBeUndefined();
      await act(async () => {
        fireEvent.click(opener);
      });
      expect(await screen.findByRole("alertdialog", {}, WAIT)).toBeTruthy();
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "sends one request while the caller stays eligible",
    async () => {
      const { queryClient, calls, confirm } = await openConfirmation();

      await act(async () => {
        setCallerRole(queryClient, Role.MEMBER);
        fireEvent.click(confirm);
      });

      await waitFor(() => expect(calls.RemoveMember).toHaveLength(1), WAIT);
      expect(calls.RemoveMember![0]!.input).toMatchObject({ organizationId });
      await act(async () => calls.RemoveMember![0]!.settle());
      expect(calls.RemoveMember).toHaveLength(1);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});

// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { createQueryOptions } from "@connectrpc/connect-query";
import { InvitationState, Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  type ListInvitationsResponse,
  ListInvitationsResponseSchema,
  MemberService,
} from "@delino/sandrun-protos/v1/member_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MAX_PAGE_SIZE } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const ADA = "mock-user-ada";

enum Write {
  RoleChange = "role change",
  Removal = "removal",
  Leave = "leave",
}

/**
 * The organization that the write changes and the organization that the user
 * opens while the write is pending. The caller can leave only an organization
 * that it does not own.
 */
const SCOPES: Record<Write, { written: string; other: string }> = {
  [Write.RoleChange]: { written: MOCK_IDS.acme, other: MOCK_IDS.globex },
  [Write.Removal]: { written: MOCK_IDS.acme, other: MOCK_IDS.globex },
  [Write.Leave]: { written: MOCK_IDS.globex, other: MOCK_IDS.acme },
};

let queryClient: QueryClient | undefined;
let success: ReturnType<typeof rs.spyOn>;
let failure: ReturnType<typeof rs.spyOn>;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  // Real toasts outlive a test and would appear in later tests.
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
  failure = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  cleanup();
  success.mockRestore();
  failure.mockRestore();
  // Cancel the reads that a test left in flight, and drop the cache, so
  // that no gc timer keeps the transport reachable.
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

async function openMembers(organizationId: string) {
  await act(async () => {
    window.history.pushState(null, "", `/orgs/${organizationId}/members`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await settle();
}

/** A pending invitation whose list row shows `prefix`. */
function invitation(
  organizationId: string,
  suffix: string,
  prefix: string,
  createdByUserId: string,
) {
  return {
    organizationId,
    invitationId: `0193b000-0000-7000-8000-0000000000${suffix}`,
    secret: `${prefix}_secret`,
    secretPrefix: prefix,
    createdByUserId,
    role: Role.MEMBER,
    state: InvitationState.PENDING,
    expireTime: timestampFromMs(Date.now() + 6 * 24 * 3600 * 1000),
  };
}

/**
 * Renders the Members page of the written organization. The fixture holds the
 * membership write until the test settles it, and holds the invitation reads
 * of an organization after `holdReads` until the test releases them.
 */
function renderMembers(write: Write) {
  const { written, other } = SCOPES[write];
  // The write revokes the invitation that the changed member created.
  const changed = write === Write.Leave ? MOCK_USER : ADA;
  const mock = createMockTransport({
    fillAcmeRoster: false,
    failFirstAcmeMemberContinuation: false,
    invitationFixtures: [
      invitation(written, "d1", "sri_old", changed),
      invitation(other, "d2", "sri_far", MOCK_USER),
    ],
  });
  const writes: { settle(error?: ConnectError): void }[] = [];
  const reads: { organizationId: string; signal: AbortSignal | undefined }[] =
    [];
  const held = new Map<string, Promise<void>>();
  const releases = new Map<string, () => void>();
  const writeMethod =
    write === Write.RoleChange ? "UpdateMemberRole" : "RemoveMember";
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeoutMs, header, input, contextValues) {
      if (method.name === writeMethod) {
        const error = await new Promise<ConnectError | undefined>((resolve) => {
          writes.push({ settle: resolve });
        });
        if (error) throw error;
      }
      if (method.name === "ListInvitations") {
        const { organizationId = "" } = input as { organizationId?: string };
        reads.push({ organizationId, signal });
        await held.get(organizationId);
      }
      return mock.unary(
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      );
    },
  };
  window.history.replaceState(null, "", `/orgs/${written}/members`);
  const client = new QueryClient({
    defaultOptions: {
      // Only an invalidation may repeat a cached read.
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
  const invitationKey = (organizationId: string, scope = transport) =>
    createQueryOptions(
      MemberService.method.listInvitations,
      { organizationId, pageSize: MAX_PAGE_SIZE },
      { transport: scope },
    ).queryKey;
  return {
    written,
    other,
    client,
    mock,
    writes,
    invitationKey,
    readsOf: (organizationId: string) =>
      reads.filter((read) => read.organizationId === organizationId),
    holdReads(organizationId: string) {
      held.set(
        organizationId,
        new Promise<void>((resolve) => releases.set(organizationId, resolve)),
      );
    },
    async releaseReads(organizationId: string) {
      held.delete(organizationId);
      await act(async () => releases.get(organizationId)?.());
      await settle();
    },
  };
}

/** Submits the membership write of the written organization. */
async function submit(write: Write) {
  if (write === Write.Leave) {
    await click(
      await screen.findByRole("button", { name: "Leave organization" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Leave organization" }),
    );
    return;
  }
  const roleSelect = await screen.findByRole("combobox", {
    name: "Role of Ada Park",
  });
  if (write === Write.RoleChange) {
    await click(roleSelect);
    await click(await screen.findByRole("option", { name: "Member" }));
    return;
  }
  await click(
    within(roleSelect.closest("li")!).getByRole("button", { name: "Remove" }),
  );
  const dialog = await screen.findByRole("alertdialog", {
    name: `Remove Ada Park (${ADA})?`,
  });
  await click(within(dialog).getByRole("button", { name: "Remove member" }));
}

/**
 * Submits the write, opens the other organization and holds a refresh of its
 * cached invitation list there.
 */
async function submitThenRefreshElsewhere(write: Write) {
  const page = renderMembers(write);
  const { client, written, other, invitationKey } = page;
  expect(await screen.findByText("sri_old…")).toBeTruthy();
  await submit(write);
  expect(page.writes).toHaveLength(1);

  await openMembers(other);
  expect(await screen.findByText("sri_far…")).toBeTruthy();
  page.holdReads(other);
  await act(async () => {
    void client.invalidateQueries({
      queryKey: invitationKey(other),
      exact: true,
    });
  });
  await settle();
  expect(page.readsOf(other)).toHaveLength(2);
  expect(page.readsOf(written)).toHaveLength(1);
  return page;
}

describe("invitation reads after a member change", () => {
  test.each([Write.RoleChange, Write.Removal, Write.Leave])(
    "keeps the invitation refresh of another organization after a %s",
    async (write) => {
      const page = await submitThenRefreshElsewhere(write);
      const { client, mock, written, other, invitationKey } = page;
      const otherTransportKey = invitationKey(written, createMockTransport());
      client.setQueryData(
        otherTransportKey,
        create(ListInvitationsResponseSchema),
      );

      await act(async () => page.writes[0].settle());
      await settle();

      expect(page.readsOf(other)).toHaveLength(2);
      expect(page.readsOf(other)[1].signal?.aborted).toBe(false);
      expect(client.getQueryState(invitationKey(other))?.fetchStatus).toBe(
        "fetching",
      );
      expect(client.getQueryState(invitationKey(written))?.isInvalidated).toBe(
        true,
      );
      expect(client.getQueryState(otherTransportKey)?.isInvalidated).toBe(
        false,
      );

      // The kept request finishes and publishes what the server returns.
      await createClient(MemberService, mock).createInvitation({
        organizationId: other,
        role: Role.MEMBER,
      });
      await page.releaseReads(other);
      expect(page.readsOf(other)).toHaveLength(2);
      expect(
        client.getQueryData<ListInvitationsResponse>(invitationKey(other))
          ?.invitations,
      ).toHaveLength(2);

      // The caller who left can no longer open the written organization.
      if (write === Write.Leave) return;
      await openMembers(written);
      expect(await screen.findByText("No pending invitations")).toBeTruthy();
      expect(screen.queryByText("sri_old…")).toBeNull();
    },
  );

  test.each([Write.RoleChange, Write.Removal, Write.Leave])(
    "leaves both invitation reads alone after a rejected %s",
    async (write) => {
      const page = await submitThenRefreshElsewhere(write);
      const { client, written, other, invitationKey } = page;

      await act(async () =>
        page.writes[0].settle(
          new ConnectError("Write failed", Code.Unavailable),
        ),
      );
      await settle();

      expect(page.readsOf(written)).toHaveLength(1);
      expect(page.readsOf(other)).toHaveLength(2);
      expect(page.readsOf(other)[1].signal?.aborted).toBe(false);
      expect(client.getQueryState(invitationKey(written))?.isInvalidated).toBe(
        false,
      );
      await page.releaseReads(other);
      expect(page.readsOf(other)).toHaveLength(2);
    },
  );

  test.each([Write.RoleChange, Write.Removal])(
    "supersedes a cached list refresh of the changed organization after a %s",
    async (write) => {
      const page = renderMembers(write);
      const { client, written, invitationKey } = page;
      expect(await screen.findByText("sri_old…")).toBeTruthy();
      await submit(write);
      page.holdReads(written);
      await act(async () => {
        void client.invalidateQueries({
          queryKey: invitationKey(written),
          exact: true,
        });
      });
      await settle();
      expect(page.readsOf(written)).toHaveLength(2);

      await act(async () => page.writes[0].settle());
      await settle();

      expect(page.readsOf(written)).toHaveLength(3);
      expect(page.readsOf(written)[1].signal?.aborted).toBe(true);
      await page.releaseReads(written);
      expect(await screen.findByText("No pending invitations")).toBeTruthy();
    },
  );
});

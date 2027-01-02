// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createInfiniteQueryOptions } from "@connectrpc/connect-query";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { InvitationState, Role } from "@delino/sandrun-protos/v1/common_pb";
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
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { PAGE_SIZE, QUERY_STALE_TIME_MS } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { click, settle } from "./test-support.tsx";

const ADA = "mock-user-ada";

let queryClient: QueryClient | undefined;
let releaseHeldReads: (() => void)[] = [];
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
  for (const release of releaseHeldReads) release();
  releaseHeldReads = [];
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function open(page: string) {
  await act(async () => {
    window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/${page}`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await settle();
}

/** Confirms the row action of a work list. */
async function confirmRowAction(
  row: RegExp,
  action: string | RegExp,
  dialogName: string,
  confirm: string,
) {
  const listRow = await screen.findByRole("row", { name: row });
  await click(within(listRow).getByRole("button", { name: action }));
  const dialog = await screen.findByRole("alertdialog", { name: dialogName });
  await click(within(dialog).getByRole("button", { name: confirm }));
}

async function adaRow() {
  const roleSelect = await screen.findByRole("combobox", {
    name: "Role of Ada Park",
  });
  return { roleSelect, row: roleSelect.closest("li")! };
}

async function profileCard(name: string) {
  const list = await screen.findByRole("list", { name: "Runner profiles" });
  return within(list)
    .getAllByRole("listitem")
    .find((item) => within(item).queryByText(new RegExp(`^${name} ·`)))!;
}

async function saveProfileName(dialogName: string, submit: string) {
  const dialog = await screen.findByRole("dialog", { name: dialogName });
  await act(async () => {
    fireEvent.input(within(dialog).getByRole("textbox", { name: "Name" }), {
      target: { value: "audit-profile" },
    });
  });
  await click(within(dialog).getByRole("button", { name: submit }));
}

/** The console writes that record an audit event. */
const WRITES = [
  {
    method: "CancelRequest",
    page: "requests",
    events: ["Request canceled"],
    submit: () =>
      confirmRowAction(
        /acme-robotics\/firmware · test \(ubuntu\)/,
        /^Cancel request /,
        "Cancel this request?",
        "Cancel request",
      ),
  },
  {
    method: "DeleteRunner",
    page: "runners",
    events: ["Runner deleted"],
    submit: () =>
      confirmRowAction(
        /0193b000…00f2/,
        /^Delete runner /,
        "Delete this runner?",
        "Delete runner",
      ),
  },
  {
    method: "DeleteDevSession",
    page: "dev-sessions",
    events: ["Dev session deleted"],
    submit: () =>
      confirmRowAction(
        /0193b000…00e3/,
        "Delete",
        "Delete this dev session?",
        "Delete dev session",
      ),
  },
  {
    method: "UpdateMemberRole",
    page: "members",
    events: ["Member role changed", "Invitation revoked"],
    submit: async () => {
      const { roleSelect } = await adaRow();
      await click(roleSelect);
      await click(await screen.findByRole("option", { name: "Member" }));
    },
  },
  {
    method: "RemoveMember",
    page: "members",
    events: ["Member removed", "Invitation revoked"],
    submit: async () => {
      const { row } = await adaRow();
      await click(within(row).getByRole("button", { name: "Remove" }));
      const dialog = await screen.findByRole("alertdialog", {
        name: `Remove Ada Park (${ADA})?`,
      });
      await click(
        within(dialog).getByRole("button", { name: "Remove member" }),
      );
    },
  },
  {
    method: "CreateInvitation",
    page: "members",
    events: ["Invitation created"],
    submit: async () => {
      await click(
        await screen.findByRole("button", { name: "Invite someone" }),
      );
      const dialog = await screen.findByRole("dialog");
      await click(within(dialog).getByRole("button", { name: "Create link" }));
    },
  },
  {
    method: "RevokeInvitation",
    page: "members",
    events: ["Invitation revoked"],
    submit: async () => {
      const list = await screen.findByRole("list", {
        name: "Pending invitations",
      });
      await click(within(list).getByRole("button", { name: "Revoke" }));
    },
  },
  {
    method: "CreateRunnerProfile",
    page: "profiles",
    events: ["Runner profile created"],
    submit: async () => {
      await click(
        await screen.findByRole("button", { name: "Create runner profile" }),
      );
      await saveProfileName("Create a runner profile", "Create profile");
    },
  },
  {
    method: "UpdateRunnerProfile",
    page: "profiles",
    events: ["Runner profile updated"],
    submit: async () => {
      const card = await profileCard("linux-build");
      await click(
        within(card).getByRole("button", { name: "Edit linux-build" }),
      );
      await saveProfileName("Edit linux-build", "Save changes");
    },
  },
  {
    method: "DeleteRunnerProfile",
    page: "profiles",
    events: ["Runner profile deleted"],
    submit: async () => {
      const card = await profileCard("linux-build");
      await click(
        within(card).getByRole("button", { name: "Delete linux-build" }),
      );
      const dialog = await screen.findByRole("alertdialog", {
        name: "Delete linux-build?",
      });
      await click(
        within(dialog).getByRole("button", { name: "Delete profile" }),
      );
    },
  },
  {
    method: "UpdateOrganizationSettings",
    page: "settings",
    events: ["Organization settings changed"],
    submit: async () => {
      const input = await screen.findByRole<HTMLInputElement>("textbox", {
        name: "Limit per user",
      });
      await act(async () => {
        fireEvent.input(input, { target: { value: "7" } });
      });
      await click(screen.getByRole("button", { name: "Save limit" }));
    },
  },
  {
    method: "UpdateGitHubInstallation",
    page: "integrations",
    events: ["GitHub installation updated"],
    submit: async () => {
      const installation = (
        await screen.findByText("acme-robotics · Active")
      ).closest("li")!;
      await click(
        within(installation).getByRole("button", {
          name: "Change runner group for acme-robotics",
        }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: "Change the runner group for acme-robotics",
      });
      await click(
        await within(dialog).findByRole("combobox", { name: "Runner group" }),
      );
      await click(
        await screen.findByRole("option", {
          name: "sandrun-private · selected",
        }),
      );
      await click(within(dialog).getByRole("button", { name: "Save" }));
    },
  },
  {
    method: "UnlinkGitHubInstallation",
    page: "integrations",
    events: ["GitHub installation unlinked"],
    submit: async () => {
      const installation = (
        await screen.findByText("acme-robotics · Active")
      ).closest("li")!;
      await click(within(installation).getByRole("button", { name: "Unlink" }));
      const dialog = await screen.findByRole("alertdialog", {
        name: "Unlink acme-robotics?",
      });
      await click(within(dialog).getByRole("button", { name: "Unlink" }));
    },
  },
] as const;

type Write = (typeof WRITES)[number];

/**
 * Renders the console on `page`. The fixture holds the write until the test
 * settles it. While `holdFirstAuditRead` is on, an Audit read takes its
 * response from the mock at once and returns it only when released, like a
 * response that the server read before a later write committed.
 */
function renderConsole(write: Write, page: string) {
  const mock = createMockTransport({
    fillAcmeRoster: false,
    failFirstAcmeMemberContinuation: false,
    invitationFixtures: [
      {
        organizationId: MOCK_IDS.acme,
        invitationId: "0193b000-0000-7000-8000-0000000000d1",
        secret: "sri_old_secret",
        secretPrefix: "sri_old",
        // A role change or removal revokes this invitation of Ada.
        createdByUserId: write.method === "RevokeInvitation" ? MOCK_USER : ADA,
        role: Role.MEMBER,
        state: InvitationState.PENDING,
        expireTime: timestampFromMs(Date.now() + 6 * 24 * 3600 * 1000),
      },
    ],
  });
  const writes: { settle(error?: ConnectError): void }[] = [];
  const reads: {
    organizationId: string;
    signal: AbortSignal | undefined;
    release(): void;
  }[] = [];
  const state = { holdNextAuditRead: false };
  function createTransport(): Transport {
    return {
      ...mock,
      async unary(method, signal, timeoutMs, header, input, contextValues) {
        if (method.name === write.method) {
          const error = await new Promise<ConnectError | undefined>(
            (resolve) => {
              writes.push({ settle: resolve });
            },
          );
          if (error) throw error;
        }
        const response = await mock.unary(
          method,
          signal,
          timeoutMs,
          header,
          input,
          contextValues,
        );
        if (method.name === "ListAuditEvents") {
          const { organizationId = "" } = input as { organizationId?: string };
          const hold = state.holdNextAuditRead;
          state.holdNextAuditRead = false;
          let release = () => {};
          const released = new Promise<void>((resolve) => {
            release = resolve;
          });
          reads.push({ organizationId, signal, release });
          releaseHeldReads.push(release);
          if (hold) await released;
        }
        return response;
      },
    };
  }
  const transport = createTransport();
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/${page}`);
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: QUERY_STALE_TIME_MS },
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
  return {
    client,
    transport,
    createTransport,
    writes,
    holdNextAuditRead() {
      state.holdNextAuditRead = true;
    },
    readsOf: (organizationId: string) =>
      reads.filter((read) => read.organizationId === organizationId),
  };
}

type Fixture = ReturnType<typeof renderConsole>;

function auditActions() {
  const table = screen.getByRole("table", { name: "Audit events" });
  return within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) => within(row).getAllByRole("cell")[1]!.textContent);
}

/** The newest rows of the Audit table are the events of the write. */
async function expectEvents(write: Write) {
  await waitFor(() => {
    const actions = auditActions();
    expect(actions).toHaveLength(SEEDED_EVENTS + write.events.length);
    expect(actions.slice(0, write.events.length).sort()).toEqual(
      [...write.events].sort(),
    );
  });
}

const SEEDED_EVENTS = 3;

/** Submits the write and opens Audit while the write is still pending. */
async function submitThenOpenAudit(write: Write, fixture: Fixture) {
  await write.submit();
  expect(fixture.writes).toHaveLength(1);
  fixture.holdNextAuditRead();
  await open("audit");
  expect(fixture.readsOf(MOCK_IDS.acme)).toHaveLength(1);
}

async function settleWrite(fixture: Fixture, error?: ConnectError) {
  await act(async () => fixture.writes[0]!.settle(error));
  await settle();
}

/** Opens Audit, leaves for the write page, submits and settles the write. */
async function writeAfterReadingAudit(
  write: Write,
  fixture: Fixture,
  error?: ConnectError,
) {
  await screen.findByRole("table", { name: "Audit events" });
  expect(auditActions()).toHaveLength(SEEDED_EVENTS);
  await open(write.page);
  await write.submit();
  await settleWrite(fixture, error);
  await open("audit");
}

const rejection = () =>
  new ConnectError("Fixture rejected the write.", Code.Unavailable);

describe.each(WRITES)("Audit after $method", (write) => {
  test("replaces a first read that was taken before the write", async () => {
    const fixture = renderConsole(write, write.page);
    await submitThenOpenAudit(write, fixture);

    // The first reads of another organization and another transport are
    // pending too and must keep their fetches.
    const otherOptions = (organizationId: string, transport: Transport) =>
      createInfiniteQueryOptions(
        AuditService.method.listAuditEvents,
        { organizationId, pageSize: PAGE_SIZE, pageToken: "" },
        {
          transport,
          pageParamKey: "pageToken",
          getNextPageParam: (last) => last.nextPageToken || undefined,
        },
      );
    const otherOrganization = otherOptions(MOCK_IDS.globex, fixture.transport);
    const otherTransport = otherOptions(
      MOCK_IDS.acme,
      fixture.createTransport(),
    );
    for (const options of [otherOrganization, otherTransport]) {
      fixture.holdNextAuditRead();
      await act(async () => {
        void fixture.client.prefetchInfiniteQuery(options);
      });
      await settle();
    }

    await settleWrite(fixture);

    await expectEvents(write);
    const acme = fixture.readsOf(MOCK_IDS.acme);
    // The held first read, the other transport's read and the new read.
    expect(acme).toHaveLength(3);
    expect(acme[1]!.signal?.aborted).toBe(false);
    const globex = fixture.readsOf(MOCK_IDS.globex);
    expect(globex).toHaveLength(1);
    expect(globex[0]!.signal?.aborted).toBe(false);
    for (const options of [otherOrganization, otherTransport]) {
      expect(fixture.client.getQueryState(options.queryKey)?.fetchStatus).toBe(
        "fetching",
      );
    }

    // The delayed response from before the write must not replace the list,
    // also on a return within the stale time.
    await act(async () => acme[0]!.release());
    await settle();
    await expectEvents(write);
    await open(write.page);
    await open("audit");
    await expectEvents(write);
  });

  test("keeps a pending first read after a rejected write", async () => {
    const fixture = renderConsole(write, write.page);
    await submitThenOpenAudit(write, fixture);

    await settleWrite(fixture, rejection());

    const reads = fixture.readsOf(MOCK_IDS.acme);
    expect(reads).toHaveLength(1);
    expect(reads[0]!.signal?.aborted).toBe(false);
    await act(async () => reads[0]!.release());
    await waitFor(() => expect(auditActions()).toHaveLength(SEEDED_EVENTS));
    expect(fixture.readsOf(MOCK_IDS.acme)).toHaveLength(1);
  });

  test("shows the event on a return to a cached list", async () => {
    const fixture = renderConsole(write, "audit");
    await writeAfterReadingAudit(write, fixture);
    await expectEvents(write);
  });

  test("keeps the cached list after a rejected write", async () => {
    const fixture = renderConsole(write, "audit");
    await writeAfterReadingAudit(write, fixture, rejection());
    expect(auditActions()).toHaveLength(SEEDED_EVENTS);
    expect(fixture.readsOf(MOCK_IDS.acme)).toHaveLength(1);
  });
});

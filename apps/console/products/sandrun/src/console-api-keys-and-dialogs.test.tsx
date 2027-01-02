// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type ServiceImpl,
  type Transport,
} from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
} from "@connectrpc/connect-query";
import {
  ApiKeyService,
  type ListApiKeysRequest,
} from "@delino/sandrun-protos/v1/api_key_pb";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  ApiKeyState,
  InvitationState,
  Role,
} from "@delino/sandrun-protos/v1/common_pb";
import { toast } from "delino-ui/toast";
import { ACME_UUID_SPELLINGS } from "../e2e/organization-switcher-fixture.ts";
import { PAGE_SIZE } from "./api.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
  settle,
  click,
  type,
  gatedTransport,
  storedText,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("personal API keys", () => {
  test("shows a new secret once with a notice and closes with Escape", async () => {
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`);
    await screen.findByText(/claude-on-laptop/);
    await click(screen.getByRole("button", { name: "Create API key" }));
    await settle(60);
    const input = screen.getByRole("textbox", { name: "Name" });
    expect(document.activeElement).toBe(input);
    await type(input, "codex-agent");
    await click(screen.getByRole("button", { name: "Create key" }));
    await settle(80);
    const dialog = await screen.findByRole("dialog", {
      name: "Your new personal API key",
    });
    const value = (dialog.querySelector("textarea") as HTMLTextAreaElement)
      .value;
    expect(value).toMatch(/^sandrun_[0-9a-f]{48}$/);
    expect(dialog.textContent).toContain("appears only once");
    expect(dialog.textContent).toContain("SandRun cannot show it again");
    expect(dialog.textContent).toContain("works only for dev sessions");
    expect(within(dialog).getByRole("button", { name: "Copy" })).toBeTruthy();
    expect(storedText()).not.toContain(value);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByText(value)).toBeNull();
    expect(await screen.findByText(/codex-agent/)).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test.each([
    ["CreateApiKey", "API key created", true],
    ["RevokeApiKey", "API key revoked", true],
    ["RevokeApiKey", "API key revoked", false],
  ] as const)(
    "refreshes only the issuing organization's cached Audit on %s (%s, success: %s)",
    async (method, action, success) => {
      const { transport, calls } = gatedTransport(method);
      const organizationId = MOCK_IDS.acme;
      const queryClient = renderConsole(`/orgs/${organizationId}/audit`, {
        transport,
        staleTime: Infinity,
      });
      const audit = within(
        await screen.findByRole("table", { name: "Audit events" }),
      );
      expect(audit.queryByText(action)).toBeNull();
      const otherAudit = createInfiniteQueryOptions(
        AuditService.method.listAuditEvents,
        { organizationId: MOCK_IDS.globex, pageSize: PAGE_SIZE, pageToken: "" },
        {
          transport,
          pageParamKey: "pageToken",
          getNextPageParam: (last) => last.nextPageToken || undefined,
        },
      );
      const otherEvents = await queryClient.fetchInfiniteQuery(otherAudit);
      const issuingAudit = createConnectQueryKey({
        schema: AuditService.method.listAuditEvents,
        input: { organizationId, pageSize: PAGE_SIZE, pageToken: "" },
        transport,
        cardinality: "infinite",
      });
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        false,
      );

      await click(screen.getByRole("link", { name: "API keys" }));
      await screen.findByText("claude-on-laptop · Active");
      const creating = method === "CreateApiKey";
      await click(
        screen.getByRole("button", {
          name: creating
            ? "Create API key"
            : "Revoke claude-on-laptop (sandrun_k3Jd…)",
        }),
      );
      const dialog = within(
        screen.getByRole(creating ? "dialog" : "alertdialog"),
      );
      if (creating)
        await type(
          dialog.getByRole("textbox", { name: "Name" }),
          "audit-fixture-key",
        );
      await click(
        dialog.getByRole("button", {
          name: creating ? "Create key" : "Revoke key",
        }),
      );
      await act(async () =>
        calls[0].settle(
          success
            ? undefined
            : new ConnectError(
                "Audit fixture rejected",
                Code.FailedPrecondition,
              ),
        ),
      );
      if (creating) {
        const secret = within(
          await screen.findByRole("dialog", {
            name: "Your new personal API key",
          }),
        );
        await click(secret.getByRole("button", { name: "Done" }));
        expect(
          await screen.findByText("audit-fixture-key · Active"),
        ).toBeTruthy();
      } else if (success) {
        expect(
          await screen.findByText("claude-on-laptop · Revoked"),
        ).toBeTruthy();
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
      } else {
        expect(await dialog.findByText("Audit fixture rejected")).toBeTruthy();
        await click(dialog.getByRole("button", { name: "Cancel" }));
        expect(screen.getByText("claude-on-laptop · Active")).toBeTruthy();
      }
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        success,
      );
      expect(
        queryClient.getQueryState(otherAudit.queryKey)?.isInvalidated,
      ).toBe(false);
      expect(await queryClient.fetchInfiniteQuery(otherAudit)).toBe(
        otherEvents,
      );
      await click(screen.getByRole("link", { name: "Audit events" }));
      const events = within(
        await screen.findByRole("table", { name: "Audit events" }),
      );
      if (success) expect(await events.findByText(action)).toBeTruthy();
      else expect(events.queryByText(action)).toBeNull();
    },
  );

  test.each([
    ["CreateApiKey", "API key created"],
    ["RevokeApiKey", "API key revoked"],
  ] as const)(
    "replaces a first Audit read that was pending when %s completed",
    async (method, action) => {
      const mock = createMockTransport();
      const write = gatedTransport(method, mock);
      let releaseAudit!: () => void;
      const auditReleased = new Promise<void>((resolve) => {
        releaseAudit = resolve;
      });
      let auditReads = 0;
      const transport: Transport = {
        ...write.transport,
        async unary(rpc, ...args) {
          if (rpc.name !== "ListAuditEvents") {
            return write.transport.unary(rpc, ...args);
          }
          auditReads += 1;
          if (auditReads > 1) return mock.unary(rpc, ...args);
          // The first read snapshots the events now, before the write, and
          // answers only after the write has completed.
          const beforeWrite = mock.unary(rpc, ...args);
          await auditReleased;
          return beforeWrite;
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
        transport,
        staleTime: Infinity,
      });
      await screen.findByText("claude-on-laptop · Active");
      const creating = method === "CreateApiKey";
      await click(
        screen.getByRole("button", {
          name: creating
            ? "Create API key"
            : "Revoke claude-on-laptop (sandrun_k3Jd…)",
        }),
      );
      const dialog = within(
        screen.getByRole(creating ? "dialog" : "alertdialog"),
      );
      if (creating)
        await type(
          dialog.getByRole("textbox", { name: "Name" }),
          "audit-fixture-key",
        );
      await click(
        dialog.getByRole("button", {
          name: creating ? "Create key" : "Revoke key",
        }),
      );
      expect(write.calls).toHaveLength(1);

      // The user opens Audit while the write is still in flight. The first
      // Audit read starts and holds the events from before the write.
      await act(async () => {
        window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/audit`);
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
      await waitFor(() => expect(auditReads).toBe(1));

      await act(async () => write.calls[0].settle());
      await settle(60);
      await act(async () => releaseAudit());
      await settle(60);
      const events = within(
        await screen.findByRole("table", { name: "Audit events" }),
      );
      expect(await events.findByText(action)).toBeTruthy();
      expect(auditReads).toBe(2);
    },
  );
});

describe("member changes refresh dependent reads", () => {
  const organizationId = MOCK_IDS.acme;
  const membersPath = `/orgs/${organizationId}/members`;
  const ADA = "mock-user-ada";
  const futureExpiry = () => timestampFromMs(Date.now() + 6 * 24 * 3600 * 1000);
  const invitationFixtures = [
    {
      organizationId,
      invitationId: "0193b000-0000-7000-8000-0000000000d1",
      secret: "sri_secret_ada",
      secretPrefix: "sri_ada",
      createdByUserId: ADA,
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      expireTime: futureExpiry(),
    },
    {
      organizationId,
      invitationId: "0193b000-0000-7000-8000-0000000000d2",
      secret: "sri_secret_owner",
      secretPrefix: "sri_own",
      createdByUserId: MOCK_USER,
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      expireTime: futureExpiry(),
    },
  ];
  const memberMock = () =>
    createMockTransport({
      failFirstAcmeMemberContinuation: false,
      invitationFixtures,
    });

  // Real toasts outlive a test and would appear in later tests.
  let success: ReturnType<typeof rs.spyOn>;
  let failure: ReturnType<typeof rs.spyOn>;
  beforeEach(() => {
    success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
    failure = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
  });
  afterEach(() => {
    success.mockRestore();
    failure.mockRestore();
  });

  /** Opens the role select or the removal dialog of Ada Park and confirms. */
  async function changeAda(change: "role" | "remove") {
    const roleSelect = await screen.findByRole("combobox", {
      name: "Role of Ada Park",
    });
    if (change === "role") {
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

  test.each([
    ["UpdateMemberRole", "role", "Member role changed", true],
    ["UpdateMemberRole", "role", "Member role changed", false],
    ["RemoveMember", "remove", "Member removed", true],
    ["RemoveMember", "remove", "Member removed", false],
  ] as const)(
    "refreshes only the changed organization's cached Audit after %s (success: %s)",
    async (method, change, action, succeeds) => {
      const { transport, calls } = gatedTransport(method, memberMock());
      const queryClient = renderConsole(`/orgs/${organizationId}/audit`, {
        transport,
        staleTime: Infinity,
      });
      const auditTable = () =>
        screen.findByRole("table", { name: "Audit events" });
      const before = within(await auditTable());
      expect(before.queryByText(action)).toBeNull();
      expect(before.queryByText("Invitation revoked")).toBeNull();
      const otherAudit = createInfiniteQueryOptions(
        AuditService.method.listAuditEvents,
        { organizationId: MOCK_IDS.globex, pageSize: PAGE_SIZE, pageToken: "" },
        {
          transport,
          pageParamKey: "pageToken",
          getNextPageParam: (last) => last.nextPageToken || undefined,
        },
      );
      const otherEvents = await queryClient.fetchInfiniteQuery(otherAudit);
      const issuingAudit = createConnectQueryKey({
        schema: AuditService.method.listAuditEvents,
        input: { organizationId, pageSize: PAGE_SIZE, pageToken: "" },
        transport,
        cardinality: "infinite",
      });
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        false,
      );

      await click(screen.getByRole("link", { name: "Members" }));
      await changeAda(change);
      expect(calls).toHaveLength(1);
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        false,
      );
      await act(async () =>
        calls[0].settle(
          succeeds
            ? undefined
            : new ConnectError("Member fixture rejected", Code.Internal),
        ),
      );
      if (succeeds) {
        await waitFor(() =>
          expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
            true,
          ),
        );
      } else {
        await settle();
      }
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        succeeds,
      );
      expect(
        queryClient.getQueryState(otherAudit.queryKey)?.isInvalidated,
      ).toBe(false);
      expect(await queryClient.fetchInfiniteQuery(otherAudit)).toBe(
        otherEvents,
      );

      if (!succeeds && change === "remove") {
        await click(screen.getByRole("button", { name: "Cancel" }));
      }
      await click(screen.getByRole("link", { name: "Audit events" }));
      const events = within(await auditTable());
      if (succeeds) {
        expect(await events.findByText(action)).toBeTruthy();
        expect(await events.findByText("Invitation revoked")).toBeTruthy();
      } else {
        expect(events.queryByText(action)).toBeNull();
        expect(events.queryByText("Invitation revoked")).toBeNull();
      }
    },
  );

  /**
   * A transport whose ListInvitations responses reflect the server at the
   * time of the request but arrive only when the test releases them, like a
   * slow read that started before the member change.
   */
  function heldInvitationReads(mock: Transport) {
    const reads: { release(): void }[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name === "ListInvitations") {
          await new Promise<void>((release) => reads.push({ release }));
        }
        return response;
      },
    };
    return { reads, transport };
  }

  test.each([
    ["UpdateMemberRole", "role"],
    ["RemoveMember", "remove"],
  ] as const)(
    "restarts the unfinished first invitation read after %s revokes the invitations of the member",
    async (method, change) => {
      const { transport: held, reads } = heldInvitationReads(memberMock());
      const { transport, calls } = gatedTransport(method, held);
      renderConsole(membersPath, { transport });
      await screen.findByRole("combobox", { name: "Role of Ada Park" });
      await waitFor(() => expect(reads).toHaveLength(1));

      await changeAda(change);
      await act(async () => calls[0].settle());
      // The stale read is cancelled and a fresh one starts.
      await waitFor(() => expect(reads).toHaveLength(2));
      await act(async () => {
        for (const read of reads) read.release();
      });

      const list = await screen.findByRole("list", {
        name: "Pending invitations",
      });
      expect(within(list).getByText("sri_own…")).toBeTruthy();
      expect(within(list).queryByText("sri_ada…")).toBeNull();
      expect(reads).toHaveLength(2);
    },
  );

  test.each([
    ["UpdateMemberRole", "role"],
    ["RemoveMember", "remove"],
  ] as const)(
    "keeps the unfinished invitation read when %s fails",
    async (method, change) => {
      const { transport: held, reads } = heldInvitationReads(memberMock());
      const { transport, calls } = gatedTransport(method, held);
      renderConsole(membersPath, { transport });
      await screen.findByRole("combobox", { name: "Role of Ada Park" });
      await waitFor(() => expect(reads).toHaveLength(1));

      await changeAda(change);
      await act(async () =>
        calls[0].settle(
          new ConnectError("Member fixture rejected", Code.Internal),
        ),
      );
      await settle();
      expect(reads).toHaveLength(1);

      await act(async () => reads[0].release());
      const list = await screen.findByRole("list", {
        name: "Pending invitations",
      });
      expect(within(list).getByText("sri_ada…")).toBeTruthy();
      expect(within(list).getByText("sri_own…")).toBeTruthy();
      expect(reads).toHaveLength(1);
    },
  );
});

describe("display name validation", () => {
  async function expectControlCharacterError(
    form: ReturnType<typeof within>,
    input: HTMLInputElement,
    submit: HTMLElement,
  ) {
    const invalid = "Demo\u0085Team";
    await type(input, invalid);
    await click(submit);
    expect(input.value).toBe(invalid);
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(
      form.getByText("Remove control characters from the name."),
    ).toBeTruthy();
  }

  const creates = [
    {
      path: `/orgs/${MOCK_IDS.acme}/api-keys`,
      button: "Create API key",
      submit: "Create key",
      label: "Name",
      method: "CreateApiKey",
      limit: 64,
    },
    {
      path: "/",
      button: "Create organization",
      submit: "Create",
      label: "Organization name",
      method: "CreateOrganization",
      limit: 100,
    },
  ];

  for (const fixture of creates) {
    test.each(["a", "🧪"])(
      `${fixture.method} applies the trimmed name limit to %s`,
      async (character) => {
        const { transport, calls } = gatedTransport(fixture.method);
        renderConsole(fixture.path, { transport });
        await click(
          await screen.findByRole("button", { name: fixture.button }),
        );
        const dialog = await screen.findByRole("dialog");
        const form = within(dialog);
        const input = form.getByRole<HTMLInputElement>("textbox", {
          name: fixture.label,
        });
        const submit = form.getByRole("button", { name: fixture.submit });
        await expectControlCharacterError(form, input, submit);
        expect(calls).toHaveLength(0);

        const tooLong = ` ${character.repeat(fixture.limit + 1)} `;
        await type(input, tooLong);
        await click(submit);
        expect(input.value).toBe(tooLong);
        expect(input.getAttribute("aria-invalid")).toBe("true");
        expect(
          form.getByText(new RegExp(`1 to ${fixture.limit} characters`)),
        ).toBeTruthy();
        expect(calls).toHaveLength(0);

        const name = character.repeat(fixture.limit);
        await type(input, ` ${name} `);
        await click(submit);
        expect(calls.map(({ input }) => input)).toEqual([
          expect.objectContaining({ name }),
        ]);
        await act(async () => calls[0].settle());
        await waitFor(() => expect(dialog.isConnected).toBe(false));
      },
    );
  }

  for (const fixture of creates) {
    test(`${fixture.method} trims U+0085 at the name edges only`, async () => {
      const { transport, calls } = gatedTransport(fixture.method);
      renderConsole(fixture.path, { transport });
      await click(await screen.findByRole("button", { name: fixture.button }));
      const dialog = await screen.findByRole("dialog");
      const form = within(dialog);
      const input = form.getByRole<HTMLInputElement>("textbox", {
        name: fixture.label,
      });
      const submit = form.getByRole("button", { name: fixture.submit });
      await expectControlCharacterError(form, input, submit);
      expect(calls).toHaveLength(0);

      await type(input, "\u0085 \u0085");
      await click(submit);
      expect(input.getAttribute("aria-invalid")).toBe("true");
      expect(calls).toHaveLength(0);

      await type(input, "\u0085 Edge\u00a0Name \u0085");
      await click(submit);
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({ name: "Edge\u00a0Name" }),
      ]);
      await act(async () => calls[0].settle());
      await waitFor(() => expect(dialog.isConnected).toBe(false));
    });
  }
});

describe("form dialog openings", () => {
  const apiKeysPath = `/orgs/${MOCK_IDS.acme}/api-keys`;
  const secretTitle = "Your new personal API key";

  function createKeyButton(dialog: HTMLElement) {
    return within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Create key",
    });
  }

  async function openCreateKey(name: string) {
    await click(await screen.findByRole("button", { name: "Create API key" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Create a personal API key",
    });
    await type(within(dialog).getByRole("textbox", { name: "Name" }), name);
    return dialog;
  }

  async function dismiss(dialog: HTMLElement) {
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  }

  test("submits a reopened form while the first request is still pending", async () => {
    const { transport, calls } = gatedTransport("CreateApiKey");
    renderConsole(apiKeysPath, { transport });
    const first = await openCreateKey("first-key");
    await click(createKeyButton(first));
    expect(createKeyButton(first).disabled).toBe(true);
    await dismiss(first);

    const second = await openCreateKey("second-key");
    const submit = createKeyButton(second);
    expect(submit.disabled).toBe(false);
    await click(submit);
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({ name: "first-key" }),
      expect.objectContaining({ name: "second-key" }),
    ]);

    await act(async () =>
      calls[0].settle(
        new ConnectError("First request failed", Code.FailedPrecondition),
      ),
    );
    await settle();
    expect(within(second).queryByRole("alert")).toBeNull();
    expect(submit.disabled).toBe(true);

    await act(async () => calls[1].settle());
    expect(
      await screen.findByRole("dialog", { name: secretTitle }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("dialog", { name: "Create a personal API key" }),
    ).toBeNull();
  });

  test("shows a current failure and allows a retry", async () => {
    const { transport, calls } = gatedTransport("CreateApiKey");
    const queryClient = renderConsole(apiKeysPath, { transport });
    const dialog = await openCreateKey("retry-key");
    const submit = createKeyButton(dialog);
    await click(submit);
    await act(async () =>
      calls[0].settle(
        new ConnectError("Key creation failed", Code.FailedPrecondition),
      ),
    );
    expect(await within(dialog).findByRole("alert")).toHaveProperty(
      "textContent",
      "Key creation failed",
    );
    expect(submit.disabled).toBe(false);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await click(submit);
    expect(calls).toHaveLength(2);
    expect(within(dialog).queryByRole("alert")).toBeNull();
    await act(async () => calls[1].settle());
    const secret = await screen.findByRole("dialog", { name: secretTitle });
    expect(
      (within(secret).getByLabelText("API key") as HTMLTextAreaElement).value,
    ).toMatch(/^sandrun_/);
    await dismiss(secret);
    expect(await screen.findByText("retry-key · Active")).toBeTruthy();
  });

  test.each([true, false])(
    "refreshes the key list after a dismissed success with a reopened form: %s",
    async (reopen) => {
      const { transport, calls } = gatedTransport("CreateApiKey");
      renderConsole(apiKeysPath, { transport });
      const first = await openCreateKey("created-key");
      await click(createKeyButton(first));
      await dismiss(first);
      const second = reopen ? await openCreateKey("draft-key") : undefined;

      await act(async () => calls[0].settle());
      expect(await screen.findByText("created-key · Active")).toBeTruthy();
      expect(screen.queryByRole("dialog", { name: secretTitle })).toBeNull();
      if (second !== undefined) {
        expect(
          screen.getByRole("dialog", { name: "Create a personal API key" }),
        ).toBe(second);
        expect(
          within(second).getByRole("textbox", { name: "Name" }),
        ).toHaveProperty("value", "draft-key");
      }
    },
  );

  test("refreshes the invitation list without replacing the reopened form with a link", async () => {
    const { transport, calls } = gatedTransport("CreateInvitation");
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.globex}/members`, {
      transport,
    });
    const invite = await screen.findByRole("button", {
      name: "Invite someone",
    });
    await click(invite);
    const first = await screen.findByRole("dialog", { name: "Invite someone" });
    await click(within(first).getByRole("button", { name: "Create link" }));
    await dismiss(first);
    await click(invite);
    const second = await screen.findByRole("dialog", {
      name: "Invite someone",
    });

    await act(async () => calls[0].settle());
    expect(await screen.findByText(/Member invitation/)).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Invite someone" })).toBe(second);
    expect(
      screen.queryByRole("dialog", { name: "Your invitation link" }),
    ).toBeNull();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    const submit = within(second).getByRole("button", { name: "Create link" });
    await click(submit);
    await act(async () =>
      calls[1].settle(
        new ConnectError("Invite failed", Code.FailedPrecondition),
      ),
    );
    expect(await within(second).findByText("Invite failed")).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await click(submit);
    await act(async () => calls[2].settle());
    const link = await screen.findByRole("dialog", {
      name: "Your invitation link",
    });
    expect(within(link).getByRole("button", { name: "Copy" })).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    await dismiss(link);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test("refreshes the organization list without navigating after dismissal", async () => {
    const { transport, calls } = gatedTransport("CreateOrganization");
    renderConsole("/", { transport });
    await click(
      await screen.findByRole("button", { name: "Create organization" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create an organization",
    });
    await type(
      within(dialog).getByRole("textbox", { name: "Organization name" }),
      "New testing org",
    );
    await click(within(dialog).getByRole("button", { name: "Create" }));
    await dismiss(dialog);

    await act(async () => calls[0].settle());
    expect(
      await screen.findByRole("link", { name: /New testing org/ }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/");
  });
});

describe("personal API key pages", () => {
  test("adds the key ID to an open revoke confirmation when a refresh brings a colliding key", async () => {
    const organizationId = MOCK_IDS.acme;
    // Every created key gets the same display prefix, so same-named keys collide.
    const mock = createMockTransport({
      createCredentialSecret: () => "sandrun_collide0000000000000000",
    });
    const revoked: string[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        if (method.name === "RevokeApiKey") {
          revoked.push((args[3] as { apiKeyId: string }).apiKeyId);
        }
        return mock.unary(method, ...args);
      },
    };
    const apiKeys = createClient(ApiKeyService, transport);
    const original = (
      await apiKeys.createApiKey({ organizationId, name: "twin-key" })
    ).apiKey!;
    const queryClient = renderConsole(`/orgs/${organizationId}/api-keys`, {
      transport,
    });

    await click(
      await screen.findByRole("button", {
        name: "Revoke twin-key (sandrun_coll…)",
      }),
    );
    const unique = await screen.findByRole("alertdialog", {
      name: "Revoke twin-key (sandrun_coll…)?",
    });
    expect(unique.textContent).not.toContain("Key ID");

    // A refresh now returns a second key with the same name and prefix.
    const colliding = (
      await apiKeys.createApiKey({ organizationId, name: "twin-key" })
    ).apiKey!;
    expect(colliding.apiKeyId).not.toBe(original.apiKeyId);
    await act(async () => {
      await queryClient.invalidateQueries();
    });

    const named = await screen.findByRole("alertdialog", {
      name: `Revoke twin-key (sandrun_coll… · Key ID: ${original.apiKeyId})?`,
    });
    await click(within(named).getByRole("button", { name: "Revoke key" }));
    await waitFor(() => expect(revoked).toEqual([original.apiKeyId]));
  });

  test.each([true, false])(
    "refreshes a pending, uncached first page only after a successful create: %s",
    async (succeeds) => {
      const mock = createMockTransport();
      const apiKeys = createClient(ApiKeyService, mock);
      const requests: ListApiKeysRequest[] = [];
      let releaseFirstPage!: () => void;
      const firstPage = new Promise<void>((resolve) => {
        releaseFirstPage = resolve;
      });
      let deliverFirstPage!: () => void;
      const firstPageDelivered = new Promise<void>((resolve) => {
        deliverFirstPage = resolve;
      });
      const fixture = createRouterTransport((router) => {
        router.service(ApiKeyService, {
          async listApiKeys(req, { signal }) {
            requests.push(req);
            if (requests.length === 1) {
              await firstPage;
              deliverFirstPage();
              return { apiKeys: [], nextPageToken: "" };
            }
            return apiKeys.listApiKeys(req, { signal });
          },
          createApiKey(req, { signal }) {
            if (!succeeds) {
              throw new ConnectError(
                "Key creation failed",
                Code.InvalidArgument,
              );
            }
            return apiKeys.createApiKey(req, { signal });
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          return (method.parent === ApiKeyService ? fixture : mock).unary(
            method,
            ...args,
          );
        },
      };
      const organizationId = MOCK_IDS.acme;
      renderConsole(`/orgs/${organizationId}/api-keys`, { transport });
      const request = expect.objectContaining({
        organizationId,
        pageSize: PAGE_SIZE,
        pageToken: "",
      });
      await waitFor(() => expect(requests).toEqual([request]));

      await click(screen.getByRole("button", { name: "Create API key" }));
      await type(screen.getByRole("textbox", { name: "Name" }), "deploy-bot");
      await click(screen.getByRole("button", { name: "Create key" }));

      const result = { name: "Your new personal API key" };
      if (succeeds) {
        expect(await screen.findByRole("dialog", result)).toBeTruthy();
        await waitFor(() => expect(requests).toEqual([request, request]));
        await click(screen.getByRole("button", { name: "Done" }));
        expect(await screen.findByText("deploy-bot · Active")).toBeTruthy();
      } else {
        const form = screen.getByRole("dialog", {
          name: "Create a personal API key",
        });
        expect(await within(form).findByRole("alert")).toHaveProperty(
          "textContent",
          "Key creation failed",
        );
        expect(
          within(form).getByRole<HTMLButtonElement>("button", {
            name: "Create key",
          }).disabled,
        ).toBe(false);
      }

      await act(async () => {
        releaseFirstPage();
        await firstPageDelivered;
      });
      expect(screen.queryByRole("dialog", result)).toBeNull();
      if (succeeds) {
        const row = screen.getByText("deploy-bot · Active").closest("li")!;
        expect(
          within(row).getByRole("button", { name: /^Revoke deploy-bot \(/ }),
        ).toBeTruthy();
        expect(requests).toEqual([request, request]);
      } else {
        expect(await screen.findByText("No personal API keys")).toBeTruthy();
        expect(requests).toEqual([request]);
      }
    },
  );

  function renderKeyPages(
    listApiKeys: ServiceImpl<typeof ApiKeyService>["listApiKeys"],
  ) {
    const mock = createMockTransport();
    const fixture = createRouterTransport((router) => {
      router.service(ApiKeyService, { listApiKeys });
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return (method.parent === ApiKeyService ? fixture : mock).unary(
            method,
            ...args,
          );
        },
      },
    });
  }

  test.each(["A", ""])(
    "stops key pagination when page B returns %j and offers recovery only for a cycle",
    async (lastToken) => {
      const requests: string[] = [];
      renderKeyPages(({ pageToken }) => {
        requests.push(pageToken);
        const name = pageToken || "first";
        return {
          apiKeys: [
            {
              apiKeyId: name,
              name,
              displayPrefix: name,
              state: ApiKeyState.ACTIVE,
            },
          ],
          nextPageToken:
            pageToken === "" ? "A" : pageToken === "A" ? "B" : lastToken,
        };
      });

      await screen.findByText("first · Active");
      for (const name of ["A", "B"]) {
        await click(screen.getByRole("button", { name: "Show more" }));
        await screen.findByText(`${name} · Active`);
      }
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(requests).toEqual(["", "A", "B"]);
      expect(screen.getAllByRole("button", { name: /^Revoke / })).toHaveLength(
        3,
      );
      if (lastToken === "") {
        expect(screen.queryByRole("button", { name: "Start over" })).toBeNull();
        expect(screen.queryByText(/repeated a page cursor/)).toBeNull();
        return;
      }

      expect(screen.getByText(/repeated a page cursor/)).toBeTruthy();
      await click(screen.getByRole("button", { name: "Start over" }));
      await screen.findByRole("button", { name: "Show more" });
      expect(requests).toEqual(["", "A", "B", ""]);
      expect(screen.queryByText("A · Active")).toBeNull();
      expect(screen.queryByText("B · Active")).toBeNull();
      expect(screen.queryByText(/repeated a page cursor/)).toBeNull();
    },
  );

  test("shows an overlapping key once and keeps the Active filter partial after a repeated token", async () => {
    renderKeyPages(({ pageToken }) => ({
      apiKeys: [
        {
          apiKeyId: "shared",
          name: "deploy",
          state: pageToken === "" ? ApiKeyState.ACTIVE : ApiKeyState.REVOKED,
        },
      ],
      nextPageToken: "A",
    }));
    await screen.findByText("deploy · Active");
    await click(screen.getByRole("button", { name: "Show more" }));
    await screen.findByText("deploy · Revoked");
    expect(screen.queryByText("deploy · Active")).toBeNull();
    expect(screen.queryByRole("button", { name: /^Revoke / })).toBeNull();
    await click(screen.getByRole("radio", { name: "Active" }));
    expect(
      screen.getByText("No active keys among those loaded so far"),
    ).toBeTruthy();
    expect(screen.queryByText(/Use Show more|Load the next page/)).toBeNull();
    expect(screen.getByRole("button", { name: "Start over" })).toBeTruthy();
  });

  test("shows the keys after the first page", async () => {
    const transport = createMockTransport();
    const apiKeys = createClient(ApiKeyService, transport);
    for (let i = 1; i <= PAGE_SIZE; i++) {
      await apiKeys.createApiKey({
        organizationId: MOCK_IDS.acme,
        name: `agent-${i}`,
      });
    }
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/claude-on-laptop/);
    expect(screen.queryByText(new RegExp(`agent-${PAGE_SIZE} `))).toBeNull();
    await click(screen.getByRole("button", { name: "Show more" }));
    await settle(60);
    expect(
      await screen.findByText(new RegExp(`agent-${PAGE_SIZE} `)),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
  });
});

describe("organization switcher UUIDs", () => {
  const members = { name: "Members", level: 1 };
  const organization = { name: "Organization" };

  function openMembers(organizationId: string) {
    const path = `/orgs/${organizationId}/members`;
    renderConsole(path, { transport: createMockTransport() });
    return path;
  }

  test.each(Object.entries(ACME_UUID_SPELLINGS))(
    "selects Acme by name from the %s Members URL",
    async (_spelling, organizationId) => {
      const path = openMembers(organizationId);
      await screen.findByRole("heading", members);

      const switcher = await screen.findByRole("combobox", organization);
      await waitFor(() =>
        expect(switcher.textContent).toContain("Acme Robotics"),
      );
      await click(switcher);
      const acme = await screen.findByRole("option", {
        name: "Acme Robotics",
        selected: true,
      });
      expect(acme).toBeTruthy();
      expect(window.location.pathname).toBe(path);
    },
  );

  test("keeps Members active when switching from a mixed-case URL", async () => {
    openMembers(ACME_UUID_SPELLINGS.mixed);
    await screen.findByRole("heading", members);
    await click(await screen.findByRole("combobox", organization));
    await click(await screen.findByRole("option", { name: "Northwind Labs" }));

    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.northwind}/members`,
    );
    await screen.findByRole("heading", members);
    expect(
      (await screen.findByRole("combobox", organization)).textContent,
    ).toContain("Northwind Labs");
  });
});

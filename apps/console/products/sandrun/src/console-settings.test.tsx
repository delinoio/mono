// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  describe,
  expect,
  rs,
  test,
  beforeEach,
  afterEach,
} from "@rstest/core";
import {
  act,
  cleanup,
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
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  ApiKeyService,
  ListApiKeysResponseSchema,
} from "@delino/sandrun-protos/v1/api_key_pb";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { PAGE_SIZE } from "./api.ts";
import { loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  type I18nState,
  renderConsole,
  settle,
  click,
  type,
  gatedTransport,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("settings", () => {
  const limitPath = "max_dev_sessions_per_user";
  const limitError =
    "Enter a whole number from 1 to 2,147,483,647, or clear the field for no limit.";

  async function openLimitForm(initial: number | null) {
    const organizationId = MOCK_IDS.globex;
    const gated = gatedTransport("UpdateOrganizationSettings");
    const { calls, mock } = gated;
    const reads = { fail: false };
    const transport: Transport = {
      ...gated.transport,
      async unary(method, ...args) {
        if (reads.fail && method.name === "GetOrganization") {
          throw new ConnectError("Request failed", Code.Unavailable);
        }
        return gated.transport.unary(method, ...args);
      },
    };
    const client = createClient(OrganizationService, mock);
    const setStoredLimit = async (value: number | null) => {
      await client.updateOrganizationSettings({
        organizationId,
        settings: value === null ? {} : { maxDevSessionsPerUser: value },
        updateMask: { paths: [limitPath] },
      });
    };
    await setStoredLimit(initial);
    const queryClient = renderConsole(`/orgs/${organizationId}/settings`, {
      transport,
    });
    const input = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Limit per user",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save limit",
    });
    const queryKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId },
      transport,
      cardinality: "finite",
    });

    return {
      input,
      save,
      calls,
      reads,
      cachedLimit: () =>
        queryClient.getQueryData(queryKey)?.organization?.settings
          ?.maxDevSessionsPerUser ?? null,
      async settleSave(error?: ConnectError) {
        await act(async () => calls.at(-1)!.settle(error));
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
      },
      async refetch(value: number | null) {
        await setStoredLimit(value);
        await act(async () => {
          await queryClient.refetchQueries({ queryKey, type: "active" });
        });
        await waitFor(() =>
          expect(
            queryClient.getQueryData(queryKey)?.organization?.settings
              ?.maxDevSessionsPerUser ?? null,
          ).toBe(value),
        );
      },
    };
  }

  test("organization deletion tells the owner to uninstall the GitHub App", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings`);
    await click(
      await screen.findByRole("button", { name: "Delete organization" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("uninstall it in GitHub yourself");
  });

  test("an admin changes the dev session limit; the owner actions stay hidden", async () => {
    const organizationId = MOCK_IDS.globex;
    const mock = createMockTransport();
    const client = createClient(OrganizationService, mock);
    const { organization: before } = await client.getOrganization({
      organizationId,
    });
    expect(before?.settings?.maxDevSessionsPerUser).toBeUndefined();

    const updates: unknown[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name ===
          OrganizationService.method.updateOrganizationSettings.name
        ) {
          updates.push(args[3]);
        }
        return mock.unary(method, ...args);
      },
    };
    const queryClient = renderConsole(`/orgs/${organizationId}/settings`, {
      transport,
    });
    const input = await screen.findByRole("textbox", {
      name: "Limit per user",
    });
    expect(
      screen.queryByRole("button", { name: "Delete organization" }),
    ).toBeNull();
    await type(input, "3");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save limit" }));
    });
    await waitFor(() => {
      expect(updates).toMatchObject([
        {
          organizationId,
          settings: { maxDevSessionsPerUser: 3 },
          updateMask: { paths: [limitPath] },
        },
      ]);
      expect(queryClient.isMutating()).toBe(0);
    });
    const { organization: after } = await client.getOrganization({
      organizationId,
    });
    expect(after?.settings?.maxDevSessionsPerUser).toBe(3);
  });

  test.each([
    [5, 3],
    [null, 3],
    [5, null],
  ])(
    "refreshes an untouched limit from %s to %s without writing",
    async (before, after) => {
      const { input, save, calls, refetch } = await openLimitForm(before);
      expect(input.value).toBe(before === null ? "" : String(before));
      await refetch(after);
      await waitFor(() =>
        expect(input.value).toBe(after === null ? "" : String(after)),
      );
      expect(save.disabled).toBe(true);
      await click(save);
      await act(async () => fireEvent.submit(input.form!));
      expect(calls).toHaveLength(0);
    },
  );

  test("skips a draft equal to the latest stored limit", async () => {
    const { input, save, calls, refetch } = await openLimitForm(5);
    await type(input, "4");
    expect(save.disabled).toBe(false);
    await refetch(4);
    await waitFor(() => expect(save.disabled).toBe(true));
    await act(async () => fireEvent.submit(input.form!));
    expect(calls).toHaveLength(0);
  });

  test.each([
    [5, "0"],
    [5, "1.5"],
    [1, "0"],
    [5, "2147483648"],
  ])("rejects typed %s limit edits of %s", async (stored, invalid) => {
    const { input, save, calls } = await openLimitForm(stored);
    await type(input, invalid);
    expect(save.disabled).toBe(false);
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe(invalid);
    await act(async () => fireEvent.submit(input.form!));
    expect(screen.getByText(limitError)).toBeTruthy();
    expect(calls).toHaveLength(0);

    await type(input, String(stored));
    expect(screen.queryByText(limitError)).toBeNull();
    expect(save.disabled).toBe(true);
    await act(async () => fireEvent.submit(input.form!));
    expect(calls).toHaveLength(0);
  });

  test("keeps an invalid draft through a refresh and saves an exact correction", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "0");
    await refetch(1);
    expect(input.value).toBe("0");
    await act(async () => fireEvent.submit(input.form!));
    expect(screen.getByText(limitError)).toBeTruthy();
    expect(calls).toHaveLength(0);

    await type(input, "2147483647");
    expect(screen.queryByText(limitError)).toBeNull();
    await click(save);
    expect(calls).toHaveLength(1);
    expect(calls[0].input).toMatchObject({
      settings: { maxDevSessionsPerUser: 2_147_483_647 },
      updateMask: { paths: [limitPath] },
    });
    await settleSave();
    expect(save.disabled).toBe(true);
  });

  test("saves a draft after a refresh and follows later confirmed limits", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "4");
    await refetch(3);
    expect(input.value).toBe("4");
    await click(save);
    expect(calls).toHaveLength(1);
    expect(calls[0].input).toMatchObject({
      settings: { maxDevSessionsPerUser: 4 },
      updateMask: { paths: [limitPath] },
    });
    await settleSave();
    expect(input.value).toBe("4");
    await refetch(2);
    await waitFor(() => expect(input.value).toBe("2"));
  });

  test("keeps an explicit clear after a refresh and retries a failed save", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "");
    await refetch(3);
    expect(input.value).toBe("");
    await click(save);
    expect(calls).toHaveLength(1);
    await settleSave(new ConnectError("write failed", Code.Internal));
    await waitFor(() => expect(save.disabled).toBe(false));
    expect(input.value).toBe("");
    await click(save);
    expect(calls).toHaveLength(2);
    for (const call of calls) {
      expect(call.input).toMatchObject({ updateMask: { paths: [limitPath] } });
      expect((call.input as { settings: object }).settings).toEqual({});
    }
    await settleSave();
    await waitFor(() => expect(save.disabled).toBe(true));
    expect(input.value).toBe("");
  });

  test("keeps a newer draft after saving an earlier edit with the same value", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "4");
    await click(save);
    expect(calls).toHaveLength(1);
    expect(save.disabled).toBe(true);
    await type(input, "7");
    await act(async () => fireEvent.submit(input.form!));
    expect(calls).toHaveLength(1);
    await type(input, "4");
    await settleSave();
    await refetch(2);
    await waitFor(() => expect(save.disabled).toBe(false));
    expect(input.value).toBe("4");
  });

  test.each(["succeeds", "fails"])(
    "blocks a second limit save across Settings visits until the first %s",
    async (outcome) => {
      const { input, save, calls, cachedLimit, settleSave } =
        await openLimitForm(5);
      await type(input, "8");
      await click(save);
      expect(calls).toHaveLength(1);
      await click(screen.getByRole("link", { name: "Runner profiles" }));
      await screen.findByRole("heading", { level: 1, name: "Runner profiles" });
      await click(screen.getByRole("link", { name: "Settings" }));

      const nextInput = await screen.findByRole<HTMLInputElement>("textbox", {
        name: "Limit per user",
      });
      const nextSave = screen.getByRole<HTMLButtonElement>("button", {
        name: "Save limit",
      });
      await type(nextInput, "9");
      await act(async () => fireEvent.submit(nextInput.form!));
      expect(calls).toHaveLength(1);
      expect(nextSave.disabled).toBe(true);

      await settleSave(
        outcome === "fails"
          ? new ConnectError("write failed", Code.Internal)
          : undefined,
      );
      await waitFor(() => expect(nextSave.disabled).toBe(false));
      expect(cachedLimit()).toBe(outcome === "fails" ? 5 : 8);
      expect(nextInput.value).toBe("9");
      await click(nextSave);
      expect(calls).toHaveLength(2);
      await settleSave();
      expect(cachedLimit()).toBe(9);
      await waitFor(() => expect(nextSave.disabled).toBe(true));
    },
  );

  test("applies a save that commits after a refresh read another limit", async () => {
    // The gated save commits when it is released, so it is the last write: the
    // settings revision of its reply is newer than the refreshed organization.
    // A write that commits before the save reply is covered by the overlapping
    // read tests below.
    const { input, save, calls, reads, cachedLimit, refetch, settleSave } =
      await openLimitForm(5);
    await type(input, "4");
    await click(save);
    expect(calls).toHaveLength(1);
    await refetch(2);
    reads.fail = true;
    await settleSave();
    expect(cachedLimit()).toBe(4);
    await waitFor(() => expect(input.value).toBe("4"));
    expect(save.disabled).toBe(true);
  });

  test("applies the saved limit when the follow-up read fails", async () => {
    const { input, save, calls, reads, cachedLimit, settleSave } =
      await openLimitForm(5);
    await type(input, "4");
    await click(save);
    expect(calls).toHaveLength(1);
    reads.fail = true;
    await settleSave();
    expect(cachedLimit()).toBe(4);
    expect(input.value).toBe("4");
    expect(save.disabled).toBe(true);
  });
  /**
   * Opens the limit form on a transport that answers every
   * `GetOrganization` and `UpdateOrganizationSettings` call from the control
   * plane state at the time of the call, then holds the reply until the test
   * releases it, so the replies can arrive in any order. `legacy` removes the
   * settings revision from the replies, as a control plane without one does.
   */
  async function openOverlappingLimitForm(initial: number, legacy = false) {
    const organizationId = MOCK_IDS.globex;
    const mock = createMockTransport();
    const hold = {
      reads: false,
      saves: false,
      failReads: false,
      replayStaleRead: false,
    };
    const held = { reads: [] as (() => void)[], saves: [] as (() => void)[] };
    let staleRead: Awaited<ReturnType<Transport["unary"]>> | undefined;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const isRead = method.name === "GetOrganization";
        const isSave = method.name === "UpdateOrganizationSettings";
        if (!isRead && !isSave) return mock.unary(method, ...args);
        // The call observes the control plane now, even if the reply waits.
        let response = await mock.unary(method, ...args);
        if (legacy) {
          const { organization } = response.message as unknown as {
            organization: object;
          };
          response = {
            ...response,
            message: {
              ...response.message,
              organization: { ...organization, settingsRevision: 0n },
            },
          };
        }
        if (isRead && hold.reads) staleRead = response;
        if (isRead && hold.replayStaleRead && staleRead) {
          // A read that started after the commit but answers from older state.
          response = staleRead as typeof response;
        }
        if (isRead && hold.failReads) {
          throw new ConnectError("Request failed", Code.Unavailable);
        }
        const queue = isRead && hold.reads ? held.reads : undefined;
        const saves = isSave && hold.saves ? held.saves : undefined;
        const target = queue ?? saves;
        if (target) {
          await new Promise<void>((release) => target.push(release));
        }
        // The replies of both methods are the unary reply of this call.
        return response as never;
      },
    };
    const client = createClient(OrganizationService, mock);
    const writeLimit = async (value: number) => {
      await client.updateOrganizationSettings({
        organizationId,
        settings: { maxDevSessionsPerUser: value },
        updateMask: { paths: [limitPath] },
      });
    };
    await writeLimit(initial);
    const queryClient = renderConsole(`/orgs/${organizationId}/settings`, {
      transport,
    });
    const input = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Limit per user",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save limit",
    });
    const queryKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId },
      transport,
      cardinality: "finite",
    });
    const cachedLimit = () =>
      queryClient.getQueryData(queryKey)?.organization?.settings
        ?.maxDevSessionsPerUser ?? null;
    const release = async (queue: (() => void)[]) => {
      await act(async () => queue.shift()!());
    };
    return {
      input,
      save,
      hold,
      held,
      writeLimit,
      cachedLimit,
      /** Starts a read of the organization and holds its reply. */
      async startHeldRead() {
        hold.reads = true;
        void queryClient.refetchQueries({ queryKey, type: "active" });
        await waitFor(() => expect(held.reads).toHaveLength(1));
        hold.reads = false;
      },
      async refetch() {
        await act(async () => {
          await queryClient.refetchQueries({ queryKey, type: "active" });
        });
      },
      releaseRead: () => release(held.reads),
      releaseSave: () => release(held.saves),
      async settled() {
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
      },
    };
  }

  test("keeps the saved limit when an earlier read arrives first and the follow-up read fails", async () => {
    const form = await openOverlappingLimitForm(5);
    // This read started before the save and still answers with 5.
    await form.startHeldRead();
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    await form.releaseRead();
    expect(form.cachedLimit()).toBe(5);
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(4);
    expect(form.input.value).toBe("4");
    expect(form.save.disabled).toBe(true);
  });

  test("keeps the saved limit when the follow-up read answers with older settings", async () => {
    const form = await openOverlappingLimitForm(5);
    await form.startHeldRead();
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    // The follow-up read of the save answers with what the earlier read saw.
    form.hold.replayStaleRead = true;
    await form.releaseSave();
    await form.settled();
    await waitFor(() => expect(form.input.value).toBe("4"));
    // The stale answer carries the name and role of the organization, but it
    // must not bring back the limit that the save replaced.
    expect(form.cachedLimit()).toBe(4);
    expect(form.save.disabled).toBe(true);
    await form.releaseRead();
    expect(form.cachedLimit()).toBe(4);
  });

  test("keeps a later confirmed write when the save reply arrives last", async () => {
    const form = await openOverlappingLimitForm(5);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    // Another admin writes 2 after the save committed; the console reads it.
    await form.writeLimit(2);
    await form.refetch();
    expect(form.cachedLimit()).toBe(2);
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(2);
    await waitFor(() => expect(form.input.value).toBe("2"));
    expect(form.save.disabled).toBe(true);
  });

  test("keeps a newer draft when the save reply arrives", async () => {
    const form = await openOverlappingLimitForm(5);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    await type(form.input, "7");
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(4);
    expect(form.input.value).toBe("7");
    expect(form.save.disabled).toBe(false);
  });

  test("without a settings revision, applies the saved limit when no read arrived", async () => {
    const form = await openOverlappingLimitForm(5, true);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(4);
    expect(form.input.value).toBe("4");
  });

  test("without a settings revision, keeps a read that arrived before the save reply", async () => {
    const form = await openOverlappingLimitForm(5, true);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    await form.writeLimit(2);
    await form.refetch();
    expect(form.cachedLimit()).toBe(2);
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(2);
  });
});

describe("localized copy corrections", () => {
  /** Renders the console with the document language restored afterwards. */
  async function renderInLanguage(path: string, locale: string) {
    const documentLang = document.documentElement.lang;
    const initial = await loadInitialLanguage([locale]);
    let i18n: I18nState | undefined;
    renderConsole(path, {
      i18n: { initial, onState: (state) => (i18n = state) },
    });
    return {
      i18n: () => i18n!,
      restore: () => {
        document.documentElement.lang = documentLang;
      },
    };
  }

  test("describes the one-time value neutrally in the German invitation dialog", async () => {
    const german = await renderInLanguage(
      `/orgs/${MOCK_IDS.globex}/members`,
      "en-US",
    );
    try {
      await click(
        await screen.findByRole("button", { name: "Invite someone" }),
      );
      await click(screen.getByRole("button", { name: "Create link" }));
      await screen.findByRole("dialog", { name: "Your invitation link" });
      await act(async () => {
        await german.i18n().setLanguage("de");
      });
      await settle();

      const invitation = await screen.findByRole("dialog", {
        name: "Ihr Einladungslink",
      });
      expect(invitation.textContent).toContain(
        "Dieser Wert wird nur einmal angezeigt. Kopieren Sie ihn jetzt",
      );
      expect(invitation.textContent).not.toContain("Der Schlüssel");
      expect(
        within(invitation).getByRole("button", { name: "Kopieren" }),
      ).toBeTruthy();
    } finally {
      german.restore();
    }
  });

  test("describes the one-time value neutrally in the German API key dialog", async () => {
    const apiKeys = await renderInLanguage(
      `/orgs/${MOCK_IDS.acme}/api-keys`,
      "en-US",
    );
    try {
      await click(
        await screen.findByRole("button", { name: "Create API key" }),
      );
      await type(screen.getByRole("textbox", { name: "Name" }), "deploy-bot");
      await click(screen.getByRole("button", { name: "Create key" }));
      await screen.findByRole("dialog", { name: "Your new personal API key" });
      await act(async () => {
        await apiKeys.i18n().setLanguage("de");
      });
      await settle();

      const key = await screen.findByRole("dialog", {
        name: "Ihr neuer persönlicher API-Schlüssel",
      });
      expect(key.textContent).toContain(
        "Dieser Wert wird nur einmal angezeigt. Kopieren Sie ihn jetzt",
      );
      expect(key.textContent).not.toContain("Der Schlüssel wird nur einmal");
      expect(
        within(key).getByRole("button", { name: "Kopieren" }),
      ).toBeTruthy();
    } finally {
      apiKeys.restore();
    }
  });

  test.each([
    ["es-ES", "Solicitudes en espera", "Solicitudes", "Tiempo en cola"],
    ["fr-FR", "Demandes en attente", "Demandes", "Temps d’attente"],
    [
      "pt-BR",
      "Solicitações em espera",
      "Solicitações",
      "Tempo de espera na fila",
    ],
  ] as const)(
    "labels the Overview elapsed queue time like the Requests page for %s",
    async (locale, overviewTable, requestsTable, queueWait) => {
      const overview = await renderInLanguage(`/orgs/${MOCK_IDS.acme}`, locale);
      try {
        const waiting = within(
          await screen.findByRole("table", { name: overviewTable }),
        );
        const headers = waiting.getAllByRole("columnheader");
        expect(headers[headers.length - 1]!.textContent).toBe(queueWait);
        // The queued row still shows the elapsed duration, not the status word.
        const cells = waiting.getAllByRole("row")[1]!.children;
        expect(cells[cells.length - 1]!.textContent).toMatch(/\d/);
      } finally {
        cleanup();
        overview.restore();
      }

      const requests = await renderInLanguage(
        `/orgs/${MOCK_IDS.acme}/requests`,
        locale,
      );
      try {
        const table = within(
          await screen.findByRole("table", { name: requestsTable }),
        );
        expect(
          table.getByRole("columnheader", { name: queueWait }),
        ).toBeTruthy();
      } finally {
        requests.restore();
      }
    },
  );

  test.each([
    ["en-US", "Affected user"],
    ["ko-KR", "영향받는 사용자"],
    ["ja-JP", "影響を受けるユーザー"],
    ["zh-CN", "受影响用户"],
    ["es-ES", "Usuario afectado"],
    ["fr-FR", "Utilisateur concerné"],
    ["de-DE", "Betroffener Benutzer"],
    ["pt-BR", "Usuário afetado"],
  ] as const)(
    "identifies the affected user in the audit table for %s",
    async (locale, affectedUser) => {
      const audit = await renderInLanguage(
        `/orgs/${MOCK_IDS.acme}/audit`,
        locale,
      );
      try {
        const table = within(await screen.findByRole("table"));
        const headers = table
          .getAllByRole("columnheader")
          .map((header) => header.textContent);
        // The affected user stays the fifth column, after Actor and Target.
        expect(headers[4]).toBe(affectedUser);
        expect(new Set(headers).size).toBe(5);

        const rows = table.getAllByRole("row").slice(1);
        const subject = (row: HTMLElement) =>
          within(row).getAllByRole("cell")[4]!.textContent;
        expect(subject(rows[0]!)).not.toBe("");
        expect(subject(rows[0]!)).not.toBe("—");
        // An event without an affected user still shows an em dash.
        expect(subject(rows[2]!)).toBe("—");
      } finally {
        audit.restore();
      }
    },
  );
});

describe("dev sessions quick start", () => {
  test("exposes the disclosure and its content in both states", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`);
    const toggle = await screen.findByRole("button", {
      name: "Hide CLI & MCP quick start",
      expanded: true,
    });
    const contentId = toggle.getAttribute("aria-controls");
    const content =
      contentId === null ? null : document.getElementById(contentId);
    expect(content?.hidden).toBe(false);
    expect(content?.textContent).toContain(`delino mcp --org ${MOCK_IDS.acme}`);

    toggle.focus();
    await click(toggle);
    expect(
      screen.getByRole("button", {
        name: "Show CLI & MCP quick start",
        expanded: false,
      }),
    ).toBe(toggle);
    expect(document.activeElement).toBe(toggle);
    expect(toggle.getAttribute("aria-controls")).toBe(contentId);
    expect(content?.isConnected).toBe(true);
    expect(content?.hidden).toBe(true);
    expect(
      screen.queryByRole("link", { name: "View runner profiles" }),
    ).toBeNull();

    await click(toggle);
    expect(
      screen.getByRole("button", {
        name: "Hide CLI & MCP quick start",
        expanded: true,
      }),
    ).toBe(toggle);
    expect(content?.hidden).toBe(false);
    expect(content?.textContent).toContain(`delino mcp --org ${MOCK_IDS.acme}`);
  });

  test("shows and copies commands for the current organization without relying on CLI defaults", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme.toUpperCase()}/dev-sessions`);
    await screen.findByRole("heading", { name: "Dev sessions", level: 1 });
    const quickStart = within(
      screen.getByRole("region", { name: "CLI & MCP quick start" }),
    );
    const cli = `delino sandrun --org ${MOCK_IDS.acme}`;
    const writeText = rs
      .spyOn(window.navigator.clipboard, "writeText")
      .mockResolvedValue(undefined);
    const commands = [
      ["Create a session", `${cli} session create <profile-name>`],
      ["Run the MCP server", `delino mcp --org ${MOCK_IDS.acme}`],
    ] as const;
    try {
      for (const [label, command] of commands) {
        expect(quickStart.getByLabelText(label).textContent).toBe(command);
        await click(quickStart.getByRole("button", { name: `Copy ${label}` }));
        expect(writeText).toHaveBeenLastCalledWith(command);
      }
    } finally {
      writeText.mockRestore();
    }
    expect(quickStart.getByText(`${cli} session profiles`)).toBeTruthy();
    const profilesLink = quickStart.getByRole("link", {
      name: "View runner profiles",
    });
    expect(profilesLink.getAttribute("href")).toBe(
      `/orgs/${MOCK_IDS.acme}/profiles`,
    );
    const apiKeyLink = quickStart.getByRole("link", {
      name: "Create a personal API key",
    });
    expect(apiKeyLink.getAttribute("href")).toBe(
      `/orgs/${MOCK_IDS.acme}/api-keys`,
    );
  });

  test("shows the selected organization's command when it has no sessions", async () => {
    const mock = createMockTransport();
    const empty = createRouterTransport((router) => {
      router.service(DevSessionService, { listDevSessions: () => ({}) });
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
      transport: {
        ...mock,
        unary: (method, ...args) =>
          (method.name === "ListDevSessions" ? empty : mock).unary(
            method,
            ...args,
          ),
      },
    });
    await screen.findByText("No dev sessions");
    const command = `delino sandrun --org ${MOCK_IDS.acme} session create <profile-name>`;
    expect(screen.getAllByText(command)).toHaveLength(2);
  });
});

describe("integrations tab URL sync", () => {
  test("resets the selected category when in-app navigation clears ?tab=", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/integrations`);
    await screen.findByRole("heading", { name: "Integrations", level: 1 });
    await screen.findByRole("heading", { name: "OwnSand link", level: 2 });

    const tabs = screen.getByRole("radiogroup", {
      name: "Integration category",
    });
    await click(within(tabs).getByRole("radio", { name: "GitHub" }));
    expect(window.location.search).toBe("?tab=github");
    expect(
      screen.queryByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeNull();
    expect(
      screen.getByRole("heading", { name: "GitHub", level: 2 }),
    ).toBeTruthy();

    // Clicking the Integrations sidebar link pushes the base URL without ?tab=.
    const nav = screen.getByRole("navigation", { name: "Organization" });
    await click(within(nav).getByRole("link", { name: "Integrations" }));
    expect(window.location.search).toBe("");
    expect(
      screen.getByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "GitHub", level: 2 }),
    ).toBeTruthy();

    // Clicking the invalid-link banner's Go to integrations restores OwnSand.
    await click(within(tabs).getByRole("radio", { name: "GitHub" }));
    expect(window.location.search).toBe("?tab=github");
    expect(
      screen.queryByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeNull();

    const banner = await screen.findByRole("alert", { name: "OwnSand link" });
    await click(
      within(banner).getByRole("link", { name: "Go to integrations" }),
    );
    expect(window.location.search).toBe("");
    expect(
      screen.getByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeTruthy();

    // Browser history popstate back to ?tab=github selects GitHub again.
    await act(async () => {
      window.history.replaceState(
        null,
        "",
        `/orgs/${MOCK_IDS.northwind}/integrations?tab=github`,
      );
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(
      screen.queryByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeNull();
    expect(
      screen.getByRole("heading", { name: "GitHub", level: 2 }),
    ).toBeTruthy();
  });
});

describe("api keys active filter pagination", () => {
  test("indicates unloaded pages before declaring no active keys exist", async () => {
    const mock = createMockTransport();
    const { apiKeys } = await createClient(ApiKeyService, mock).listApiKeys({
      organizationId: MOCK_IDS.acme,
    });
    const baseKey = apiKeys[0]!;
    const revokedKey = {
      ...baseKey,
      apiKeyId: "0193a000-0000-7000-8000-000000000801",
      name: "old-revoked-key",
      state: ApiKeyState.REVOKED,
    };
    const activeLaterKey = {
      ...baseKey,
      apiKeyId: "0193a000-0000-7000-8000-000000000802",
      name: "later-page-active-key",
      state: ApiKeyState.ACTIVE,
    };
    const transport: Transport = {
      ...mock,
      unary: async (
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      ) => {
        if (method.name === "ListApiKeys") {
          const req = input as { pageToken?: string };
          if (req.pageToken === "page-2") {
            return {
              stream: false,
              service: ApiKeyService,
              method,
              header: new Headers(),
              trailer: new Headers(),
              message: create(ListApiKeysResponseSchema, {
                apiKeys: [activeLaterKey],
                nextPageToken: "",
              }),
            } as never;
          }
          return {
            stream: false,
            service: ApiKeyService,
            method,
            header: new Headers(),
            trailer: new Headers(),
            message: create(ListApiKeysResponseSchema, {
              apiKeys: [revokedKey],
              nextPageToken: "page-2",
            }),
          } as never;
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

    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/old-revoked-key · Revoked/);

    const filterGroup = screen.getByRole("radiogroup", {
      name: "API key state",
    });
    await click(within(filterGroup).getByRole("radio", { name: "Active" }));

    expect(
      screen.getByText("No active keys among those loaded so far"),
    ).toBeTruthy();
    expect(screen.queryByText("No active personal API keys")).toBeNull();

    await click(screen.getByRole("button", { name: "Show more" }));
    expect(
      await screen.findByText(/later-page-active-key · Active/),
    ).toBeTruthy();
  });

  test("refers to the next page after an Active filter continuation fails", async () => {
    const mock = createMockTransport();
    const { apiKeys } = await createClient(ApiKeyService, mock).listApiKeys({
      organizationId: MOCK_IDS.acme,
    });
    const baseKey = apiKeys[0]!;
    const revokedKeys = Array.from({ length: PAGE_SIZE }, (_, index) => ({
      ...baseKey,
      organizationId: MOCK_IDS.northwind,
      apiKeyId: `0193a000-0000-7000-8000-0000000008${String(index + 10).padStart(2, "0")}`,
      name: `revoked-key-${index + 1}`,
      state: ApiKeyState.REVOKED,
    }));
    const activeLaterKey = {
      ...baseKey,
      organizationId: MOCK_IDS.northwind,
      apiKeyId: "0193a000-0000-7000-8000-000000000899",
      name: "later-page-active-key",
      state: ApiKeyState.ACTIVE,
    };
    let failContinuation = true;
    const pageTokens: string[] = [];
    const transport: Transport = {
      ...mock,
      unary: async (
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      ) => {
        if (method.name === "ListApiKeys") {
          const req = input as { pageToken?: string };
          pageTokens.push(req.pageToken ?? "");
          if (req.pageToken === "page-2") {
            if (failContinuation) {
              failContinuation = false;
              throw new ConnectError("List continuation failed", Code.Internal);
            }
            return {
              stream: false,
              service: ApiKeyService,
              method,
              header: new Headers(),
              trailer: new Headers(),
              message: create(ListApiKeysResponseSchema, {
                apiKeys: [activeLaterKey],
                nextPageToken: "",
              }),
            } as never;
          }
          return {
            stream: false,
            service: ApiKeyService,
            method,
            header: new Headers(),
            trailer: new Headers(),
            message: create(ListApiKeysResponseSchema, {
              apiKeys: revokedKeys,
              nextPageToken: "page-2",
            }),
          } as never;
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

    renderConsole(`/orgs/${MOCK_IDS.northwind}/api-keys`, { transport });
    await screen.findByText(/revoked-key-1 · Revoked/);

    const filterGroup = screen.getByRole("radiogroup", {
      name: "API key state",
    });
    await click(within(filterGroup).getByRole("radio", { name: "Active" }));

    expect(
      screen.getByText("No active keys among those loaded so far"),
    ).toBeTruthy();
    expect(
      screen.getByText(
        "More API keys are available. Use Show more below to load them, or create a new key above.",
      ),
    ).toBeTruthy();

    await click(screen.getByRole("button", { name: "Show more" }));
    expect(
      await screen.findByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    expect(
      screen.getByText(
        "More API keys are available. Load the next page below to see them, or create a new key above.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText(/Show more below/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

    await click(screen.getByRole("button", { name: "Try again" }));
    expect(
      await screen.findByText(/later-page-active-key · Active/),
    ).toBeTruthy();
    expect(pageTokens).toEqual(["", "page-2", "page-2"]);
  });

  test("declares no active keys once all pages are loaded", async () => {
    const mock = createMockTransport();
    const { apiKeys } = await createClient(ApiKeyService, mock).listApiKeys({
      organizationId: MOCK_IDS.acme,
    });
    const revokedKey = {
      ...apiKeys[0]!,
      apiKeyId: "0193a000-0000-7000-8000-000000000803",
      name: "only-revoked-key",
      state: ApiKeyState.REVOKED,
    };
    const transport: Transport = {
      ...mock,
      unary: async (
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      ) => {
        if (method.name === "ListApiKeys") {
          return {
            stream: false,
            service: ApiKeyService,
            method,
            header: new Headers(),
            trailer: new Headers(),
            message: create(ListApiKeysResponseSchema, {
              apiKeys: [revokedKey],
              nextPageToken: "",
            }),
          } as never;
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

    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/only-revoked-key · Revoked/);

    const filterGroup = screen.getByRole("radiogroup", {
      name: "API key state",
    });
    await click(within(filterGroup).getByRole("radio", { name: "Active" }));

    expect(screen.getByText("No active personal API keys")).toBeTruthy();
  });
});

describe("an empty organization ID segment", () => {
  test.each(["/orgs//requests", "/orgs//members"])(
    "shows the not-found page at %s and reads no organization",
    async (path) => {
      const mock = createMockTransport();
      const organizationReads: unknown[] = [];
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          if (method.name === OrganizationService.method.getOrganization.name)
            organizationReads.push(args[3]);
          return mock.unary(method, ...args);
        },
      };
      renderConsole(path, { transport });

      expect(
        await screen.findByRole("heading", { name: "Page not found" }),
      ).toBeTruthy();
      await settle();
      expect(organizationReads).toEqual([]);
    },
  );
});

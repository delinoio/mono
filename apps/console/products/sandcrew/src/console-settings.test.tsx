// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  AgentVendor,
  CredentialScope,
  CredentialUpdateSource,
  GuestOs,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  CredentialService,
  ListSessionSecretsResponseSchema,
  ListVendorCredentialsResponseSchema,
  SessionSecretSchema,
  SessionSecretWriteMode,
  VendorCredentialSchema,
} from "@delino/sandcrew-protos/v1/credential_pb";
import {
  GetOrganizationSettingsResponseSchema,
  ListRunnerProfilesResponseSchema,
  OrganizationService,
  RunnerProfileSchema,
  UpdateOrganizationSettingsResponseSchema,
  type GetOrganizationSettingsResponse,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { create, isMessage } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { onlineManager } from "@tanstack/react-query";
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
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QUERY_STALE_TIME_MS } from "../../../src/shared/query-client.ts";
import { createQueryClient, invalidateServices } from "./api.ts";
import { MAX_AUTH_JSON_BYTES } from "./components/credentials.tsx";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  choose,
  click,
  holdResponse,
  isDisabled,
  recording,
  renderConsole,
  settle,
  storedText,
  testQueryClient,
  type,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

// A browser moves focus to the page body when the focused button becomes
// disabled. happy-dom keeps focus, so mirror the browser for the pending state.
async function dropFocusToBody() {
  await act(async () => {
    const other = document.createElement("button");
    document.body.append(other);
    other.focus();
    other.remove();
  });
}

describe("settings: credential deletion while the list fails", () => {
  const surfaces = [
    {
      name: "organization settings for an owner",
      path: `/orgs/${ACME}/settings/organization`,
      deleteLabel: "Delete the Claude Code credential",
    },
    {
      name: "personal settings for a member",
      path: `/orgs/${MOCK_IDS.northwind}/settings`,
      deleteLabel: "Delete the OpenAI Codex credential",
    },
  ];

  /** A transport whose credential list fails on demand with a code. */
  function failingList() {
    const { transport: recorded, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const state: { code: Code | undefined } = { code: undefined };
    const transport: Transport = {
      ...recorded,
      async unary(method, ...rest) {
        if (method.name === "ListVendorCredentials" && state.code != null) {
          calls.push({ method: "ListVendorCredentials(failed)", input: {} });
          throw new ConnectError("list failed", state.code);
        }
        return recorded.unary(method, ...rest);
      },
    };
    return { transport, calls, state, queryClient: testQueryClient() };
  }

  const deletes = (calls: { method: string }[]) =>
    calls.filter((c) => c.method === "DeleteVendorCredential");

  describe.each(surfaces)("$name", ({ path, deleteLabel }) => {
    test("closes the confirmation on PermissionDenied and needs a fresh click after recovery", async () => {
      const { transport, calls, state, queryClient } = failingList();
      renderConsole(path, { transport, queryClient });
      await click(await screen.findByRole("button", { name: deleteLabel }));
      expect(await screen.findByRole("alertdialog")).toBeTruthy();

      state.code = Code.PermissionDenied;
      await act(async () => {
        await invalidateServices(queryClient, CredentialService);
      });
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(
        await screen.findByRole("button", { name: "Try again" }),
      ).toBeTruthy();

      // A successful refetch shows the list but does not reopen the dialog.
      state.code = undefined;
      await click(screen.getByRole("button", { name: "Try again" }));
      await screen.findByRole("button", { name: deleteLabel });
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(deletes(calls)).toHaveLength(0);

      // A fresh click opens the ordinary confirmation, which deletes.
      await click(screen.getByRole("button", { name: deleteLabel }));
      const dialog = await screen.findByRole("alertdialog");
      await click(
        within(dialog).getByRole("button", { name: "Delete credential" }),
      );
      await waitFor(() => expect(deletes(calls)).toHaveLength(1));
    });

    // These codes also make the shell leave the page (sign-in or the
    // organization list), so no retry button exists to assert on.
    test.each([Code.Unauthenticated, Code.NotFound] as const)(
      "closes the confirmation and sends no delete when the list fails with code %s",
      async (code) => {
        const { transport, calls, state, queryClient } = failingList();
        renderConsole(path, { transport, queryClient });
        await click(await screen.findByRole("button", { name: deleteLabel }));
        expect(await screen.findByRole("alertdialog")).toBeTruthy();

        state.code = code;
        await act(async () => {
          await invalidateServices(queryClient, CredentialService);
        });
        await settle();
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
        expect(deletes(calls)).toHaveLength(0);
      },
    );

    test("keeps the confirmation usable after a transient Unavailable error with cached data", async () => {
      const { transport, calls, state, queryClient } = failingList();
      renderConsole(path, { transport, queryClient });
      await click(await screen.findByRole("button", { name: deleteLabel }));
      await screen.findByRole("alertdialog");

      state.code = Code.Unavailable;
      await act(async () => {
        await invalidateServices(queryClient, CredentialService);
      });
      await settle();
      const dialog = screen.getByRole("alertdialog");
      state.code = undefined;
      await click(
        within(dialog).getByRole("button", { name: "Delete credential" }),
      );
      await waitFor(() => expect(deletes(calls)).toHaveLength(1));
    });
  });
});

describe("settings: deletion confirmations follow the latest list", () => {
  const secretId = "0193b000-0000-7000-8000-0000000000e1";
  const credentialId = "0193b000-0000-7000-8000-0000000000e2";
  const createdAt = create(TimestampSchema, { seconds: 1n });
  const secret = () =>
    create(SessionSecretSchema, {
      sessionSecretId: secretId,
      name: "GITHUB_TOKEN",
      createdAt,
      valueSetAt: createdAt,
    });
  const credential = () =>
    create(VendorCredentialSchema, {
      vendorCredentialId: credentialId,
      scope: CredentialScope.ORGANIZATION,
      vendor: AgentVendor.CLAUDE_CODE,
      kind: VendorCredentialKind.API_KEY,
      ownerUserId: "",
      createdAt,
      valueSetAt: createdAt,
      updatedBy: CredentialUpdateSource.USER,
    });

  const surfaces = [
    {
      name: "session secret on user settings",
      path: `/orgs/${ACME}/settings?tab=secrets`,
      deleteMethod: "DeleteSessionSecret",
      deleteLabel: "Delete GITHUB_TOKEN",
      confirmLabel: "Delete secret",
      removedText: "No session secrets",
      field: "sessionSecretId",
      id: secretId,
    },
    {
      name: "organization vendor credential on organization settings",
      path: `/orgs/${ACME}/settings/organization`,
      deleteMethod: "DeleteVendorCredential",
      deleteLabel: "Delete the Claude Code credential",
      confirmLabel: "Delete credential",
      removedText: "Set the Claude Code credential",
      field: "vendorCredentialId",
      id: credentialId,
    },
  ] as const;

  describe.each(surfaces)("$name", (surface) => {
    test("closes when a refresh removes the entry and needs a fresh selection", async () => {
      let now = 1_700_000_000_000;
      using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
      let secretList = [secret()];
      let vendorList = [credential()];
      const base = createMockTransport({ agentStepMs: 5 });
      const { transport: recorded, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name === "ListSessionSecrets") {
            return {
              method,
              header: new Headers(),
              trailer: new Headers(),
              stream: false,
              service: method.parent,
              message: create(ListSessionSecretsResponseSchema, {
                secrets: secretList,
                nextPageToken: "",
              }),
            } as never;
          }
          if (method.name === "ListVendorCredentials") {
            return {
              method,
              header: new Headers(),
              trailer: new Headers(),
              stream: false,
              service: method.parent,
              message: create(ListVendorCredentialsResponseSchema, {
                credentials: vendorList,
                nextPageToken: "",
              }),
            } as never;
          }
          if (
            method.name === "DeleteSessionSecret" ||
            method.name === "DeleteVendorCredential"
          ) {
            throw new ConnectError("entry no longer exists", Code.NotFound);
          }
          return base.unary(method, ...rest);
        },
      });
      const deletions = () =>
        calls.filter((call) => call.method === surface.deleteMethod);
      renderConsole(surface.path, {
        transport: recorded,
        queryClient: createQueryClient(),
      });
      await click(
        await screen.findByRole("button", { name: surface.deleteLabel }),
      );
      expect(await screen.findByRole("alertdialog")).toBeTruthy();

      // A successful empty refresh arrives while the confirmation is open.
      now += QUERY_STALE_TIME_MS + 1;
      secretList = [];
      vendorList = [];
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await settle();
      // A stale confirmation would still send a deletion for the removed ID.
      const remaining = screen.queryByRole("button", {
        name: surface.confirmLabel,
      });
      if (remaining) await click(remaining);
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      if (surface.field === "sessionSecretId") {
        expect(await screen.findByText(surface.removedText)).toBeTruthy();
      } else {
        expect(
          await screen.findByRole("button", { name: surface.removedText }),
        ).toBeTruthy();
      }
      expect(deletions()).toHaveLength(0);

      // A later refresh that lists the entry again does not reopen the prompt.
      now += QUERY_STALE_TIME_MS + 1;
      secretList = [secret()];
      vendorList = [credential()];
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await waitFor(() =>
        expect(
          screen.getByRole("button", { name: surface.deleteLabel }),
        ).toBeTruthy(),
      );
      expect(screen.queryByRole("alertdialog")).toBeNull();

      // A fresh Delete click opens the confirmation and sends its deletion.
      await click(screen.getByRole("button", { name: surface.deleteLabel }));
      const fresh = await screen.findByRole("alertdialog");
      await click(
        within(fresh).getByRole("button", { name: surface.confirmLabel }),
      );
      await waitFor(() => expect(deletions()).toHaveLength(1));
      const input = deletions()[0]!.input as Record<string, unknown>;
      expect(input[surface.field]).toBe(surface.id);
    });
  });
});

describe("settings", () => {
  test("synchronizes user settings tabs on in-app navigation and popstate", async () => {
    const transport = createMockTransport({ agentStepMs: 5 });
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await screen.findByRole("heading", { name: "Your vendor credentials" });
    expect(
      screen.getByRole("heading", { name: "Session secrets" }),
    ).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Notifications" })).toBeTruthy();

    const tabs = screen.getByRole("radiogroup", { name: "Settings category" });
    await click(within(tabs).getByRole("radio", { name: "Session secrets" }));
    expect(window.location.search).toBe("?tab=secrets");
    expect(
      screen.queryByRole("heading", { name: "Your vendor credentials" }),
    ).toBeNull();
    expect(
      screen.getByRole("heading", { name: "Session secrets" }),
    ).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Notifications" })).toBeNull();

    // Clicking the sidebar Settings link navigates in-app to the query-free path.
    const nav = screen.getByRole("navigation", { name: "Organization" });
    await click(within(nav).getByRole("link", { name: "Settings" }));
    expect(window.location.search).toBe("");
    expect(
      screen.getByRole("heading", { name: "Your vendor credentials" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Session secrets" }),
    ).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Notifications" })).toBeTruthy();

    // Browser history traversal updates the selected tab as well.
    window.history.replaceState(
      null,
      "",
      `/orgs/${ACME}/settings?tab=notifications`,
    );
    await act(async () => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(
      screen.queryByRole("heading", { name: "Your vendor credentials" }),
    ).toBeNull();
    expect(
      screen.queryByRole("heading", { name: "Session secrets" }),
    ).toBeNull();
    expect(screen.getByRole("heading", { name: "Notifications" })).toBeTruthy();
  });

  test("adds a history entry for another user settings category and restores it on Back", async () => {
    const transport = createMockTransport({ agentStepMs: 5 });
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    const nav = await screen.findByRole("navigation", { name: "Organization" });
    await click(within(nav).getByRole("link", { name: "Settings" }));
    await screen.findByRole("heading", { level: 1, name: "Settings" });
    const tabs = screen.getByRole("radiogroup", { name: "Settings category" });
    const before = window.history.length;

    await click(within(tabs).getByRole("radio", { name: "Notifications" }));
    expect(window.location.search).toBe("?tab=notifications");
    expect(window.history.length).toBe(before + 1);

    await click(within(tabs).getByRole("radio", { name: "Session secrets" }));
    expect(window.location.search).toBe("?tab=secrets");
    expect(window.history.length).toBe(before + 2);

    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(window.location.search).toBe("?tab=notifications");
    expect(screen.getByRole("heading", { name: "Notifications" })).toBeTruthy();
    expect(
      screen.queryByRole("heading", { name: "Session secrets" }),
    ).toBeNull();
  });

  test("saves a vendor credential without showing or storing its value", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the Claude Code credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await choose(
      within(dialog).getByRole("combobox", { name: "Kind" }),
      "Claude Code token",
    );
    const input = within(dialog).getByLabelText(
      "Claude Code token",
    ) as HTMLInputElement;
    expect(input.type).toBe("password");
    await type(input, "sk-ant-oat-secret-value");
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const list = screen.getByRole("list", { name: "Your vendor credentials" });
    await waitFor(() =>
      expect(within(list).getByText(/Claude Code token · set/)).toBeTruthy(),
    );
    const set = calls.find((c) => c.method === "SetVendorCredential")!
      .input as {
      value: Uint8Array;
    };
    expect(new TextDecoder().decode(set.value)).toBe("sk-ant-oat-secret-value");
    expect(document.body.textContent).not.toContain("sk-ant-oat-secret-value");
    expect(storedText()).not.toContain("sk-ant-oat-secret-value");
  });

  test("keeps a confirmed organization credential save and delete when the list refresh fails", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let failList = false;
    const listTransport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListVendorCredentials" && failList) {
          throw new ConnectError("deadline exceeded", Code.DeadlineExceeded);
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport, calls } = recording(listTransport);
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    await screen.findByRole("list", {
      name: "Organization vendor credentials",
    });
    const setLabel = "Set the OpenAI Codex credential";
    const replaceLabel = "Replace the OpenAI Codex credential";
    const deleteLabel = "Delete the OpenAI Codex credential";
    await click(screen.getByRole("button", { name: setLabel }));

    failList = true;
    const dialog = await screen.findByRole("dialog");
    await type(within(dialog).getByLabelText("API key"), "inert-value");
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const warning = await screen.findByText(/The last refresh failed/);
    expect(warning.textContent).toContain("deadline_exceeded");
    expect(screen.getByRole("button", { name: replaceLabel })).toBeTruthy();
    expect(screen.getByRole("button", { name: deleteLabel })).toBeTruthy();
    expect(screen.queryByRole("button", { name: setLabel })).toBeNull();

    const writes = () =>
      calls.filter(
        (call) =>
          call.method === "SetVendorCredential" ||
          call.method === "DeleteVendorCredential",
      );
    const writesBeforeRetry = writes().length;
    failList = false;
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(writes().length).toBe(writesBeforeRetry);
    expect(screen.getByRole("button", { name: replaceLabel })).toBeTruthy();
    expect(screen.getByRole("button", { name: deleteLabel })).toBeTruthy();

    await click(screen.getByRole("button", { name: deleteLabel }));
    const confirm = await screen.findByRole("alertdialog");
    failList = true;
    await click(
      within(confirm).getByRole("button", { name: "Delete credential" }),
    );
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(
      (await screen.findByText(/The last refresh failed/)).textContent,
    ).toContain("deadline_exceeded");
    expect(screen.getByRole("button", { name: setLabel })).toBeTruthy();
    expect(screen.queryByRole("button", { name: replaceLabel })).toBeNull();
    expect(screen.queryByRole("button", { name: deleteLabel })).toBeNull();

    failList = false;
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(screen.getByRole("button", { name: setLabel })).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetVendorCredential"),
    ).toHaveLength(1);
    expect(
      calls.filter((call) => call.method === "DeleteVendorCredential"),
    ).toHaveLength(1);
  });

  test("keeps a new credential draft when an earlier dismissed save finishes", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetVendorCredential") await held;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const open = async () => {
      await click(
        await screen.findByRole("button", {
          name: "Set the Claude Code credential",
        }),
      );
      const dialog = await screen.findByRole("dialog");
      await choose(
        within(dialog).getByRole("combobox", { name: "Kind" }),
        "Claude Code token",
      );
      return dialog;
    };
    let dialog = await open();
    await type(within(dialog).getByLabelText("Claude Code token"), "first");
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    dialog = await open();
    const input = within(dialog).getByLabelText(
      "Claude Code token",
    ) as HTMLInputElement;
    await type(input, "second");
    await act(async () => release());
    await settle();
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(input.value).toBe("second");
  });

  test("serializes replacement saves for one organization credential across dialog reopenings", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const firstWrite = holdResponse();
    let setCalls = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetVendorCredential") {
          setCalls++;
          if (setCalls === 1) await firstWrite.promise;
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    const writes = () =>
      calls.filter((c) => c.method === "SetVendorCredential");
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport: recorded,
    });
    const openReplace = async () => {
      await click(
        await screen.findByRole("button", {
          name: "Replace the Claude Code credential",
        }),
      );
      return screen.findByRole("dialog");
    };

    let dialog = await openReplace();
    let form = within(dialog);
    await type(form.getByLabelText("API key"), "older-inert-value");
    await click(form.getByRole("button", { name: "Save credential" }));
    await waitFor(() => expect(writes()).toHaveLength(1));
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    try {
      dialog = await openReplace();
      form = within(dialog);
      await choose(
        form.getByRole("combobox", { name: "Kind" }),
        "Claude Code token",
      );
      const token = form.getByLabelText(
        "Claude Code token",
      ) as HTMLInputElement;
      await type(token, "newer-inert-value");
      await click(form.getByRole("button", { name: "Save credential" }));
      // The newer write waits for the held older write to settle instead of
      // reaching the control plane first and being replaced by it.
      await settle();
      expect(writes()).toHaveLength(1);
      expect(isDisabled(token)).toBe(true);

      await act(async () => firstWrite.resolve());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const list = screen.getByRole("list", {
        name: "Organization vendor credentials",
      });
      await waitFor(() =>
        expect(within(list).getByText(/Claude Code token · set/)).toBeTruthy(),
      );
      expect(
        writes().map((c) => {
          const input = c.input as { value: Uint8Array };
          return new TextDecoder().decode(input.value);
        }),
      ).toEqual(["older-inert-value", "newer-inert-value"]);
    } finally {
      await act(async () => firstWrite.resolve());
    }
  });

  test("starts credential replacement with the stored kind and lets the user choose another", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListVendorCredentials") {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "claude-token",
                  scope: CredentialScope.USER,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.CLAUDE_OAUTH_TOKEN,
                  ownerUserId: MOCK_USER,
                  updatedBy: CredentialUpdateSource.USER,
                }),
                create(VendorCredentialSchema, {
                  vendorCredentialId: "codex-auth-json",
                  scope: CredentialScope.USER,
                  vendor: AgentVendor.OPENAI_CODEX,
                  kind: VendorCredentialKind.CODEX_AUTH_JSON,
                  ownerUserId: MOCK_USER,
                  updatedBy: CredentialUpdateSource.USER,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        return response;
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const list = await screen.findByRole("list", {
      name: "Your vendor credentials",
    });
    await waitFor(() =>
      expect(within(list).getByText(/Claude Code token · set/)).toBeTruthy(),
    );
    await waitFor(() =>
      expect(within(list).getByText(/Codex auth\.json · set/)).toBeTruthy(),
    );

    const openReplace = async (vendor: string) => {
      await click(
        screen.getByRole("button", {
          name: `Replace the ${vendor} credential`,
        }),
      );
      return screen.findByRole("dialog");
    };
    const close = async (dialog: HTMLElement) => {
      await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    };

    let dialog = await openReplace("Claude Code");
    let form = within(dialog);
    expect(form.getByRole("combobox", { name: "Kind" }).textContent).toBe(
      "Claude Code token",
    );
    expect(
      (form.getByLabelText("Claude Code token") as HTMLInputElement).type,
    ).toBe("password");
    expect(form.queryByLabelText("API key")).toBeNull();
    await choose(form.getByRole("combobox", { name: "Kind" }), "API key");
    expect((form.getByLabelText("API key") as HTMLInputElement).type).toBe(
      "password",
    );
    expect(form.queryByLabelText("Claude Code token")).toBeNull();
    await close(dialog);

    dialog = await openReplace("OpenAI Codex");
    form = within(dialog);
    expect(form.getByRole("combobox", { name: "Kind" }).textContent).toBe(
      "Codex auth.json",
    );
    expect(
      (form.getByLabelText("auth.json file") as HTMLInputElement).type,
    ).toBe("file");
    expect(form.queryByLabelText("API key")).toBeNull();
    await choose(form.getByRole("combobox", { name: "Kind" }), "API key");
    expect((form.getByLabelText("API key") as HTMLInputElement).type).toBe(
      "password",
    );
    expect(form.queryByLabelText("auth.json file")).toBeNull();
    await close(dialog);

    expect(calls.some((c) => c.method === "SetVendorCredential")).toBe(false);
  });

  test.each([
    ["personal", "API key", `/orgs/${ACME}/settings`],
    ["personal", "auth.json", `/orgs/${ACME}/settings`],
    ["organization", "API key", `/orgs/${ACME}/settings/organization`],
  ] as const)(
    "blocks %s credential %s edits while the save is pending and clears the saved value",
    async (scope, flow, path) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "SetVendorCredential") await held.promise;
          return base.unary(method, ...rest);
        },
      };
      const { transport: recorded, calls } = recording(transport);
      renderConsole(path, { transport: recorded });
      const open = async () => {
        await click(
          // The button reads "Replace" once the credential is saved.
          await screen.findByRole("button", {
            name: /^(Set|Replace) the OpenAI Codex credential$/,
          }),
        );
        return screen.findByRole("dialog");
      };
      let dialog = await open();
      let form = within(dialog);
      const kind = form.queryByRole("combobox", { name: "Kind" });
      let field: HTMLInputElement;
      if (flow === "auth.json") {
        await choose(kind!, "Codex auth.json");
        field = form.getByLabelText("auth.json file") as HTMLInputElement;
        const file = new File(['{"OPENAI_API_KEY":"first"}'], "auth.json", {
          type: "application/json",
        });
        await act(async () =>
          fireEvent.change(field, { target: { files: [file] } }),
        );
        await waitFor(() =>
          expect(form.getByText("Selected: auth.json")).toBeTruthy(),
        );
      } else {
        field = form.getByLabelText("API key") as HTMLInputElement;
        await type(field, "first-value");
      }
      await click(form.getByRole("button", { name: "Save credential" }));
      // The request is held: the kind and value fields are disabled, so no
      // newer draft is accepted, and Cancel still works.
      if (scope === "organization") {
        expect(kind).toBeNull();
      } else {
        expect(isDisabled(kind!)).toBe(true);
      }
      expect(isDisabled(field)).toBe(true);
      expect(isDisabled(form.getByRole("button", { name: "Cancel" }))).toBe(
        false,
      );
      if (flow === "API key") expect(field.value).toBe("first-value");
      await act(async () => held.resolve());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const writes = calls.filter((c) => c.method === "SetVendorCredential");
      expect(writes).toHaveLength(1);
      const sent = new TextDecoder().decode(
        (writes[0]!.input as { value: Uint8Array }).value,
      );
      expect(sent).toBe(
        flow === "API key" ? "first-value" : '{"OPENAI_API_KEY":"first"}',
      );
      // The saved value is gone: the next opening starts with the stored kind
      // selected and an empty, editable input.
      dialog = await open();
      form = within(dialog);
      if (flow === "auth.json") {
        expect(form.getByRole("combobox", { name: "Kind" }).textContent).toBe(
          "Codex auth.json",
        );
        const reopened = form.getByLabelText(
          "auth.json file",
        ) as HTMLInputElement;
        expect(reopened.value).toBe("");
        expect(isDisabled(reopened)).toBe(false);
      } else {
        const reopened = form.getByLabelText("API key") as HTMLInputElement;
        expect(reopened.value).toBe("");
        expect(isDisabled(reopened)).toBe(false);
      }
      expect(form.queryByText("Selected: auth.json")).toBeNull();
    },
  );

  test("moves focus to the credential field of the selected kind in personal settings", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    const opener = await screen.findByRole("button", {
      name: "Set the OpenAI Codex credential",
    });
    // A synthetic click does not focus its target. A user's click does, and
    // the dialog returns focus to the element that had focus at opening.
    act(() => opener.focus());
    await click(opener);
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    const kind = form.getByRole("combobox", { name: "Kind" });
    await waitFor(() =>
      expect(document.activeElement).toBe(form.getByLabelText("API key")),
    );
    await choose(kind, "Codex auth.json");
    await waitFor(() =>
      expect(document.activeElement).toBe(
        form.getByLabelText("auth.json file"),
      ),
    );
    await choose(kind, "API key");
    await waitFor(() =>
      expect(document.activeElement).toBe(form.getByLabelText("API key")),
    );
    await choose(kind, "Codex auth.json");
    await act(async () =>
      fireEvent.keyDown(document.activeElement as Element, { key: "Escape" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("button", {
          name: "Set the OpenAI Codex credential",
        }),
      ),
    );
    expect(opener.isConnected).toBe(true);
  });

  test("rejects an auth.json file that is not a JSON object", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await choose(
      within(dialog).getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = within(dialog).getByLabelText(
      "auth.json file",
    ) as HTMLInputElement;
    const file = new File(["[1]"], "auth.json", { type: "application/json" });
    await act(async () => {
      fireEvent.change(input, { target: { files: [file] } });
    });
    await settle();
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    expect(
      await within(dialog).findByText("The file is not a JSON object."),
    ).toBeTruthy();
  });

  test("rejects an auth.json file that starts with a UTF-8 byte order mark", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await choose(
      within(dialog).getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = within(dialog).getByLabelText(
      "auth.json file",
    ) as HTMLInputElement;
    const file = new File(["\uFEFF{}"], "auth.json", {
      type: "application/json",
    });
    await act(async () => {
      fireEvent.change(input, { target: { files: [file] } });
    });
    await settle();
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    expect(
      await within(dialog).findByText("The file is not valid JSON."),
    ).toBeTruthy();
  });

  test.each([
    ["personal", `/orgs/${ACME}/settings`, "Your Claude Code credential"],
    [
      "organization",
      `/orgs/${ACME}/settings/organization`,
      "Organization Claude Code credential",
    ],
  ])(
    "names the %s scope in the credential dialog",
    async (_scope, path, title) => {
      renderConsole(path);
      await click(
        await screen.findByRole("button", {
          // The mock seeds an organization credential and no personal one.
          name: /^(Set|Replace) the Claude Code credential$/,
        }),
      );
      expect(await screen.findByRole("dialog", { name: title })).toBeTruthy();
    },
  );

  test("ties the file error to the auth.json input while it shows", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file");
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(input.getAttribute("aria-describedby")).toBeNull();

    await click(form.getByRole("button", { name: "Save credential" }));
    expect(input.getAttribute("aria-invalid")).toBe("true");
    const error = document.getElementById(
      input.getAttribute("aria-describedby") ?? "",
    );
    expect(error?.textContent).toBe("Choose the auth.json file.");

    const file = new File(["{}"], "auth.json", { type: "application/json" });
    await act(async () =>
      fireEvent.change(input, { target: { files: [file] } }),
    );
    const selectedFile = await form.findByRole("status");
    expect(selectedFile.textContent).toBe("Selected: auth.json");
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(input.getAttribute("aria-describedby")).toBe(selectedFile.id);

    const malformed = new File(["[1]"], "invalid.json", {
      type: "application/json",
    });
    await act(async () =>
      fireEvent.change(input, { target: { files: [malformed] } }),
    );
    await waitFor(() =>
      expect(form.getByRole("status").textContent).toBe(
        "Selected: invalid.json",
      ),
    );
    const invalidSelectedFile = form.getByRole("status");
    await click(form.getByRole("button", { name: "Save credential" }));
    const invalidFileError = await form.findByRole("alert");
    expect(invalidFileError.textContent).toBe("The file is not a JSON object.");
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(input.getAttribute("aria-describedby")).toBe(
      `${invalidSelectedFile.id} ${invalidFileError.id}`,
    );
  });

  test("describes the selected auth.json after resetting the native file input", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file") as HTMLInputElement;

    await click(form.getByRole("button", { name: "Save credential" }));
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(form.queryByRole("status")).toBeNull();
    const missingFileError = document.getElementById(
      input.getAttribute("aria-describedby") ?? "",
    );
    expect(missingFileError?.textContent).toBe("Choose the auth.json file.");

    const file = new File(["{}"], "read.json", {
      type: "application/json",
    });
    let release = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const read = file.arrayBuffer.bind(file);
    file.arrayBuffer = async () => {
      await held;
      return read();
    };
    await act(async () => {
      fireEvent.change(input, { target: { files: [file] } });
    });
    await act(async () => release());

    const status = await form.findByRole("status");
    expect(status.textContent).toBe("Selected: read.json");
    expect(form.getByText("Selected: read.json")).toBe(status);
    expect(input.value).toBe("");
    expect(input.getAttribute("aria-invalid")).toBeNull();
    const describedBy = input.getAttribute("aria-describedby");
    expect(describedBy).toBe(status.id);
    expect(document.getElementById(describedBy ?? "")).toBe(status);

    await click(form.getByRole("button", { name: "Save credential" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const writes = calls.filter((c) => c.method === "SetVendorCredential");
    expect(writes).toHaveLength(1);
    expect(
      new TextDecoder().decode(
        (writes[0]!.input as { value: Uint8Array }).value,
      ),
    ).toBe("{}");
  });

  test("drops a credential file read that ends after the dialog closes", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    const open = async () => {
      await click(
        await screen.findByRole("button", {
          name: "Set the OpenAI Codex credential",
        }),
      );
      const dialog = await screen.findByRole("dialog");
      await choose(
        within(dialog).getByRole("combobox", { name: "Kind" }),
        "Codex auth.json",
      );
      return dialog;
    };
    let dialog = await open();
    const file = new File(['{"OPENAI_API_KEY":"k"}'], "auth.json", {
      type: "application/json",
    });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const read = file.arrayBuffer.bind(file);
    file.arrayBuffer = async () => {
      await held;
      return read();
    };
    await act(async () => {
      fireEvent.change(within(dialog).getByLabelText("auth.json file"), {
        target: { files: [file] },
      });
    });
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    dialog = await open();
    await act(async () => release());
    await settle();
    expect(within(dialog).queryByText("Selected: auth.json")).toBeNull();
  });

  test("preserves file errors until a readable, valid selection replaces them", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file");
    const save = form.getByRole("button", { name: "Save credential" });
    const credentialWrites = () =>
      calls.filter((c) => c.method === "SetVendorCredential");

    const oversized = new File(
      [new Uint8Array(MAX_AUTH_JSON_BYTES + 1)],
      "oversized.json",
    );
    let reads = 0;
    oversized.arrayBuffer = async () => {
      reads++;
      return new ArrayBuffer(0);
    };
    await act(async () =>
      fireEvent.change(input, { target: { files: [oversized] } }),
    );
    expect(form.getByRole("alert").textContent).toBe(
      "The file is larger than 64 KiB.",
    );
    expect(form.queryByText("Selected: oversized.json")).toBeNull();
    await click(save);
    expect(form.getByRole("alert").textContent).toBe(
      "The file is larger than 64 KiB.",
    );
    expect(reads).toBe(0);
    expect(credentialWrites()).toHaveLength(0);

    const unreadable = new File(["{}"], "unreadable.json");
    unreadable.arrayBuffer = async () => {
      throw new DOMException("Synthetic read failure", "NotReadableError");
    };
    await act(async () =>
      fireEvent.change(input, { target: { files: [unreadable] } }),
    );
    expect(form.getByRole("alert").textContent).toBe(
      "Could not read the file.",
    );
    await click(save);
    expect(form.getByRole("alert").textContent).toBe(
      "Could not read the file.",
    );
    expect(credentialWrites()).toHaveLength(0);

    const malformed = new File(
      ['{"account":"', new Uint8Array([0xff]), '"}'],
      "malformed.json",
    );
    await act(async () =>
      fireEvent.change(input, { target: { files: [malformed] } }),
    );
    expect(await form.findByText("Selected: malformed.json")).toBeTruthy();
    await click(save);
    expect(form.getByRole("alert").textContent).toBe(
      "The file is not valid JSON.",
    );
    expect(credentialWrites()).toHaveLength(0);

    const json = new TextEncoder().encode('{"account":"café"}');
    const validBytes = new Uint8Array(MAX_AUTH_JSON_BYTES).fill(0x20);
    validBytes.set(json);
    const valid = new File([validBytes], "valid.json");
    await act(async () =>
      fireEvent.change(input, { target: { files: [valid] } }),
    );
    expect(await form.findByText("Selected: valid.json")).toBeTruthy();
    expect(form.queryByRole("alert")).toBeNull();
    await click(save);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(credentialWrites()).toHaveLength(1);
    const inputBytes = (credentialWrites()[0]!.input as { value: Uint8Array })
      .value;
    expect(inputBytes).toEqual(validBytes);
  });

  test("clears a rejected auth.json save error when another kind replaces the file", async () => {
    const base = createMockTransport();
    const rejection = "auth.json has no ChatGPT tokens";
    let rejectSave = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetVendorCredential" && rejectSave) {
          rejectSave = false;
          throw new ConnectError(rejection, Code.InvalidArgument);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    const kind = form.getByRole("combobox", { name: "Kind" });
    await choose(kind, "Codex auth.json");
    const input = form.getByLabelText("auth.json file") as HTMLInputElement;
    const file = new File(["{}"], "auth.json", { type: "application/json" });
    await act(async () => {
      fireEvent.change(input, { target: { files: [file] } });
    });
    expect(await form.findByText("Selected: auth.json")).toBeTruthy();
    await click(form.getByRole("button", { name: "Save credential" }));
    expect((await form.findByRole("alert")).textContent).toBe(
      `${rejection} (invalid_argument)`,
    );

    await choose(kind, "API key");
    expect(form.queryByRole("alert")).toBeNull();
    expect(form.queryByLabelText("auth.json file")).toBeNull();
    const field = form.getByLabelText("API key") as HTMLInputElement;
    await type(field, "inert-label");
    expect(field.value).toBe("inert-label");
    expect(form.queryByRole("alert")).toBeNull();

    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await click(
      screen.getByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const reopened = await screen.findByRole("dialog");
    expect(within(reopened).queryByRole("alert")).toBeNull();
  });

  test("waits for a pending file read and submits only the current file", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file");
    const first = new File(['{"account":"previous"}'], "previous.json");
    await act(async () =>
      fireEvent.change(input, { target: { files: [first] } }),
    );
    expect(await form.findByText("Selected: previous.json")).toBeTruthy();

    const second = new File(['{"account":"current"}'], "current.json");
    const read = second.arrayBuffer.bind(second);
    let release = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    second.arrayBuffer = async () => {
      await held;
      return read();
    };
    await act(async () =>
      fireEvent.change(input, { target: { files: [second] } }),
    );
    const save = form.getByRole("button", { name: "Save credential" });
    expect(form.getByText("Reading current.json…")).toBeTruthy();
    expect(isDisabled(save)).toBe(true);
    await click(save);
    expect(form.queryByText("Selected: previous.json")).toBeNull();
    expect(form.getByText("Reading current.json…")).toBeTruthy();
    expect(form.queryByRole("alert")).toBeNull();
    expect(calls.some((c) => c.method === "SetVendorCredential")).toBe(false);

    await act(async () => release());
    expect(await form.findByText("Selected: current.json")).toBeTruthy();
    expect(form.queryByText("Reading current.json…")).toBeNull();
    expect(form.queryByRole("alert")).toBeNull();
    expect(isDisabled(save)).toBe(false);
    await click(save);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const writes = calls.filter((c) => c.method === "SetVendorCredential");
    expect(writes).toHaveLength(1);
    const inputBytes = (writes[0]!.input as { value: Uint8Array }).value;
    expect(new TextDecoder().decode(inputBytes)).toBe('{"account":"current"}');
  });

  test("disables Save while an empty auth.json object is still being read", async () => {
    const base = createMockTransport();
    const writeHeld = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetVendorCredential") await writeHeld.promise;
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file") as HTMLInputElement;
    const file = new File(["{}"], "auth.json", { type: "application/json" });
    const readHeld = holdResponse();
    const read = file.arrayBuffer.bind(file);
    file.arrayBuffer = async () => {
      await readHeld.promise;
      return read();
    };
    await act(async () =>
      fireEvent.change(input, { target: { files: [file] } }),
    );
    const save = form.getByRole("button", { name: "Save credential" });
    expect(form.getByText("Reading auth.json…")).toBeTruthy();
    expect(isDisabled(save)).toBe(true);
    expect(form.queryByRole("alert")).toBeNull();
    const credentialWrites = () =>
      calls.filter((c) => c.method === "SetVendorCredential");
    expect(credentialWrites()).toHaveLength(0);

    await click(save);
    expect(form.queryByRole("alert")).toBeNull();
    expect(credentialWrites()).toHaveLength(0);

    await act(async () => readHeld.resolve());
    expect(await form.findByText("Selected: auth.json")).toBeTruthy();
    expect(form.queryByText("Reading auth.json…")).toBeNull();
    expect(form.queryByRole("alert")).toBeNull();
    expect(isDisabled(save)).toBe(false);

    await click(save);
    await waitFor(() => expect(credentialWrites()).toHaveLength(1));
    expect(screen.getByRole("dialog")).toBeTruthy();
    const inputBytes = (credentialWrites()[0]!.input as { value: Uint8Array })
      .value;
    expect(new TextDecoder().decode(inputBytes)).toBe("{}");
    await act(async () => writeHeld.resolve());
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  test.each(["replacement", "kind change", "dismissal"] as const)(
    "ignores a file read rejection after %s",
    async (transition) => {
      renderConsole(`/orgs/${ACME}/settings`);
      const open = async () => {
        await click(
          await screen.findByRole("button", {
            name: "Set the OpenAI Codex credential",
          }),
        );
        const dialog = await screen.findByRole("dialog");
        await choose(
          within(dialog).getByRole("combobox", { name: "Kind" }),
          "Codex auth.json",
        );
        return dialog;
      };
      const selectFile = async (dialog: HTMLElement, file: File) => {
        await act(async () =>
          fireEvent.change(within(dialog).getByLabelText("auth.json file"), {
            target: { files: [file] },
          }),
        );
      };
      let dialog = await open();
      const obsolete = new File(["{}"], "obsolete.json");
      let rejectRead = () => {};
      obsolete.arrayBuffer = () =>
        new Promise((_, reject) => {
          rejectRead = () =>
            reject(
              new DOMException("Synthetic read failure", "NotReadableError"),
            );
        });
      await selectFile(dialog, obsolete);

      if (transition === "kind change") {
        const kind = within(dialog).getByRole("combobox", { name: "Kind" });
        await choose(kind, "API key");
        await choose(kind, "Codex auth.json");
      }
      if (transition === "dismissal") {
        await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
        dialog = await open();
      }
      if (transition === "replacement") {
        await selectFile(dialog, new File(["{}"], "current.json"));
        expect(
          await within(dialog).findByText("Selected: current.json"),
        ).toBeTruthy();
      }
      await act(async () => rejectRead());
      if (transition === "replacement") {
        expect(within(dialog).getByText("Selected: current.json")).toBeTruthy();
      }
      expect(within(dialog).queryByRole("alert")).toBeNull();
    },
  );

  test("adds a session secret and shows only its name", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole("textbox", { name: "Name" });
    await waitFor(() => expect(document.activeElement).toBe(name));
    await type(within(dialog).getByLabelText("Value"), "super-secret");
    for (const reservedName of ["sAndcrew_X", "  Codex_home  "]) {
      await type(name, reservedName);
      await click(within(dialog).getByRole("button", { name: "Save secret" }));
      expect(
        await within(dialog).findByText(
          "This environment variable name is reserved. Choose a different name.",
        ),
      ).toBeTruthy();
      expect(
        calls.filter((call) => call.method === "SetSessionSecret"),
      ).toHaveLength(0);
    }
    await type(name, "NPM_TOKEN");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const list = screen.getByRole("list", { name: "Session secrets" });
    await waitFor(() =>
      expect(within(list).getByText("NPM_TOKEN")).toBeTruthy(),
    );
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    expect(document.body.textContent).not.toContain("super-secret");
    expect(storedText()).not.toContain("super-secret");
  });

  test("keeps a confirmed session secret addition and deletion when the list refresh fails", async () => {
    const base = createMockTransport({
      agentStepMs: 5,
      removedSessionSecret: () => "GITHUB_TOKEN",
    });
    let failList = false;
    const listTransport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets" && failList) {
          throw new ConnectError("deadline exceeded", Code.DeadlineExceeded);
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport, calls } = recording(listTransport);
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    expect(await screen.findByText("No session secrets")).toBeTruthy();
    const add = screen.getByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    let dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "NPM_TOKEN",
    );
    await type(within(dialog).getByLabelText("Value"), "inert-value");

    failList = true;
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const warning = await screen.findByText(/The last refresh failed/);
    expect(warning.textContent).toContain("deadline_exceeded");
    const list = await screen.findByRole("list", { name: "Session secrets" });
    expect(within(list).getByText("NPM_TOKEN")).toBeTruthy();
    expect(
      within(list).getByRole("button", {
        name: "Replace the value of NPM_TOKEN",
      }),
    ).toBeTruthy();
    expect(
      within(list).getByRole("button", { name: "Delete NPM_TOKEN" }),
    ).toBeTruthy();
    expect(screen.queryByText("No session secrets")).toBeNull();

    failList = false;
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(
      within(screen.getByRole("list", { name: "Session secrets" })).getByText(
        "NPM_TOKEN",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    expect(
      calls.filter((call) => call.method === "DeleteSessionSecret"),
    ).toHaveLength(0);

    await click(screen.getByRole("button", { name: "Delete NPM_TOKEN" }));
    dialog = await screen.findByRole("alertdialog");
    failList = true;
    await click(within(dialog).getByRole("button", { name: "Delete secret" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(
      (await screen.findByText(/The last refresh failed/)).textContent,
    ).toContain("deadline_exceeded");
    expect(screen.getByText("No session secrets")).toBeTruthy();
    expect(
      screen.queryByRole("button", {
        name: "Replace the value of NPM_TOKEN",
      }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Delete NPM_TOKEN" }),
    ).toBeNull();

    failList = false;
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(screen.getByText("No session secrets")).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    expect(
      calls.filter((call) => call.method === "DeleteSessionSecret"),
    ).toHaveLength(1);
  });

  test("keeps line breaks in a session secret value and counts them in the size limit", async () => {
    const base = createMockTransport();
    const submitted: { bytes: number; lines: number }[] = [];
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (
          method.name === "SetSessionSecret" &&
          typeof input === "object" &&
          input !== null &&
          "value" in input &&
          typeof input.value === "string"
        ) {
          const value = input.value;
          submitted.push({
            bytes: new TextEncoder().encode(value).byteLength,
            lines: value.split("\n").length,
          });
        }
        return base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      },
    };
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    let dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "MULTILINE_TOKEN",
    );
    const value = within(dialog).getByLabelText("Value");
    const multiline = "first-fixture-line\nsecond-fixture-line";
    await type(value, multiline);
    expect((value as HTMLTextAreaElement).value).toBe(multiline);
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(submitted).toEqual([
      {
        bytes: new TextEncoder().encode(multiline).byteLength,
        lines: 2,
      },
    ]);

    // The 32 KiB limit counts the line feed as one byte.
    await click(await screen.findByRole("button", { name: "Add secret" }));
    dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "BOUNDARY_TOKEN",
    );
    const boundary = `${"a".repeat(32766)}\n${"b"}`;
    const tooLarge = `${"a".repeat(32767)}\n${"b"}`;
    expect(new TextEncoder().encode(boundary).byteLength).toBe(32768);
    expect(new TextEncoder().encode(tooLarge).byteLength).toBe(32769);
    const boundaryValue = within(dialog).getByLabelText("Value");
    await type(boundaryValue, tooLarge);
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText("The value is larger than 32 KiB."),
    ).toBeTruthy();
    expect(submitted).toHaveLength(1);
    await type(boundaryValue, boundary);
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(submitted).toEqual([
      {
        bytes: new TextEncoder().encode(multiline).byteLength,
        lines: 2,
      },
      { bytes: 32768, lines: 2 },
    ]);
  });

  test("closes the Add secret dialog when the secret list refreshes while the vendor refresh is held", async () => {
    const base = createMockTransport();
    const vendorHeld = holdResponse();
    let holdVendor = false;
    let savedName: string | undefined;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") {
          const response = await base.unary(method, ...rest);
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets:
                savedName === undefined
                  ? []
                  : [
                      create(SessionSecretSchema, {
                        sessionSecretId: "added-secret",
                        name: savedName,
                        valueSetAt: create(TimestampSchema, { seconds: 1n }),
                      }),
                    ],
            }),
          } as never;
        }
        if (method.name === "ListVendorCredentials") {
          const response = await base.unary(method, ...rest);
          if (holdVendor) await vendorHeld.promise;
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [],
            }),
          } as never;
        }
        if (method.name === "SetSessionSecret") {
          const input = rest[3] as { name?: string };
          const response = await base.unary(method, ...rest);
          savedName = input.name;
          holdVendor = true;
          return response;
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    // Both credential lists are empty on the All settings tab.
    await screen.findByRole("button", {
      name: "Set the Claude Code credential",
    });
    expect(await screen.findByText("No session secrets")).toBeTruthy();
    const add = screen.getByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    const dialog = await screen.findByRole("dialog");
    const name = "NPM_TOKEN";
    await type(within(dialog).getByRole("textbox", { name: "Name" }), name);
    await type(within(dialog).getByLabelText("Value"), "inert-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText(name);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await act(async () => vendorHeld.resolve());
  });

  test.each([100, 99])(
    "handles Add secret with %i listed session secrets",
    async (count) => {
      const base = createMockTransport();
      const fixtureSecrets = Array.from({ length: count }, (_, index) => {
        const id = String(index + 1).padStart(3, "0");
        return create(SessionSecretSchema, {
          sessionSecretId: `synthetic-session-secret-${id}`,
          name: `SYNTHETIC_SECRET_${id}`,
          valueSetAt: create(TimestampSchema, { seconds: 1n }),
        });
      });
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name === "ListSessionSecrets") {
            return {
              ...response,
              message: create(ListSessionSecretsResponseSchema, {
                secrets: fixtureSecrets,
              }),
            } as never;
          }
          return response;
        },
      };
      const { transport: recorded, calls } = recording(transport);
      renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
      const add = await screen.findByRole("button", { name: "Add secret" });
      const list = await screen.findByRole("list", { name: "Session secrets" });
      await waitFor(() =>
        expect(within(list).getAllByRole("listitem")).toHaveLength(count),
      );

      if (count === 100) {
        expect(isDisabled(add)).toBe(true);
        expect(
          screen.getByText(
            "You have reached the limit of 100 session secrets. Delete a secret before you add another one.",
          ).textContent,
        ).toBe(
          "You have reached the limit of 100 session secrets. Delete a secret before you add another one.",
        );
        await click(add);
        expect(screen.queryByRole("dialog")).toBeNull();
      } else {
        expect(isDisabled(add)).toBe(false);
        expect(
          screen.queryByText(
            "You have reached the limit of 100 session secrets. Delete a secret before you add another one.",
          ),
        ).toBeNull();
        await click(add);
        expect(await screen.findByRole("dialog")).toBeTruthy();
      }

      expect(
        calls.filter((call) => call.method === "SetSessionSecret"),
      ).toHaveLength(0);
    },
  );

  test("rejects an Add name that a listed secret already uses and keeps Replace", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    await click(screen.getByRole("button", { name: "Add secret" }));
    let dialog = await screen.findByRole("dialog");
    const nameInput = within(dialog).getByRole<HTMLInputElement>("textbox", {
      name: "Name",
    });
    await type(nameInput, " GITHUB_TOKEN ");
    await type(within(dialog).getByLabelText("Value"), "new-value");
    const save = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Save secret",
    });
    act(() => save.focus());
    await act(async () => {
      fireEvent.keyDown(save, { key: "Enter" });
      // A native button turns Enter into a click; happy-dom does not.
      fireEvent.click(save);
    });
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(nameInput.getAttribute("aria-invalid")).toBe("true");
    await waitFor(() => expect(document.activeElement).toBe(nameInput));
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);
    // The match is exact and case-sensitive, like the service.
    await type(nameInput, "github_token");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    // Replace still replaces the listed secret.
    await click(
      await screen.findByRole("button", {
        name: "Replace the value of GITHUB_TOKEN",
      }),
    );
    dialog = await screen.findByRole("dialog");
    await type(within(dialog).getByLabelText("Value"), "replaced");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(2);
  });

  test("focuses the secret name when the service rejects a duplicate after a delay", async () => {
    const base = createMockTransport();
    const otherTab = createClient(CredentialService, base);
    let setCalls = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetSessionSecret") {
          setCalls++;
          await new Promise((resolve) => setTimeout(resolve, 230));
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    // Another tab created the name after this page read the list.
    await otherTab.setSessionSecret({
      organizationId: ACME,
      name: "NPM_TOKEN",
      value: "kept",
    });
    await click(screen.getByRole("button", { name: "Add secret" }));
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole<HTMLInputElement>("textbox", {
      name: "Name",
    });
    await type(name, "NPM_TOKEN");
    await type(within(dialog).getByLabelText("Value"), "inert-value");
    const save = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Save secret",
    });
    act(() => save.focus());
    await act(async () => {
      fireEvent.keyDown(save, { key: "Enter" });
      // A native button turns Enter into a click; happy-dom does not.
      fireEvent.click(save);
    });
    await waitFor(() => expect(setCalls).toBe(1));
    expect(save.disabled).toBe(false);
    expect(save.getAttribute("aria-disabled")).toBe("true");
    if (save.disabled) await dropFocusToBody();
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(name.getAttribute("aria-invalid")).toBe("true");
    await waitFor(() => expect(document.activeElement).toBe(name));
    await waitFor(() =>
      expect(within(list).getByText("NPM_TOKEN")).toBeTruthy(),
    );
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
  });

  test("keeps focus on the secret save button when the service rejects the save", async () => {
    const base = createMockTransport();
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetSessionSecret") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "NPM_TOKEN",
    );
    await type(within(dialog).getByLabelText("Value"), "inert-value");
    const save = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Save secret",
    });
    act(() => save.focus());
    await act(async () => {
      fireEvent.keyDown(save, { key: "Enter" });
      // A native button turns Enter into a click; happy-dom does not.
      fireEvent.click(save);
    });
    expect(save.disabled).toBe(false);
    expect(save.getAttribute("aria-disabled")).toBe("true");
    if (save.disabled) await dropFocusToBody();
    await act(async () => {
      held.reject(new ConnectError("save failed", Code.Unavailable));
    });
    const alert = await within(dialog).findByRole("alert");
    expect(alert.textContent).toContain("(unavailable)");
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(document.activeElement).toBe(save);
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
  });

  test("keeps focus on the organization credential save when the service rejects it", async () => {
    const base = createMockTransport();
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetVendorCredential") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport: recorded,
    });
    await click(
      await screen.findByRole("button", {
        name: "Replace the Claude Code credential",
      }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Organization Claude Code credential",
    });
    await type(within(dialog).getByLabelText("API key"), "inert-label");
    const save = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Save credential",
    });
    act(() => save.focus());
    await act(async () => {
      fireEvent.keyDown(save, { key: "Enter" });
      // A native button turns Enter into a click; happy-dom does not.
      fireEvent.click(save);
    });
    expect(save.disabled).toBe(false);
    expect(save.getAttribute("aria-disabled")).toBe("true");
    if (save.disabled) await dropFocusToBody();
    await act(async () => {
      held.reject(new ConnectError("save failed", Code.Unavailable));
    });
    const alert = await within(dialog).findByRole("alert");
    expect(alert.textContent).toContain("(unavailable)");
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(document.activeElement).toBe(save);
    expect(
      calls.filter((call) => call.method === "SetVendorCredential"),
    ).toHaveLength(1);
  });

  test("keeps focus on the credential deletion confirmation when the service rejects it", async () => {
    const base = createMockTransport();
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "DeleteVendorCredential") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport: recorded,
    });
    await click(
      await screen.findByRole("button", {
        name: "Delete the Claude Code credential",
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    const confirm = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Delete credential",
    });
    act(() => confirm.focus());
    await act(async () => {
      fireEvent.keyDown(confirm, { key: "Enter" });
      // A native button turns Enter into a click; happy-dom does not.
      fireEvent.click(confirm);
    });
    expect(confirm.disabled).toBe(false);
    expect(confirm.getAttribute("aria-disabled")).toBe("true");
    if (confirm.disabled) await dropFocusToBody();
    await act(async () => {
      held.reject(new ConnectError("delete failed", Code.Unavailable));
    });
    const alert = await within(dialog).findByRole("alert");
    expect(alert.textContent).toContain("(unavailable)");
    expect(screen.getByRole("alertdialog")).toBeTruthy();
    expect(document.activeElement).toBe(confirm);
    expect(confirm.disabled).toBe(false);
    expect(
      calls.filter((call) => call.method === "DeleteVendorCredential"),
    ).toHaveLength(1);
  });

  test("clears a stale duplicate-name error when a visibility refresh removes the secret", async () => {
    const base = createMockTransport();
    let pageState: "two-pages" | "empty" = "two-pages";
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") {
          const input = rest[3] as { pageToken?: string };
          const response = await base.unary(method, ...rest);
          const page =
            pageState === "empty"
              ? { secrets: [], nextPageToken: "" }
              : input.pageToken === ""
                ? {
                    secrets: [
                      create(SessionSecretSchema, {
                        sessionSecretId: "first-page",
                        name: "GITHUB_TOKEN",
                        valueSetAt: create(TimestampSchema, { seconds: 1n }),
                      }),
                    ],
                    nextPageToken: "second-page",
                  }
                : {
                    secrets: [
                      create(SessionSecretSchema, {
                        sessionSecretId: "second-page",
                        name: "OTHER_TOKEN",
                        valueSetAt: create(TimestampSchema, { seconds: 1n }),
                      }),
                    ],
                    nextPageToken: "",
                  };
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, page),
          } as never;
        }
        if (method.name === "SetSessionSecret") {
          throw new ConnectError(
            "a session secret with this name already exists",
            Code.AlreadyExists,
          );
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings?tab=secrets`, {
      transport: recorded,
    });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    expect(within(list).getByText("OTHER_TOKEN")).toBeTruthy();
    await click(screen.getByRole("button", { name: "Add secret" }));
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole("textbox", { name: "Name" });
    await type(name, "GITHUB_TOKEN");
    await type(within(dialog).getByLabelText("Value"), "inert-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);

    pageState = "empty";
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    expect(await screen.findByText("No session secrets")).toBeTruthy();
    await waitFor(() =>
      expect(
        within(dialog).queryByText(
          "This name is already in use. Use Replace on that secret to change its value.",
        ),
      ).toBeNull(),
    );

    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "SetSessionSecret"),
      ).toHaveLength(1),
    );
    expect(
      calls.find((call) => call.method === "SetSessionSecret")!.input,
    ).toEqual(
      expect.objectContaining({
        name: "GITHUB_TOKEN",
        value: "inert-value",
        writeMode: SessionSecretWriteMode.CREATE,
      }),
    );
    // The local transport rejects the addition with already_exists, and its
    // refresh still has no matching row, so the stale instruction clears again.
    await waitFor(() =>
      expect(
        within(dialog).queryByText(
          "This name is already in use. Use Replace on that secret to change its value.",
        ),
      ).toBeNull(),
    );
  });

  test("keeps a server duplicate-name error until a successful refresh confirms the name is gone", async () => {
    const base = createMockTransport();
    let mode: "initial" | "fail" | "listed" | "empty" = "initial";
    const refreshHeld = holdResponse();
    let refreshStarted = false;
    const duplicateError =
      "This name is already in use. Use Replace on that secret to change its value.";
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") {
          const response = await base.unary(method, ...rest);
          if (mode === "fail") {
            refreshStarted = true;
            await refreshHeld.promise;
            throw new ConnectError("list unavailable", Code.Unavailable);
          }
          if (mode === "listed" || mode === "empty") {
            return {
              ...response,
              message: create(ListSessionSecretsResponseSchema, {
                secrets:
                  mode === "empty"
                    ? []
                    : [
                        create(SessionSecretSchema, {
                          sessionSecretId: "second-view-secret",
                          name: "NPM_TOKEN",
                          valueSetAt: create(TimestampSchema, { seconds: 1n }),
                        }),
                      ],
                nextPageToken: "",
              }),
            } as never;
          }
          return response;
        }
        if (method.name === "SetSessionSecret") {
          throw new ConnectError(
            "a session secret with this name already exists",
            Code.AlreadyExists,
          );
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings?tab=secrets`, {
      transport: recorded,
    });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    await click(screen.getByRole("button", { name: "Add secret" }));
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "NPM_TOKEN",
    );
    await type(within(dialog).getByLabelText("Value"), "inert-value");

    mode = "fail";
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(refreshStarted).toBe(true));
    expect(await within(dialog).findByText(duplicateError)).toBeTruthy();
    await act(async () => refreshHeld.resolve());
    await settle();
    // The failed refresh leaves the cached list in place, so the server
    // conflict explanation stays visible.
    expect(within(dialog).getByText(duplicateError)).toBeTruthy();

    mode = "listed";
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(within(list).getByText("NPM_TOKEN")).toBeTruthy(),
    );
    expect(within(dialog).getByText(duplicateError)).toBeTruthy();

    mode = "empty";
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    expect(await screen.findByText("No session secrets")).toBeTruthy();
    await waitFor(() =>
      expect(within(dialog).queryByText(duplicateError)).toBeNull(),
    );
  });

  test("keeps a server duplicate-name error after a visibility refresh during the save", async () => {
    const base = createMockTransport();
    const otherTab = createClient(CredentialService, base);
    const saveHeld = holdResponse();
    let failList = false;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetSessionSecret") await saveHeld.promise;
        if (method.name === "ListSessionSecrets" && failList) {
          throw new ConnectError("list unavailable", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/settings?tab=secrets`, { transport });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    await click(screen.getByRole("button", { name: "Add secret" }));
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole("textbox", { name: "Name" });
    await type(name, "NPM_TOKEN");
    await type(within(dialog).getByLabelText("Value"), "inert-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() =>
      expect(calls.some((call) => call.method === "SetSessionSecret")).toBe(
        true,
      ),
    );

    // The refreshed list reaches the page before the other tab claims the name.
    await otherTab.setSessionSecret({
      organizationId: ACME,
      name: "OTHER_TOKEN",
      value: "other",
    });
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await within(list).findByText("OTHER_TOKEN");
    const { secret } = await otherTab.setSessionSecret({
      organizationId: ACME,
      name: "NPM_TOKEN",
      value: "kept",
    });
    failList = true;
    await act(async () => saveHeld.resolve());
    await screen.findByText(/The last refresh failed/);
    await settle();
    const duplicateError =
      "This name is already in use. Use Replace on that secret to change its value.";
    expect(within(dialog).getByText(duplicateError)).toBeTruthy();
    expect(name.getAttribute("aria-invalid")).toBe("true");

    await otherTab.deleteSessionSecret({
      organizationId: ACME,
      sessionSecretId: secret!.sessionSecretId,
    });
    failList = false;
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    await waitFor(() =>
      expect(within(dialog).queryByText(duplicateError)).toBeNull(),
    );
  });

  test("keeps a secret that another view created after the list was read", async () => {
    const mock = createMockTransport();
    const { transport, calls } = recording(mock);
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    // Another tab adds the name. This page's list stays stale.
    const otherTab = createClient(CredentialService, mock);
    const { secret: kept } = await otherTab.setSessionSecret({
      organizationId: ACME,
      name: "NPM_TOKEN",
      value: "kept",
    });
    expect(within(list).queryByText("NPM_TOKEN")).toBeNull();
    await click(screen.getByRole("button", { name: "Add secret" }));
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "NPM_TOKEN",
    );
    await type(within(dialog).getByLabelText("Value"), "new-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    const { secrets } = await otherTab.listSessionSecrets({
      organizationId: ACME,
    });
    expect(secrets.find((s) => s.name === "NPM_TOKEN")).toEqual(kept);
    // The list now shows the secret, so its Replace button is reachable.
    await waitFor(() =>
      expect(within(list).getByText("NPM_TOKEN")).toBeTruthy(),
    );
  });

  test("blocks a stale Replace dialog when the secret was removed elsewhere", async () => {
    const base = createMockTransport();
    let removed = false;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") {
          const response = await base.unary(method, ...rest);
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: removed
                ? []
                : [
                    create(SessionSecretSchema, {
                      sessionSecretId: "synthetic-session-secret",
                      name: "SYNTHETIC_TOKEN",
                      valueSetAt: create(TimestampSchema, { seconds: 1n }),
                    }),
                  ],
            }),
          } as never;
        }
        if (method.name === "SetSessionSecret") {
          throw new ConnectError(
            "intercepted session secret write",
            Code.FailedPrecondition,
          );
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("SYNTHETIC_TOKEN");
    await click(
      screen.getByRole("button", {
        name: "Replace the value of SYNTHETIC_TOKEN",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await type(within(dialog).getByLabelText("Value"), "inert-fixture-value");

    removed = true;
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    expect(await screen.findByText("No session secrets")).toBeTruthy();
    expect(screen.getByRole("dialog")).toBe(dialog);

    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText(
        "This secret is no longer in the list. Close this dialog and use Add secret to create it again.",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);
  });

  test("keeps Add unavailable until the first secret list is complete", async () => {
    const base = createMockTransport();
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await settle();
    expect(isDisabled(add)).toBe(true);
    await click(add);
    expect(screen.queryByRole("dialog")).toBeNull();
    await act(async () => held.resolve());
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    expect(isDisabled(add)).toBe(false);
    await click(add);
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "GITHUB_TOKEN",
    );
    await type(within(dialog).getByLabelText("Value"), "new-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);
  });

  test("keeps Add unavailable after a failed first secret list until a retry succeeds", async () => {
    const base = createMockTransport();
    let failing = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets" && failing) {
          throw new ConnectError("unavailable", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const retry = await screen.findByRole("button", { name: "Try again" });
    const add = screen.getByRole("button", { name: "Add secret" });
    expect(isDisabled(add)).toBe(true);
    await click(add);
    expect(screen.queryByRole("dialog")).toBeNull();
    failing = false;
    await click(retry);
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    expect(isDisabled(add)).toBe(false);
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);
  });

  test.each([
    ["Add", undefined],
    ["Replace", "Replace the value of GITHUB_TOKEN"],
  ] as const)(
    "blocks %s secret edits while a save is pending and clears the saved value",
    async (_flow, replaceLabel) => {
      const base = createMockTransport();
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "SetSessionSecret") await held.promise;
          return base.unary(method, ...rest);
        },
      };
      const { transport: recorded, calls } = recording(transport);
      renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
      const list = await screen.findByRole("list", {
        name: "Session secrets",
      });
      await within(list).findByText("GITHUB_TOKEN");
      const open = async () => {
        await click(
          replaceLabel === undefined
            ? screen.getByRole("button", { name: "Add secret" })
            : screen.getByRole("button", { name: replaceLabel }),
        );
        return screen.findByRole("dialog");
      };
      let dialog = await open();
      if (replaceLabel === undefined) {
        await type(
          within(dialog).getByRole("textbox", { name: "Name" }),
          "NPM_TOKEN",
        );
      }
      const value = within(dialog).getByLabelText("Value") as HTMLInputElement;
      await type(value, "first-value");
      await click(within(dialog).getByRole("button", { name: "Save secret" }));
      // The request is held: every field is disabled, so no newer draft is
      // accepted, and Cancel still works.
      expect(isDisabled(value)).toBe(true);
      if (replaceLabel === undefined) {
        expect(
          isDisabled(within(dialog).getByRole("textbox", { name: "Name" })),
        ).toBe(true);
      }
      expect(
        isDisabled(within(dialog).getByRole("button", { name: "Cancel" })),
      ).toBe(false);
      expect(value.value).toBe("first-value");
      await act(async () => held.resolve());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(
        calls.filter((call) => call.method === "SetSessionSecret"),
      ).toHaveLength(1);
      // The saved value is gone: the next opening starts empty and editable.
      dialog = await open();
      const reopened = within(dialog).getByLabelText(
        "Value",
      ) as HTMLInputElement;
      expect(reopened.value).toBe("");
      expect(isDisabled(reopened)).toBe(false);
    },
  );

  test("keeps the draft and enables the fields again when a secret save fails", async () => {
    const base = createMockTransport();
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetSessionSecret") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "NPM_TOKEN",
    );
    const value = within(dialog).getByLabelText("Value") as HTMLInputElement;
    await type(value, "kept-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(isDisabled(value)).toBe(true);
    await act(async () => held.reject(new Error("unavailable")));
    await waitFor(() => expect(isDisabled(value)).toBe(false));
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(value.value).toBe("kept-value");
  });

  test("tells a browser without Web Push support", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    expect(
      await screen.findByText("This browser does not support notifications."),
    ).toBeTruthy();
  });

  test("saves the organization settings with a field mask", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const windows = await screen.findByRole("checkbox", {
      name: "Windows 4 vCPU",
    });
    expect(
      windows.getAttribute("aria-disabled") ??
        String((windows as HTMLButtonElement).disabled),
    ).toMatch(/true/);
    expect(
      screen.getByText(/SandCrew does not support this guest OS yet/),
    ).toBeTruthy();
    // SandRun gives every DEV_SESSION profile outbound networking, so the
    // Windows fixture states only its guest OS restriction.
    expect(screen.queryByText(/network mode is not outbound/i)).toBeNull();
    expect(
      screen.getByRole("checkbox", {
        name: `Missing profile ${MOCK_IDS.deletedProfile}`,
      }),
    ).toBeTruthy();
    await click(
      screen.getByRole("checkbox", {
        name: `Missing profile ${MOCK_IDS.deletedProfile}`,
      }),
    );
    await choose(
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      "Unlimited",
    );
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as {
      updateMask: { paths: string[] };
      settings: { allowedRunnerProfileIds: string[] };
    };
    expect(update.updateMask.paths).toEqual([
      "allowed_runner_profile_ids",
      "paused_session_retention",
    ]);
    expect(update.settings.allowedRunnerProfileIds).toEqual([
      MOCK_IDS.linuxProfile,
      MOCK_IDS.macosProfile,
    ]);
    expect(await screen.findByText("Settings saved")).toBeTruthy();
    await waitFor(() =>
      expect(
        screen.queryByRole("checkbox", {
          name: `Missing profile ${MOCK_IDS.deletedProfile}`,
        }),
      ).toBeNull(),
    );
  });

  test("keeps the draft and explains a save that the reply and refresh do not confirm", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let emptyReply = true;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "UpdateOrganizationSettings" && emptyReply) {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(UpdateOrganizationSettingsResponseSchema, {}),
          } as never;
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient: testQueryClient(),
    });
    const delay = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });
    const message =
      "The save was not confirmed. Your changes are still in the form. Save settings to retry.";
    expect(delay.value).toBe("10");
    await type(delay, "16");
    await act(async () => fireEvent.blur(delay));
    await click(save);

    const notice = await screen.findByText(message);
    expect(notice.closest('[role="alert"]')).toBeTruthy();
    expect(delay.value).toBe("16");
    expect(delay.disabled).toBe(false);
    expect(save.disabled).toBe(false);
    expect(screen.queryByText("Settings saved")).toBeNull();
    expect(
      calls.filter((call) => call.method === "UpdateOrganizationSettings"),
    ).toHaveLength(1);
    expect(
      calls.filter((call) => call.method === "GetOrganizationSettings"),
    ).toHaveLength(2);

    emptyReply = false;
    await click(save);
    expect(await screen.findByText("Settings saved")).toBeTruthy();
    await waitFor(() => expect(save.disabled).toBe(true));
    expect(delay.value).toBe("16");
    expect(screen.queryByText(message)).toBeNull();
    expect(
      calls.filter((call) => call.method === "UpdateOrganizationSettings"),
    ).toHaveLength(2);

    cleanup();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient: testQueryClient(),
    });
    expect(
      await screen.findByRole<HTMLInputElement>("textbox", {
        name: "Pause delay in minutes",
      }),
    ).toHaveProperty("value", "16");
  });

  test("accepts a save that the follow-up refresh confirms when the reply has no settings", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (
          method.name === "UpdateOrganizationSettings" &&
          isMessage(response.message, UpdateOrganizationSettingsResponseSchema)
        ) {
          response.message.settings = undefined;
        }
        return response;
      },
    };
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const delay = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });
    await type(delay, "16");
    await act(async () => fireEvent.blur(delay));
    await click(save);
    expect(await screen.findByText("Settings saved")).toBeTruthy();
    await waitFor(() => expect(save.disabled).toBe(true));
    expect(delay.value).toBe("16");
    expect(screen.queryByText(/The save was not confirmed/)).toBeNull();
  });

  test("restores a cleared missing runner profile before saving", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const name = `Missing profile ${MOCK_IDS.deletedProfile}`;
    const missing = await screen.findByRole("checkbox", { name });
    expect(missing.getAttribute("aria-checked")).toBe("true");
    await choose(
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      "Unlimited",
    );
    await click(missing);
    const cleared = screen.getByRole("checkbox", { name });
    expect(cleared.getAttribute("aria-checked")).toBe("false");
    expect(
      cleared.getAttribute("aria-disabled") ??
        String((cleared as HTMLButtonElement).disabled),
    ).toBe("false");
    await click(cleared);
    expect(
      screen.getByRole("checkbox", { name }).getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      screen.getByRole("combobox", { name: "Paused-session retention" })
        .textContent,
    ).toContain("Unlimited");
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as { updateMask: { paths: string[] } };
    expect(update.updateMask.paths).toEqual(["paused_session_retention"]);
  });

  test("restores a cleared ineligible runner profile before saving", async () => {
    const { transport, calls } = recording(
      createMockTransport({
        agentStepMs: 5,
        adminAllowedRunnerProfile: () => MOCK_IDS.windowsProfile,
      }),
    );
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const windows = await screen.findByRole("checkbox", {
      name: "Windows 4 vCPU",
    });
    expect(windows.getAttribute("aria-checked")).toBe("true");
    await choose(
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      "Unlimited",
    );
    await click(windows);
    const cleared = screen.getByRole("checkbox", {
      name: "Windows 4 vCPU",
    });
    expect(cleared.getAttribute("aria-checked")).toBe("false");
    expect(
      cleared.getAttribute("aria-disabled") ??
        String((cleared as HTMLButtonElement).disabled),
    ).toBe("false");
    await click(cleared);
    expect(
      screen
        .getByRole("checkbox", { name: "Windows 4 vCPU" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      screen.getByRole("combobox", { name: "Paused-session retention" })
        .textContent,
    ).toContain("Unlimited");
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as { updateMask: { paths: string[] } };
    expect(update.updateMask.paths).toEqual(["paused_session_retention"]);
  });

  test("keeps a profile that another admin allowed while the list has unsaved edits", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const otherAdmin = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    const queryClient = testQueryClient();
    const allow = (ids: string[]) =>
      otherAdmin.updateOrganizationSettings({
        organizationId: ACME,
        settings: { allowedRunnerProfileIds: ids },
        updateMask: { paths: ["allowed_runner_profile_ids"] },
      });
    await allow([MOCK_IDS.deletedProfile]);
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    await click(await screen.findByRole("checkbox", { name: "Linux 4 vCPU" }));
    await allow([MOCK_IDS.deletedProfile, MOCK_IDS.macosProfile]);
    await act(async () => invalidateServices(queryClient, OrganizationService));
    await waitFor(() =>
      expect(
        calls.filter((c) => c.method === "GetOrganizationSettings").length,
      ).toBeGreaterThan(1),
    );
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as {
      updateMask: { paths: string[] };
      settings: { allowedRunnerProfileIds: string[] };
    };
    expect(update.updateMask.paths).toEqual(["allowed_runner_profile_ids"]);
    expect(update.settings.allowedRunnerProfileIds).toEqual([
      MOCK_IDS.deletedProfile,
      MOCK_IDS.macosProfile,
      MOCK_IDS.linuxProfile,
    ]);
  });

  test("keeps a local profile addition and applies another admin's removal on reconnect", async () => {
    const base = createMockTransport();
    const otherAdmin = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    await otherAdmin.updateOrganizationSettings({
      organizationId: ACME,
      settings: { allowedRunnerProfileIds: [MOCK_IDS.linuxProfile] },
      updateMask: { paths: ["allowed_runner_profile_ids"] },
    });
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient: testQueryClient(),
    });

    const linux = await screen.findByRole("checkbox", { name: "Linux 4 vCPU" });
    const macos = screen.getByRole("checkbox", { name: "macOS 4 vCPU" });
    const delay = screen.getByRole("textbox", {
      name: "Pause delay in minutes",
    });
    expect(linux.getAttribute("aria-checked")).toBe("true");
    expect(macos.getAttribute("aria-checked")).toBe("false");
    expect(delay).toHaveProperty("value", "10");
    await click(macos);

    try {
      await act(async () => onlineManager.setOnline(false));
      await otherAdmin.updateOrganizationSettings({
        organizationId: ACME,
        settings: {
          allowedRunnerProfileIds: [],
          pauseDelay: { seconds: 2400n },
        },
        updateMask: { paths: ["allowed_runner_profile_ids", "pause_delay"] },
      });
    } finally {
      await act(async () => onlineManager.setOnline(true));
    }

    await waitFor(() => expect(delay).toHaveProperty("value", "40"));
    expect(linux.getAttribute("aria-checked")).toBe("false");
    expect(macos.getAttribute("aria-checked")).toBe("true");
    await click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Settings saved")).toBeTruthy();
    const updates = calls.filter(
      (c) => c.method === "UpdateOrganizationSettings",
    );
    expect(updates.map((c) => c.input)).toMatchObject([
      {
        settings: { allowedRunnerProfileIds: [MOCK_IDS.macosProfile] },
        updateMask: { paths: ["allowed_runner_profile_ids"] },
      },
    ]);
  });

  test("blocks saving a changed allowed list that keeps a profile that is no longer selectable", async () => {
    const extraId = "0194c100-0000-7000-8000-000000000006";
    const base = createMockTransport({
      agentStepMs: 5,
      adminAllowedRunnerProfile: () => MOCK_IDS.shortProfile,
    });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          response.message.profiles.push(
            create(RunnerProfileSchema, {
              runnerProfileId: extraId,
              name: "Linux 8 vCPU",
              guestOs: GuestOs.LINUX,
              vcpuCount: 8,
              memoryMib: 16_384n,
              diskGib: 128n,
              selectable: true,
            }),
          );
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const short = await screen.findByRole("checkbox", {
      name: "Short-lived Linux",
    });
    expect(short.getAttribute("aria-checked")).toBe("true");
    const message =
      /Clear the checkbox to remove this profile before saving changes to the allowed list\./;
    expect(screen.queryByText(message)).toBeNull();
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });

    // A change to another field does not send the allowed list.
    const delay = screen.getByRole("textbox", {
      name: "Pause delay in minutes",
    });
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    expect(save.disabled).toBe(false);
    await click(save);
    expect(
      calls.find((call) => call.method === "UpdateOrganizationSettings")?.input,
    ).toMatchObject({
      settings: { pauseDelay: { seconds: 1200n } },
      updateMask: { paths: ["pause_delay"] },
    });
    await waitFor(() => expect(save.disabled).toBe(true));

    const extra = await screen.findByRole("checkbox", {
      name: "Linux 8 vCPU",
    });
    await click(extra);
    expect(save.disabled).toBe(true);
    expect(screen.getByText(message)).toBeTruthy();
    // Submitting the form directly does not send the rejected list.
    await act(async () => fireEvent.submit(save.closest("form")!));
    expect(
      calls.filter((call) => call.method === "UpdateOrganizationSettings"),
    ).toHaveLength(1);

    await click(screen.getByRole("checkbox", { name: "Short-lived Linux" }));
    expect(
      screen
        .getByRole("checkbox", { name: "Short-lived Linux" })
        .getAttribute("aria-checked"),
    ).toBe("false");
    expect(screen.queryByText(message)).toBeNull();
    expect(save.disabled).toBe(false);
    await click(save);
    const updates = calls.filter(
      (call) => call.method === "UpdateOrganizationSettings",
    );
    expect(updates).toHaveLength(2);
    expect(updates[1]?.input).toMatchObject({
      settings: {
        allowedRunnerProfileIds: [
          MOCK_IDS.linuxProfile,
          MOCK_IDS.macosProfile,
          MOCK_IDS.deletedProfile,
          extraId,
        ],
      },
      updateMask: { paths: ["allowed_runner_profile_ids"] },
    });
  });

  test.each([
    ["1", 60n],
    ["1440", 86400n],
  ])(
    "sends the pause delay boundary %s as seconds",
    async (minutes, seconds) => {
      const { transport, calls } = recording(
        createMockTransport({ agentStepMs: 5 }),
      );
      renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
      const delay = await screen.findByRole("textbox", {
        name: "Pause delay in minutes",
      });
      await type(delay, minutes);
      await act(async () => fireEvent.blur(delay));
      await click(screen.getByRole("button", { name: "Save settings" }));

      expect(
        calls.find((call) => call.method === "UpdateOrganizationSettings")
          ?.input,
      ).toMatchObject({
        settings: { pauseDelay: { seconds } },
        updateMask: { paths: ["pause_delay"] },
      });
    },
  );

  test.each([
    [
      "Pause delay in minutes",
      "1.5",
      "Enter a whole number of minutes from 1 to 1,440.",
      "7",
      "pause_delay",
      { pauseDelay: { seconds: 420n } },
    ],
    [
      "Pause delay in minutes",
      "1,2,3",
      "Enter a whole number of minutes from 1 to 1,440.",
      "7",
      "pause_delay",
      { pauseDelay: { seconds: 420n } },
    ],
    [
      "Pause delay in minutes",
      "12,5",
      "Enter a whole number of minutes from 1 to 1,440.",
      "7",
      "pause_delay",
      { pauseDelay: { seconds: 420n } },
    ],
    [
      "Retention in days",
      "366",
      "Enter a whole number of days from 1 to 365.",
      "17",
      "paused_session_retention",
      {
        pausedSessionRetention: {
          retention: { case: "duration", value: { seconds: 1_468_800n } },
        },
      },
    ],
  ] as const)(
    "rejects an invalid draft %s: %s and saves the corrected value",
    async (name, invalid, error, valid, path, settings) => {
      const { transport, calls } = recording(createMockTransport());
      renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
      const field = await screen.findByRole<HTMLInputElement>("textbox", {
        name,
      });
      const save = screen.getByRole<HTMLButtonElement>("button", {
        name: "Save settings",
      });
      const updates = () =>
        calls.filter((call) => call.method === "UpdateOrganizationSettings");

      await act(async () => field.focus());
      await type(field, invalid);
      await act(async () => field.blur());
      expect(field.value).toBe(invalid);
      expect(await screen.findByText(error)).toBeTruthy();
      await click(save);
      expect(updates()).toHaveLength(0);

      await type(field, valid);
      await act(async () => fireEvent.blur(field));
      expect(screen.queryByText(error)).toBeNull();
      await click(save);
      expect(updates()).toHaveLength(1);
      expect(updates()[0]?.input).toMatchObject({
        settings,
        updateMask: { paths: [path] },
      });
      await waitFor(() => expect(save.disabled).toBe(true));
    },
  );

  test("restores the saved retention days after an invalid draft and a switch to unlimited", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "UpdateOrganizationSettings") {
          throw new ConnectError("save failed", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const days = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Retention in days",
    });
    const retention = screen.getByRole("combobox", {
      name: "Paused-session retention",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });
    const error = "Enter a whole number of days from 1 to 365.";

    await act(async () => days.focus());
    await type(days, "1,2");
    await act(async () => days.blur());
    expect(days.value).toBe("1,2");
    expect(await screen.findByText(error)).toBeTruthy();

    await choose(retention, "Unlimited");
    await choose(retention, "A number of days");
    const restored = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Retention in days",
    });
    expect(restored.value).toBe("30");
    expect(screen.queryByText(error)).toBeNull();
    expect(save.disabled).toBe(true);
    await click(save);
    expect(
      calls.filter((call) => call.method === "UpdateOrganizationSettings"),
    ).toHaveLength(0);
  });

  test("keeps a service-loaded fractional delay when saving another field", async () => {
    const base = createMockTransport();
    const service = createClient(OrganizationService, base);
    await service.updateOrganizationSettings({
      organizationId: ACME,
      settings: { pauseDelay: { seconds: 90n } },
      updateMask: { paths: ["pause_delay"] },
    });
    const { transport, calls } = recording(base);
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const delay = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });
    await act(async () => {
      delay.focus();
      delay.blur();
    });
    expect(delay.value).toBe("1.5");
    expect(save.disabled).toBe(true);

    const days = await screen.findByRole("textbox", {
      name: "Retention in days",
    });
    await type(days, "17");
    await click(save);
    const update = calls.find(
      (call) => call.method === "UpdateOrganizationSettings",
    );
    expect(update?.input).toMatchObject({
      updateMask: { paths: ["paused_session_retention"] },
    });
    const { settings } = await service.getOrganizationSettings({
      organizationId: ACME,
    });
    expect(settings?.pauseDelay?.seconds).toBe(90n);
    await waitFor(() => expect(days).toHaveProperty("disabled", false));
    expect(delay.value).toBe("1.5");

    // Retyping the same fraction is an edit, even if the numeric value matches.
    await act(async () => delay.focus());
    await type(delay, "1.5");
    await act(async () => delay.blur());
    expect(
      screen.getByText("Enter a whole number of minutes from 1 to 1,440."),
    ).toBeTruthy();
    // A step out of the fraction clears the error and can be saved.
    await click(screen.getByRole("button", { name: "Increase pause delay" }));
    expect(
      screen.queryByText("Enter a whole number of minutes from 1 to 1,440."),
    ).toBeNull();
    expect(Number.isInteger(Number(delay.value))).toBe(true);
  });

  test("names each organization duration stepper button with its duration", async () => {
    const { transport } = recording(createMockTransport({ agentStepMs: 5 }));
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    const days = await screen.findByRole("textbox", {
      name: "Retention in days",
    });
    const stepper = (field: HTMLElement) =>
      within(field.closest(".dui-number-input-group")!);
    expect(
      stepper(delay).getByRole("button", { name: "Decrease pause delay" }),
    ).toBeTruthy();
    expect(
      stepper(delay).getByRole("button", { name: "Increase pause delay" }),
    ).toBeTruthy();
    expect(
      stepper(days).getByRole("button", { name: "Decrease retention days" }),
    ).toBeTruthy();
    expect(
      stepper(days).getByRole("button", { name: "Increase retention days" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Decrease" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Increase" })).toBeNull();
  });

  test.each([
    [
      "Pause delay in minutes",
      "Enter a whole number of minutes from 1 to 1,440.",
      "pause_delay",
      { pauseDelay: { seconds: 120n } },
      "Increase pause delay",
    ],
    [
      "Retention in days",
      "Enter a whole number of days from 1 to 365.",
      "paused_session_retention",
      {
        pausedSessionRetention: {
          retention: { case: "duration", value: { seconds: 172_800n } },
        },
      },
      "Increase retention days",
    ],
  ] as const)(
    "accepts the whole duration %s after a step out of a fractional draft",
    async (name, error, path, settings, increase) => {
      for (const control of ["ArrowUp", "Increase"] as const) {
        const { transport, calls } = recording(
          createMockTransport({ agentStepMs: 5 }),
        );
        renderConsole(`/orgs/${ACME}/settings/organization`, {
          transport,
        });
        const field = await screen.findByRole<HTMLInputElement>("textbox", {
          name,
        });
        const save = screen.getByRole<HTMLButtonElement>("button", {
          name: "Save settings",
        });
        const updates = () =>
          calls.filter((call) => call.method === "UpdateOrganizationSettings");

        await act(async () => field.focus());
        await type(field, "1.2");
        await act(async () => field.blur());
        expect(await screen.findByText(error)).toBeTruthy();
        expect(save.disabled).toBe(false);

        await act(async () => field.focus());
        if (control === "ArrowUp") {
          await act(async () => fireEvent.keyDown(field, { key: "ArrowUp" }));
        } else {
          await click(
            within(field.closest(".dui-number-input-group")!).getByRole(
              "button",
              { name: increase },
            ),
          );
        }
        expect(field.value).toBe("2");
        expect(screen.queryByText(error)).toBeNull();

        await act(async () => field.blur());
        expect(screen.queryByText(error)).toBeNull();
        await click(save);
        expect(updates()).toHaveLength(1);
        expect(updates()[0]?.input).toMatchObject({
          settings,
          updateMask: { paths: [path] },
        });
        cleanup();
      }
    },
  );

  test("keeps uncommitted retention text when the saved value refreshes", async () => {
    const base = createMockTransport();
    const service = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const days = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Retention in days",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });
    const error = "Enter a whole number of days from 1 to 365.";
    await act(async () => days.focus());
    await type(days, "366");
    await act(async () => days.blur());

    await service.updateOrganizationSettings({
      organizationId: ACME,
      settings: {
        pausedSessionRetention: {
          retention: { case: "duration", value: { seconds: 40n * 86_400n } },
        },
      },
      updateMask: { paths: ["paused_session_retention"] },
    });
    await act(async () => invalidateServices(queryClient, OrganizationService));
    expect(days.value).toBe("366");
    expect(screen.getByText(error)).toBeTruthy();

    await type(days, "40");
    expect(screen.queryByText(error)).toBeNull();
    expect(save.disabled).toBe(true);
    expect(
      calls.some((call) => call.method === "UpdateOrganizationSettings"),
    ).toBe(false);
  });

  test("merges settings from another admin without losing the draft", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const otherAdmin = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole("button", { name: "Save settings" });
    const refresh = async () => {
      await act(async () =>
        invalidateServices(queryClient, OrganizationService),
      );
    };
    const changeDelay = (minutes: number) =>
      otherAdmin.updateOrganizationSettings({
        organizationId: ACME,
        settings: { pauseDelay: { seconds: BigInt(minutes * 60) } },
        updateMask: { paths: ["pause_delay"] },
      });

    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    await otherAdmin.updateOrganizationSettings({
      organizationId: ACME,
      settings: {
        pausedSessionRetention: {
          retention: { case: "unlimited", value: true },
        },
      },
      updateMask: { paths: ["paused_session_retention"] },
    });
    await refresh();
    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Paused-session retention" })
          .textContent,
      ).toContain("Unlimited"),
    );
    expect(delay).toHaveProperty("value", "20");
    expect(save).toHaveProperty("disabled", false);
    await click(save);
    expect(
      calls.find((call) => call.method === "UpdateOrganizationSettings")?.input,
    ).toMatchObject({
      updateMask: { paths: ["pause_delay"] },
    });
    const { settings } = await otherAdmin.getOrganizationSettings({
      organizationId: ACME,
    });
    expect(settings).toMatchObject({
      pauseDelay: { seconds: 1200n },
      pausedSessionRetention: { retention: { case: "unlimited", value: true } },
    });

    await type(delay, "40");
    await act(async () => fireEvent.blur(delay));
    await changeDelay(25);
    await refresh();
    expect(delay).toHaveProperty("value", "40");
    expect(save).toHaveProperty("disabled", false);
    await changeDelay(40);
    await refresh();
    await waitFor(() => expect(save).toHaveProperty("disabled", true));
    await changeDelay(50);
    await refresh();
    await waitFor(() => expect(delay).toHaveProperty("value", "50"));
    expect(save).toHaveProperty("disabled", true);

    await type(delay, "60");
    await act(async () => fireEvent.blur(delay));
    await act(async () => {
      window.history.pushState(
        null,
        "",
        `/orgs/${MOCK_IDS.globex}/settings/organization`,
      );
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() =>
      expect(
        screen.getByRole("textbox", { name: "Pause delay in minutes" }),
      ).toHaveProperty("value", "10"),
    );
    expect(
      screen.getByRole("button", { name: "Save settings" }),
    ).toHaveProperty("disabled", true);
  });

  test("keeps a failed save editable and adopts a successful retry before refetch", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let failSave = true;
    let failRead = false;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "UpdateOrganizationSettings") {
          if (failSave) throw new ConnectError("save failed", Code.Unavailable);
          failRead = true;
        }
        if (method.name === "GetOrganizationSettings" && failRead) {
          throw new ConnectError("read failed", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole("button", { name: "Save settings" });
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    await click(save);
    expect(
      await screen.findByText(/SandCrew is not available right now/),
    ).toBeTruthy();
    expect(delay).toHaveProperty("value", "20");
    expect(save).toHaveProperty("disabled", false);
    failSave = false;
    await click(save);
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(delay).toHaveProperty("value", "20");
    expect(delay).toHaveProperty("disabled", false);
    expect(save).toHaveProperty("disabled", true);
    await type(delay, "10");
    await act(async () => fireEvent.blur(delay));
    expect(save).toHaveProperty("disabled", false);
  });

  test("compares edits with the latest save, even within one second", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const saveSecond = 1_700_000_000n;
    let completedSaves = 0;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        const message = response.message;
        const isSave = isMessage(
          message,
          UpdateOrganizationSettingsResponseSchema,
        );
        if (isSave) completedSaves++;
        if (
          (isSave ||
            isMessage(message, GetOrganizationSettingsResponseSchema)) &&
          message.settings
        ) {
          message.settings = {
            ...message.settings,
            updateTime: create(TimestampSchema, {
              // Start in the preceding second so the first save advances the baseline.
              seconds: completedSaves === 0 ? saveSecond - 1n : saveSecond,
              nanos: completedSaves,
            }),
          };
        }
        return response;
      },
    });
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const settingsKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganizationSettings,
      input: { organizationId: ACME },
      transport,
      cardinality: "finite",
    });
    const saves = () =>
      calls.filter((c) => c.method === "UpdateOrganizationSettings");
    const delayField = () =>
      screen.getByRole("textbox", { name: "Pause delay in minutes" });
    const saveButton = () =>
      screen.getByRole("button", { name: "Save settings" });
    const setDelay = async (minutes: string) => {
      const delay = await screen.findByRole("textbox", {
        name: "Pause delay in minutes",
      });
      await type(delay, minutes);
      await act(async () => fireEvent.blur(delay));
    };
    const save = async (count: number) => {
      expect(saveButton()).toHaveProperty("disabled", false);
      await click(saveButton());
      expect(saves()).toHaveLength(count);
      await waitFor(() => {
        const response =
          queryClient.getQueryData<GetOrganizationSettingsResponse>(
            settingsKey,
          );
        expect(response?.settings?.updateTime).toMatchObject({
          seconds: saveSecond,
          nanos: count,
        });
        expect(delayField()).toHaveProperty("disabled", false);
      });
    };
    await setDelay("20");
    await save(1);
    await setDelay("40");
    await save(2);
    // The server holds 40 minutes, so 20 minutes is a change again.
    await setDelay("20");
    await save(3);
    expect(saves()[2]!.input).toMatchObject({
      settings: { pauseDelay: { seconds: 1200n } },
      updateMask: { paths: ["pause_delay"] },
    });
    expect(saveButton()).toHaveProperty("disabled", true);
  });

  test("locks settings during a save and keeps a newer read than the save response", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const otherAdmin = createClient(OrganizationService, base);
    let saveAccepted = false;
    let failRead = false;
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "GetOrganizationSettings" && failRead) {
          throw new ConnectError("read failed", Code.Unavailable);
        }
        const response = await base.unary(method, ...rest);
        if (method.name === "UpdateOrganizationSettings") {
          saveAccepted = true;
          await held;
        }
        return response;
      },
    };
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    await click(screen.getByRole("button", { name: "Save settings" }));
    const controls = () => [
      screen.getByRole("textbox", { name: "Pause delay in minutes" }),
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      ...screen.getAllByRole("checkbox"),
    ];
    await waitFor(() => expect(saveAccepted).toBe(true));
    await otherAdmin.updateOrganizationSettings({
      organizationId: ACME,
      settings: {
        pausedSessionRetention: {
          retention: { case: "unlimited", value: true },
        },
      },
      updateMask: { paths: ["paused_session_retention"] },
    });
    await act(async () => invalidateServices(queryClient, OrganizationService));
    const retention = screen.getByRole("combobox", {
      name: "Paused-session retention",
    });
    await waitFor(() => expect(retention.textContent).toContain("Unlimited"));
    for (const control of controls()) {
      expect(
        control.matches(":disabled, [aria-disabled='true'], [data-disabled]"),
      ).toBe(true);
    }
    failRead = true;
    await act(async () => release());
    await waitFor(() =>
      expect(
        (
          screen.getByRole("textbox", {
            name: "Pause delay in minutes",
          }) as HTMLInputElement
        ).disabled,
      ).toBe(false),
    );
    expect(retention.textContent).toContain("Unlimited");
    expect(delay).toHaveProperty("value", "20");
    expect(
      screen.getByRole("button", { name: "Save settings" }),
    ).toHaveProperty("disabled", true);
  });

  test("retries a settings reply without settings", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let omit = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (
          omit &&
          isMessage(response.message, GetOrganizationSettingsResponseSchema)
        ) {
          response.message.settings = undefined;
        }
        return response;
      },
    };
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByText(/\(internal\)/)).toBeTruthy();
    expect(
      screen.queryByRole("textbox", { name: "Pause delay in minutes" }),
    ).toBeNull();

    omit = false;
    await click(retry);
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    expect(delay).toHaveProperty("value", "10");

    // A later reply without settings keeps the form and the unsaved edit.
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    omit = true;
    await act(async () => invalidateServices(queryClient, OrganizationService));
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(delay).toHaveProperty("value", "20");
  });

  test("requires a pause delay", async () => {
    renderConsole(`/orgs/${ACME}/settings/organization`);
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    await type(delay, "");
    await act(async () => fireEvent.blur(delay));
    await click(screen.getByRole("button", { name: "Save settings" }));
    const message = "Enter a whole number of minutes from 1 to 1,440.";
    await waitFor(() => {
      expect(
        document.querySelector('[data-ui-sdk-announcer=""]')?.textContent,
      ).toBe(message);
    });
    expect(await screen.findByText(message)).toBeTruthy();
  });
});

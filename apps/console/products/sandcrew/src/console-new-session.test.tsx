// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import {
  ConfigOptionCategory,
  ConfigOptionSchema,
  ConfigOptionValueSchema,
  SessionModeSchema,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
  GuestOs,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  CredentialService,
  ListSessionSecretsResponseSchema,
  ListVendorCredentialsResponseSchema,
  VendorCredentialSchema,
} from "@delino/sandcrew-protos/v1/credential_pb";
import {
  ListRunnerProfilesResponseSchema,
  OrganizationService,
  RunnerProfileSchema,
} from "@delino/sandcrew-protos/v1/organization_pb";
import {
  GetAgentOptionsResponseSchema,
  SessionSchema,
  SessionService,
} from "@delino/sandcrew-protos/v1/session_pb";
import { create, isMessage } from "@bufbuild/protobuf";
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
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient, invalidateServices } from "./api.ts";
import { QUERY_STALE_TIME_MS } from "../../../src/shared/query-client.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import {
  createMockTransport,
  MOCK_IDS,
  SESSION_LIMIT_MESSAGE,
} from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  INCOMPLETE_REPLY_MESSAGE,
  auth,
  choose,
  click,
  config,
  holdResponse,
  recording,
  renderConsole,
  renderMountedPages,
  settle,
  storedText,
  testQueryClient,
  type,
  withReplySession,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("new-session form", () => {
  test("stays on another page when a session starts after the user left", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held;
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Clone the repository",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    await click(screen.getByRole("link", { name: "Settings" }));
    const settingsPath = window.location.pathname;
    expect(settingsPath).toBe(`/orgs/${ACME}/settings`);
    await act(async () => release());
    await waitFor(() =>
      expect(calls.some((c) => c.method === "CreateSession")).toBe(true),
    );
    await settle();
    expect(window.location.pathname).toBe(settingsPath);
  });

  test.each([
    {
      reply: "opens the returned session",
      sessionId: "0194c200-1111-7000-8000-000000000099",
    },
    { reply: "shows the incomplete-reply notice", sessionId: undefined },
  ])(
    "shows the creation result before a held agent options refresh settles and $reply",
    async ({ sessionId }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      let holdOptions = false;
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name === "GetAgentOptions" && holdOptions) {
            await held.promise;
          }
          const response = await base.unary(method, ...rest);
          if (method.name !== "CreateSession") return response;
          const message = response.message as {
            session?: { sessionId?: string };
          };
          return {
            ...response,
            message: {
              ...message,
              session:
                sessionId === undefined
                  ? undefined
                  : { ...message.session, sessionId },
            },
          } as never;
        },
      });
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
      await type(
        await screen.findByRole("textbox", { name: "First message" }),
        "Build",
      );
      await screen.findByRole("combobox", { name: "Model" });
      holdOptions = true;
      const start = screen.getByRole<HTMLButtonElement>("button", {
        name: "Start session",
      });
      await click(start);
      await waitFor(() =>
        expect(
          calls.filter((call) => call.method === "CreateSession"),
        ).toHaveLength(1),
      );

      if (sessionId === undefined) {
        expect(await screen.findByText(INCOMPLETE_REPLY_MESSAGE)).toBeTruthy();
        expect(start.disabled).toBe(false);
      } else {
        await waitFor(() =>
          expect(window.location.pathname).toBe(
            `/orgs/${ACME}/sessions/${sessionId}`,
          ),
        );
      }

      await act(async () => held.resolve());
      await settle();
    },
  );

  test("names credential and secret read failures and recovers each read with its own retry", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const failures = new Set(["ListVendorCredentials", "ListSessionSecrets"]);
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (failures.delete(method.name)) {
          throw new ConnectError("unavailable", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await screen.findByRole("textbox", { name: "First message" });
    expect(
      await screen.findByText(/Could not load vendor credentials/),
    ).toBeTruthy();
    expect(
      await screen.findByText(/Could not load session secrets/),
    ).toBeTruthy();
    const start = screen.getByRole("button", {
      name: "Start session",
    }) as HTMLButtonElement;
    expect(start.disabled).toBe(true);

    await click(
      screen.getByRole("button", {
        name: "Try loading vendor credentials again",
      }),
    );
    await waitFor(() =>
      expect(
        screen.queryByText(/Could not load vendor credentials/),
      ).toBeNull(),
    );
    expect(screen.getByText(/Could not load session secrets/)).toBeTruthy();

    await click(
      screen.getByRole("button", {
        name: "Try loading session secrets again",
      }),
    );
    await waitFor(() =>
      expect(screen.queryByText(/Could not load session secrets/)).toBeNull(),
    );
    await type(
      screen.getByRole("textbox", { name: "First message" }),
      "Clone the repository",
    );
    expect(start.disabled).toBe(false);
  });

  test("retries the current vendor and clears the error for an empty reply", async () => {
    let failOptions = true;
    const { transport, calls } = recording(
      createMockTransport({ failAgentOptions: () => failOptions }),
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await screen.findByText(/Could not load agent options/);

    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    const retry = await screen.findByRole("button", { name: "Try again" });
    failOptions = false;
    await click(retry);

    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull(),
    );
    expect(
      calls
        .filter((call) => call.method === "GetAgentOptions")
        .map((call) => call.input),
    ).toEqual([
      expect.objectContaining({ vendor: AgentVendor.CLAUDE_CODE }),
      expect.objectContaining({ vendor: AgentVendor.OPENAI_CODEX }),
      expect.objectContaining({ vendor: AgentVendor.OPENAI_CODEX }),
    ]);
    expect(
      screen.queryByRole("status", { name: "Loading agent options" }),
    ).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Model" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Mode" })).toBeNull();
  });

  test.each([
    {
      scenario: "mode",
      removed: "mode",
      mode: "Agent default",
      model: "Opus",
      modeId: "",
      modelId: "opus",
    },
    {
      scenario: "model value",
      removed: "model value",
      mode: "Plan",
      model: "Agent default model",
      modeId: "plan",
      modelId: "",
    },
    {
      scenario: "model option",
      removed: "model option",
      mode: "Plan",
      model: null,
      modeId: "plan",
      modelId: "",
    },
    {
      scenario: "all options",
      removed: "all options",
      mode: null,
      model: null,
      modeId: "",
      modelId: "",
    },
    {
      scenario: "all options and then brings them back",
      removed: "all options",
      mode: null,
      model: null,
      modeId: "",
      modelId: "",
      restore: true,
    },
  ])(
    "reconciles agent choices when a refresh removes $scenario",
    async ({ removed, mode, model, modeId, modelId, restore }) => {
      const mock = createMockTransport({ agentStepMs: 5 });
      let changed = false;
      const { transport, calls } = recording({
        ...mock,
        async unary(method, ...rest) {
          const response = await mock.unary(method, ...rest);
          if (
            changed &&
            isMessage(response.message, GetAgentOptionsResponseSchema)
          ) {
            const options = response.message;
            if (removed === "mode") {
              options.availableModes = options.availableModes.filter(
                (mode) => mode.modeId !== "plan",
              );
            }
            if (removed === "model value") {
              for (const option of options.configOptions) {
                option.values = option.values.filter(
                  (value) => value.valueId !== "opus",
                );
              }
            }
            if (removed === "model option" || removed === "all options") {
              options.configOptions = [];
            }
            if (removed === "all options") options.availableModes = [];
          }
          return response;
        },
      });
      const queryClient = testQueryClient();
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
      const message = await screen.findByRole("textbox", {
        name: "First message",
      });
      const label = screen.getByRole("textbox", { name: "Label (optional)" });
      await type(message, "Keep this message");
      await type(label, "Keep this label");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Plan",
      );
      await choose(screen.getByRole("combobox", { name: "Model" }), "Opus");

      changed = true;
      await act(() => invalidateServices(queryClient, SessionService));
      await waitFor(() => {
        for (const [name, expected] of [
          ["Mode", mode],
          ["Model", model],
        ] as const) {
          const picker = screen.queryByRole("combobox", { name });
          if (expected === null) {
            expect(picker).toBeNull();
          } else {
            expect(picker?.textContent).toBe(expected);
          }
        }
      });

      if (restore) {
        changed = false;
        await act(() => invalidateServices(queryClient, SessionService));
        for (const [name, expected] of [
          ["Mode", "Agent default"],
          ["Model", "Agent default model"],
        ] as const) {
          const picker = await screen.findByRole("combobox", { name });
          expect(picker.textContent).toBe(expected);
        }
      }

      await click(screen.getByRole("button", { name: "Start session" }));
      expect(calls.filter((call) => call.method === "CreateSession")).toEqual([
        {
          method: "CreateSession",
          input: expect.objectContaining({
            vendor: AgentVendor.CLAUDE_CODE,
            modeId,
            configOptions:
              modelId === ""
                ? []
                : [
                    expect.objectContaining({
                      configOptionId: "model",
                      valueId: modelId,
                    }),
                  ],
            firstMessage: "Keep this message",
            label: "Keep this label",
          }),
        },
      ]);
    },
  );

  test("announces when a refresh clears the selected mode and model", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    let refreshed = false;
    const { transport, calls } = recording({
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          return {
            ...response,
            message: create(ListRunnerProfilesResponseSchema, {
              profiles: [
                create(RunnerProfileSchema, {
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  name: "Linux 4 vCPU",
                  guestOs: GuestOs.LINUX,
                  vcpuCount: 4,
                  memoryMib: 8192n,
                  diskGib: 64n,
                  allowed: true,
                  selectable: true,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "credential-1",
                  scope: CredentialScope.ORGANIZATION,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.API_KEY,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
          return {
            ...response,
            message: create(GetAgentOptionsResponseSchema, {
              availableModes: refreshed
                ? [create(SessionModeSchema, { modeId: "edit", name: "Edit" })]
                : [
                    create(SessionModeSchema, { modeId: "edit", name: "Edit" }),
                    create(SessionModeSchema, { modeId: "plan", name: "Plan" }),
                  ],
              configOptions: [
                create(ConfigOptionSchema, {
                  configOptionId: "model",
                  name: "Model",
                  category: ConfigOptionCategory.MODEL,
                  values: refreshed
                    ? [
                        create(ConfigOptionValueSchema, {
                          valueId: "small",
                          name: "Small",
                        }),
                      ]
                    : [
                        create(ConfigOptionValueSchema, {
                          valueId: "small",
                          name: "Small",
                        }),
                        create(ConfigOptionValueSchema, {
                          valueId: "large",
                          name: "Large",
                        }),
                      ],
                }),
              ],
            }),
          } as never;
        }
        return response;
      },
    });
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    const message = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: "First message",
    });
    await type(message, "Keep this message");
    await choose(await screen.findByRole("combobox", { name: "Mode" }), "Plan");
    await choose(screen.getByRole("combobox", { name: "Model" }), "Large");
    message.focus();
    const liveRegion = document.querySelector<HTMLElement>(
      '.new-session-form [role="status"][aria-live="polite"]',
    );
    expect(liveRegion).not.toBeNull();
    expect(liveRegion?.textContent).toBe("");

    refreshed = true;
    await act(() => invalidateServices(queryClient, SessionService));

    const announcement =
      "The agent option refresh cleared your selected mode and model. A session started now will use the agent defaults for both choices.";
    await waitFor(() => expect(liveRegion?.textContent).toBe(announcement));
    expect(screen.getByRole("combobox", { name: "Mode" }).textContent).toBe(
      "Agent default",
    );
    expect(screen.getByRole("combobox", { name: "Model" }).textContent).toBe(
      "Agent default model",
    );
    expect(document.activeElement).toBe(message);
    expect(message.value).toBe("Keep this message");

    await click(screen.getByRole("button", { name: "Start session" }));
    await waitFor(() =>
      expect(calls.some((call) => call.method === "CreateSession")).toBe(true),
    );
    expect(
      calls.find((call) => call.method === "CreateSession")!.input,
    ).toEqual(
      expect.objectContaining({
        firstMessage: "Keep this message",
        modeId: "",
        configOptions: [],
      }),
    );
  });

  test("focuses the first message and starts a session with the selected secret", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    const message = await screen.findByRole("textbox", {
      name: "First message",
    });
    await waitFor(() => expect(document.activeElement).toBe(message));
    expect(screen.queryByText(/There is no Claude Code credential/)).toBeNull();
    await type(message, "Clone the repository");
    await type(
      screen.getByRole("textbox", { name: "Label (optional)" }),
      "Clone",
    );
    const secret = await screen.findByRole("checkbox", {
      name: "GITHUB_TOKEN",
    });
    expect(secret.getAttribute("aria-checked")).toBe("false");
    await click(secret);
    await choose(screen.getByRole("combobox", { name: "Model" }), "Opus");
    await click(screen.getByRole("button", { name: "Start session" }));

    await waitFor(() =>
      expect(window.location.pathname).toMatch(
        new RegExp(`^/orgs/${ACME}/sessions/[0-9a-f-]{36}$`),
      ),
    );
    const create = calls.find((c) => c.method === "CreateSession")!.input as {
      firstMessage: string;
      label: string;
      runnerProfileId: string;
      sessionSecretIds: string[];
      configOptions: { configOptionId: string; valueId: string }[];
    };
    expect(create.firstMessage).toBe("Clone the repository");
    expect(create.label).toBe("Clone");
    expect(create.runnerProfileId).toBe(MOCK_IDS.linuxProfile);
    expect(create.sessionSecretIds).toHaveLength(1);
    expect(create.configOptions).toEqual([
      expect.objectContaining({ configOptionId: "model", valueId: "opus" }),
    ]);
    expect(
      await screen.findByText("I read your message: Clone the repository"),
    ).toBeTruthy();
  });

  test("keeps an open organization switcher focused when an eligible runner profile arrives", async () => {
    const originalMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) =>
      ({
        matches: false,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList) as typeof window.matchMedia;
    try {
      const base = createMockTransport({ agentStepMs: 5 });
      let profilesAvailable = false;
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (
            !profilesAvailable &&
            isMessage(response.message, ListRunnerProfilesResponseSchema)
          ) {
            return {
              ...response,
              message: create(ListRunnerProfilesResponseSchema, {
                profiles: [],
                nextPageToken: "",
              }),
            } as never;
          }
          return response;
        },
      });
      let now = 1_700_000_000_000;
      using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
      const queryClient = createQueryClient();
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
      expect(
        await screen.findByRole("link", {
          name: "Go to the organization settings",
        }),
      ).toBeTruthy();
      const switcher = screen.getByRole("combobox", { name: "Organization" });
      await click(switcher);
      expect(switcher.getAttribute("aria-expanded")).toBe("true");
      const focused = document.activeElement;
      const menu = focused?.closest('[role="listbox"]');
      expect(menu).not.toBeNull();
      expect(menu?.hasAttribute("data-open")).toBe(true);
      expect(focused).not.toBe(document.body);

      profilesAvailable = true;
      now += QUERY_STALE_TIME_MS + 1;
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      const message = await screen.findByRole<HTMLTextAreaElement>("textbox", {
        name: "First message",
      });
      await waitFor(() =>
        expect(
          calls.filter((call) => call.method === "ListRunnerProfiles").length,
        ).toBeGreaterThanOrEqual(2),
      );
      await settle();
      expect(
        screen.queryByText(/There is no Claude Code credential/),
      ).toBeNull();
      expect(screen.getByRole("combobox", { name: "Mode" })).toBeTruthy();
      expect(screen.getByRole("combobox", { name: "Model" })).toBeTruthy();

      expect(switcher.getAttribute("aria-expanded")).toBe("true");
      expect(document.activeElement).toBe(focused);
      expect(document.activeElement).not.toBe(message);
      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, { key: "x" });
      });
      expect(message.value).toBe("");
      expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions/new`);
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });

  test.each([
    {
      change: "missing",
      selectedId: MOCK_IDS.macosProfile,
      selectedName: "macOS 4 vCPU",
      replacementId: MOCK_IDS.linuxProfile,
      replacementName: "Linux 4 vCPU",
    },
    {
      change: "disallowed",
      selectedId: MOCK_IDS.linuxProfile,
      selectedName: "Linux 4 vCPU",
      replacementId: MOCK_IDS.macosProfile,
      replacementName: "macOS 4 vCPU",
    },
    {
      change: "unselectable",
      selectedId: MOCK_IDS.macosProfile,
      selectedName: "macOS 4 vCPU",
      replacementId: MOCK_IDS.linuxProfile,
      replacementName: "Linux 4 vCPU",
    },
  ])(
    "requires a replacement when an explicit profile becomes $change",
    async ({
      change,
      selectedId,
      selectedName,
      replacementId,
      replacementName,
    }) => {
      const mock = createMockTransport({ agentStepMs: 5 });
      const otherAdmin = createClient(OrganizationService, mock);
      let reorder = false;
      let changed = false;
      const { transport, calls } = recording({
        ...mock,
        async unary(method, ...rest) {
          const response = await mock.unary(method, ...rest);
          if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
            const profiles = response.message.profiles;
            if (reorder) profiles.reverse();
            if (changed && change === "missing") {
              response.message.profiles = profiles.filter(
                (profile) => profile.runnerProfileId !== selectedId,
              );
            }
            if (changed && change === "unselectable") {
              const profile = profiles.find(
                (profile) => profile.runnerProfileId === selectedId,
              );
              if (profile) profile.selectable = false;
            }
          }
          return response;
        },
      });
      const queryClient = testQueryClient();
      const refresh = () =>
        act(() => invalidateServices(queryClient, OrganizationService));
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
      const message = await screen.findByRole<HTMLTextAreaElement>("textbox", {
        name: "First message",
      });
      const label = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Label (optional)",
      });
      const picker = screen.getByRole("combobox", { name: "Runner profile" });
      await type(message, "Keep this message");
      await type(label, "Keep this label");
      expect(picker.textContent).toContain("Linux 4 vCPU");
      await choose(picker, selectedName);

      reorder = true;
      await refresh();
      expect(picker.textContent).toContain(selectedName);

      changed = true;
      if (change === "disallowed") {
        await otherAdmin.updateOrganizationSettings({
          organizationId: ACME,
          settings: { allowedRunnerProfileIds: [replacementId] },
          updateMask: { paths: ["allowed_runner_profile_ids"] },
        });
      }
      await refresh();

      const start = screen.getByRole("button", { name: "Start session" });
      expect(
        await screen.findByText(
          "The runner profile is no longer available. Choose another profile.",
        ),
      ).toBeTruthy();
      expect(picker.textContent).toBe("");
      expect(start).toHaveProperty("disabled", true);
      expect(message.value).toBe("Keep this message");
      expect(label.value).toBe("Keep this label");
      await act(async () => fireEvent.submit(start.closest("form")!));
      expect(calls.filter((call) => call.method === "CreateSession")).toEqual(
        [],
      );

      await choose(picker, replacementName);
      await click(start);
      expect(calls.filter((call) => call.method === "CreateSession")).toEqual([
        {
          method: "CreateSession",
          input: expect.objectContaining({
            runnerProfileId: replacementId,
            firstMessage: "Keep this message",
            label: "Keep this label",
          }),
        },
      ]);
    },
  );

  test("announces a removed chosen runner while focus stays in the draft", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    let hideChosen = false;
    const { transport } = recording({
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (
          hideChosen &&
          isMessage(response.message, ListRunnerProfilesResponseSchema)
        ) {
          response.message.profiles = response.message.profiles.filter(
            (profile) => profile.runnerProfileId !== MOCK_IDS.macosProfile,
          );
        }
        return response;
      },
    });
    const queryClient = testQueryClient();
    const refresh = () =>
      act(() => invalidateServices(queryClient, OrganizationService));
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    const message = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: "First message",
    });
    const picker = screen.getByRole("combobox", { name: "Runner profile" });
    const start = screen.getByRole("button", { name: "Start session" });
    await type(message, "Keep this message");
    await choose(picker, "macOS 4 vCPU");
    const liveRegion = document.querySelector<HTMLElement>(
      '.new-session-form [role="alert"][aria-live="assertive"]',
    );
    expect(liveRegion).not.toBeNull();
    expect(liveRegion?.textContent).toBe("");
    message.focus();
    expect(document.activeElement).toBe(message);

    hideChosen = true;
    await refresh();
    await waitFor(() =>
      expect(liveRegion?.textContent).toBe(
        "The chosen runner profile is no longer available. Start session is disabled until you choose another profile.",
      ),
    );
    expect(picker.getAttribute("aria-invalid")).toBe("true");
    expect(start).toHaveProperty("disabled", true);
    expect(document.activeElement).toBe(message);
    expect(message.value).toBe("Keep this message");

    hideChosen = false;
    await refresh();
    await waitFor(() => expect(start).toHaveProperty("disabled", false));
    expect(picker.textContent).toContain("macOS 4 vCPU");
    expect(picker.getAttribute("aria-invalid")).toBeNull();
    expect(liveRegion?.textContent).toBe("");
    expect(document.activeElement).toBe(message);
    expect(message.value).toBe("Keep this message");
  });

  test("searches current runner profile names after a closed picker option is renamed", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    let renamed = false;
    const profile = (runnerProfileId: string, name: string) =>
      create(RunnerProfileSchema, {
        runnerProfileId,
        name,
        guestOs: GuestOs.LINUX,
        vcpuCount: 4,
        memoryMib: 8192n,
        diskGib: 64n,
        allowed: true,
        selectable: true,
      });
    const { transport, calls } = recording({
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          return {
            ...response,
            message: create(ListRunnerProfilesResponseSchema, {
              profiles: [
                profile(MOCK_IDS.linuxProfile, "alpha"),
                profile(MOCK_IDS.macosProfile, renamed ? "zulu" : "beta"),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "credential-1",
                  scope: CredentialScope.ORGANIZATION,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.API_KEY,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
          return {
            ...response,
            message: create(GetAgentOptionsResponseSchema, {
              availableModes: [
                create(SessionModeSchema, { modeId: "edit", name: "Edit" }),
              ],
              configOptions: [],
            }),
          } as never;
        }
        return response;
      },
    });
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    const picker = await screen.findByRole("combobox", {
      name: "Runner profile",
    });
    expect(picker.textContent).toContain("alpha");

    picker.focus();
    await act(async () => {
      // A native button opens on Enter by dispatching a click, which
      // happy-dom does not synthesize from keyDown.
      fireEvent.keyDown(picker, { key: "Enter" });
      fireEvent.click(picker);
    });
    expect(picker.getAttribute("aria-expanded")).toBe("true");
    expect(await screen.findByRole("option", { name: "beta" })).toBeTruthy();
    await act(async () => {
      fireEvent.keyDown(screen.getByRole("option", { name: "beta" }), {
        key: "Escape",
      });
    });
    expect(picker.getAttribute("aria-expanded")).toBe("false");

    renamed = true;
    await act(() => invalidateServices(queryClient, OrganizationService));
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "ListRunnerProfiles").length,
      ).toBeGreaterThanOrEqual(2),
    );
    await settle();
    picker.focus();

    await act(async () => {
      fireEvent.keyDown(picker, { key: "z" });
    });
    expect(picker.textContent).toContain("zulu");

    await settle(600);
    await act(async () => {
      fireEvent.keyDown(picker, { key: "b" });
    });
    expect(picker.textContent).toContain("zulu");

    await click(picker);
    expect(
      screen.getAllByRole("option").map((option) => option.textContent),
    ).toEqual(["alpha", "zulu"]);
  });

  test("shows the owner guidance when a refresh leaves no eligible profiles", async () => {
    const transport = createMockTransport();
    const organization = createClient(OrganizationService, transport);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    await screen.findByRole("button", { name: "Start session" });
    await organization.updateOrganizationSettings({
      organizationId: ACME,
      settings: { allowedRunnerProfileIds: [] },
      updateMask: { paths: ["allowed_runner_profile_ids"] },
    });
    await act(() => invalidateServices(queryClient, OrganizationService));

    expect(
      await screen.findByRole("link", {
        name: "Go to the organization settings",
      }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Start session" })).toBeNull();
  });

  test("submits only the selected secrets that remain after a refresh", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    const credentials = createClient(CredentialService, mock);
    const {
      secrets: [removed],
    } = await credentials.listSessionSecrets({
      organizationId: ACME,
    });
    const { secret: kept } = await credentials.setSessionSecret({
      organizationId: ACME,
      name: "BUILD_TOKEN",
      value: "fixture-value",
    });
    const { transport, calls } = recording(mock);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Build",
    );
    await click(await screen.findByRole("checkbox", { name: removed!.name }));
    await click(screen.getByRole("checkbox", { name: kept!.name }));

    await credentials.deleteSessionSecret({
      organizationId: ACME,
      sessionSecretId: removed!.sessionSecretId,
    });
    await act(() => invalidateServices(queryClient, CredentialService));
    await waitFor(() =>
      expect(
        screen.queryByRole("checkbox", { name: removed!.name }),
      ).toBeNull(),
    );
    expect(
      screen
        .getByRole("checkbox", { name: kept!.name })
        .getAttribute("aria-checked"),
    ).toBe("true");

    await click(screen.getByRole("button", { name: "Start session" }));
    expect(
      calls.find((call) => call.method === "CreateSession")?.input,
    ).toEqual(
      expect.objectContaining({ sessionSecretIds: [kept!.sessionSecretId] }),
    );
  });

  test.each([
    {
      name: "standalone",
      mount: undefined,
      prefix: `/orgs/${ACME}`,
    },
    {
      name: "mounted",
      mount: { organizationPath: "/orgs/acme", organizationId: ACME },
      prefix: "/orgs/acme/sandcrew",
    },
  ])(
    "opens the session secrets settings from the $name form without secrets",
    async ({ mount, prefix }) => {
      const transport = createMockTransport({ agentStepMs: 5 });
      const credentials = createClient(CredentialService, transport);
      const { secrets } = await credentials.listSessionSecrets({
        organizationId: ACME,
      });
      for (const { sessionSecretId } of secrets) {
        await credentials.deleteSessionSecret({
          organizationId: ACME,
          sessionSecretId,
        });
      }
      if (mount === undefined) {
        renderConsole(`${prefix}/sessions/new`, { transport });
      } else {
        renderMountedPages(`${prefix}/sessions/new`, mount, transport);
      }

      const link = await screen.findByRole("link", {
        name: "Add one in your settings",
      });
      expect(link.getAttribute("href")).toBe(`${prefix}/settings?tab=secrets`);
      await click(link);

      expect(window.location.pathname + window.location.search).toBe(
        `${prefix}/settings?tab=secrets`,
      );
      expect(
        screen
          .getByRole("radio", { name: "Session secrets" })
          .getAttribute("aria-checked"),
      ).toBe("true");
      expect(
        screen.getByRole("heading", { name: "Session secrets" }),
      ).toBeTruthy();
      expect(
        screen.queryByRole("heading", { name: "Your vendor credentials" }),
      ).toBeNull();
    },
  );

  test("explains a missing vendor credential", async () => {
    renderConsole(`/orgs/${ACME}/sessions/new`);
    await choose(
      await screen.findByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    expect(
      await screen.findByText(/There is no OpenAI Codex credential/),
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Add a credential in your settings" }),
    ).toBeTruthy();
    expect(
      (
        screen.getByRole("button", {
          name: "Start session",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
  });

  test("asks members to contact an administrator without an allowed profile", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/sessions/new`);
    expect(
      await screen.findByText(
        /Ask an organization owner or admin to allow a runner profile/,
      ),
    ).toBeTruthy();
    expect(
      screen.queryByRole("link", { name: "Go to the organization settings" }),
    ).toBeNull();
  });

  test("shows the mode and model controls for an organization with a session that advertised options", async () => {
    // The seeded active Claude session of Acme advertised modes and models.
    renderConsole(`/orgs/${ACME}/sessions/new`);
    expect(await screen.findByRole("combobox", { name: "Mode" })).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "Model" })).toBeTruthy();
  });

  test("disambiguates advertised modes and model values that share a display name", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording({
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (
          method.name === "GetAgentOptions" &&
          isMessage(response.message, GetAgentOptionsResponseSchema)
        ) {
          response.message.availableModes = [
            create(SessionModeSchema, {
              modeId: "mode-fast",
              name: "Plan",
              description: "Fast plan",
            }),
            create(SessionModeSchema, {
              modeId: "mode-deep",
              name: "Plan",
              description: "Deep plan",
            }),
          ];
          response.message.configOptions = [
            create(ConfigOptionSchema, {
              configOptionId: "model",
              name: "Model",
              category: ConfigOptionCategory.MODEL,
              values: [
                create(ConfigOptionValueSchema, {
                  valueId: "model-a",
                  name: "Opus",
                  description: "Fast replies",
                }),
                create(ConfigOptionValueSchema, {
                  valueId: "model-b",
                  name: "Opus",
                  description: "Deep reasoning",
                }),
              ],
            }),
          ];
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Clone the repository",
    );

    const mode = await screen.findByRole("combobox", { name: "Mode" });
    await click(mode);
    expect(
      screen.getByRole("option", { name: "Plan (Fast plan)" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("option", { name: "Plan (Deep plan)" }),
    ).toBeTruthy();
    await click(screen.getByRole("option", { name: "Plan (Deep plan)" }));
    expect(mode.textContent).toBe("Plan (Deep plan)");

    const model = screen.getByRole("combobox", { name: "Model" });
    await click(model);
    expect(
      screen.getByRole("option", { name: "Opus (Fast replies)" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("option", { name: "Opus (Deep reasoning)" }),
    ).toBeTruthy();
    await click(screen.getByRole("option", { name: "Opus (Deep reasoning)" }));
    expect(model.textContent).toBe("Opus (Deep reasoning)");

    await click(screen.getByRole("button", { name: "Start session" }));
    expect(calls.filter((call) => call.method === "CreateSession")).toEqual([
      {
        method: "CreateSession",
        input: expect.objectContaining({
          modeId: "mode-deep",
          configOptions: [
            expect.objectContaining({
              configOptionId: "model",
              valueId: "model-b",
            }),
          ],
        }),
      },
    ]);
  });

  test("blocks launch choices whose IDs the session service rejects", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const longId = "x".repeat(201);
    const validText = (text: string) =>
      [...text].length <= 200 && !/\p{Cc}/u.test(text);
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") {
          const input = rest[3] as {
            modeId: string;
            configOptions: { configOptionId: string; valueId: string }[];
          };
          if (input.modeId !== "" && !validText(input.modeId)) {
            throw new ConnectError("invalid mode_id", Code.InvalidArgument);
          }
          if (
            input.configOptions.some(
              (option) =>
                option.configOptionId === "" ||
                !validText(option.configOptionId) ||
                !validText(option.valueId),
            )
          ) {
            throw new ConnectError(
              "invalid config_options",
              Code.InvalidArgument,
            );
          }
        }
        const response = await base.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          return {
            ...response,
            message: create(ListRunnerProfilesResponseSchema, {
              profiles: [
                create(RunnerProfileSchema, {
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  name: "Linux 4 vCPU",
                  guestOs: GuestOs.LINUX,
                  vcpuCount: 4,
                  memoryMib: 8192n,
                  diskGib: 64n,
                  allowed: true,
                  selectable: true,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "credential-1",
                  scope: CredentialScope.ORGANIZATION,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.API_KEY,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
          return {
            ...response,
            message: create(GetAgentOptionsResponseSchema, {
              availableModes: [
                create(SessionModeSchema, {
                  modeId: longId,
                  name: "Study",
                }),
              ],
              configOptions: [
                create(ConfigOptionSchema, {
                  configOptionId: "model",
                  name: "Model",
                  category: ConfigOptionCategory.MODEL,
                  values: [
                    create(ConfigOptionValueSchema, {
                      valueId: longId,
                      name: "Large",
                    }),
                  ],
                }),
              ],
            }),
          } as never;
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Run the study",
    );
    const start = screen.getByRole<HTMLButtonElement>("button", {
      name: "Start session",
    });
    await waitFor(() => expect(start.disabled).toBe(false));

    const mode = await screen.findByRole("combobox", { name: "Mode" });
    await choose(mode, "Study");
    expect(
      await screen.findByText(/The choice "Study" cannot be sent/),
    ).toBeTruthy();
    await click(start);
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);

    await choose(mode, "Agent default");
    expect(screen.queryByText(/The choice "Study" cannot be sent/)).toBeNull();

    const model = screen.getByRole("combobox", { name: "Model" });
    await choose(model, "Large");
    expect(
      await screen.findByText(/The choice "Large" cannot be sent/),
    ).toBeTruthy();
    await click(start);
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);

    await choose(model, "Agent default model");
    await click(start);
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(1),
    );
    expect(
      calls.find((call) => call.method === "CreateSession")!.input,
    ).toEqual(expect.objectContaining({ modeId: "", configOptions: [] }));
  });

  test("disables advertised mode and model choices with empty IDs", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          return {
            ...response,
            message: create(ListRunnerProfilesResponseSchema, {
              profiles: [
                create(RunnerProfileSchema, {
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  name: "Linux 4 vCPU",
                  guestOs: GuestOs.LINUX,
                  vcpuCount: 4,
                  memoryMib: 8192n,
                  diskGib: 64n,
                  allowed: true,
                  selectable: true,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "credential-1",
                  scope: CredentialScope.ORGANIZATION,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.API_KEY,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
          return {
            ...response,
            message: create(GetAgentOptionsResponseSchema, {
              availableModes: [
                create(SessionModeSchema, {
                  modeId: "plan",
                  name: "Plan",
                }),
                create(SessionModeSchema, {
                  modeId: "",
                  name: "Empty mode",
                }),
              ],
              configOptions: [
                create(ConfigOptionSchema, {
                  configOptionId: "model",
                  name: "Model",
                  category: ConfigOptionCategory.MODEL,
                  values: [
                    create(ConfigOptionValueSchema, {
                      valueId: "opus",
                      name: "Opus",
                    }),
                    create(ConfigOptionValueSchema, {
                      valueId: "",
                      name: "Empty model",
                    }),
                  ],
                }),
              ],
            }),
          } as never;
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Run the plan",
    );
    const start = screen.getByRole<HTMLButtonElement>("button", {
      name: "Start session",
    });
    await waitFor(() => expect(start.disabled).toBe(false));

    const mode = await screen.findByRole("combobox", { name: "Mode" });
    const model = screen.getByRole("combobox", { name: "Model" });
    await choose(mode, "Plan");
    await choose(model, "Opus");

    await click(mode);
    const emptyMode = screen.getByRole("option", { name: "Empty mode" });
    expect(emptyMode.getAttribute("aria-disabled")).toBe("true");
    await click(emptyMode);
    expect(mode.textContent).toBe("Plan");
    if (screen.queryAllByRole("option").length > 0) await click(mode);

    await click(model);
    const emptyModel = screen.getByRole("option", { name: "Empty model" });
    expect(emptyModel.getAttribute("aria-disabled")).toBe("true");
    await click(emptyModel);
    expect(model.textContent).toBe("Opus");
    if (screen.queryAllByRole("option").length > 0) await click(model);

    await click(start);
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(1),
    );
    expect(
      calls.find((call) => call.method === "CreateSession")!.input,
    ).toEqual(
      expect.objectContaining({
        modeId: "plan",
        configOptions: [
          expect.objectContaining({
            configOptionId: "model",
            valueId: "opus",
          }),
        ],
      }),
    );
  });

  test("names model pickers when the agent sends empty field names", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          return {
            ...response,
            message: create(ListRunnerProfilesResponseSchema, {
              profiles: [
                create(RunnerProfileSchema, {
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  name: "Linux 4 vCPU",
                  guestOs: GuestOs.LINUX,
                  vcpuCount: 4,
                  memoryMib: 8192n,
                  diskGib: 64n,
                  allowed: true,
                  selectable: true,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "credential-1",
                  scope: CredentialScope.ORGANIZATION,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.API_KEY,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
          const values = [
            create(ConfigOptionValueSchema, {
              valueId: "small",
              name: "Small",
            }),
            create(ConfigOptionValueSchema, {
              valueId: "large",
              name: "Large",
            }),
          ];
          return {
            ...response,
            message: create(GetAgentOptionsResponseSchema, {
              availableModes: [],
              configOptions: [
                create(ConfigOptionSchema, {
                  configOptionId: "main",
                  name: "",
                  description: "Main model",
                  category: ConfigOptionCategory.MODEL,
                  values,
                }),
                create(ConfigOptionSchema, {
                  configOptionId: "review",
                  name: "",
                  description: "Review model",
                  category: ConfigOptionCategory.MODEL,
                  values,
                }),
              ],
            }),
          } as never;
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Continue",
    );
    const main = await screen.findByRole("combobox", { name: "Main model" });
    const review = screen.getByRole("combobox", { name: "Review model" });
    await choose(main, "Large");
    await choose(review, "Small");
    const start = screen.getByRole<HTMLButtonElement>("button", {
      name: "Start session",
    });
    await waitFor(() => expect(start.disabled).toBe(false));
    await click(start);
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(1),
    );
    expect(
      calls.find((call) => call.method === "CreateSession")!.input,
    ).toEqual(
      expect.objectContaining({
        configOptions: [
          expect.objectContaining({ configOptionId: "main", valueId: "large" }),
          expect.objectContaining({
            configOptionId: "review",
            valueId: "small",
          }),
        ],
      }),
    );
  });

  test("hides the mode and model controls for an organization without a session that advertised options", async () => {
    // Globex has a Claude credential and an allowed profile, but no session.
    const transport = renderConsole(`/orgs/${MOCK_IDS.globex}/sessions/new`);
    await screen.findByRole("textbox", { name: "First message" });
    const options = await createClient(
      SessionService,
      transport,
    ).getAgentOptions({
      organizationId: MOCK_IDS.globex,
      vendor: AgentVendor.CLAUDE_CODE,
    });
    expect(options.availableModes).toEqual([]);
    expect(options.configOptions).toEqual([]);
    await settle();
    expect(screen.queryByRole("combobox", { name: "Mode" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Model" })).toBeNull();
  });

  test("shows the SandRun session limit message", async () => {
    renderConsole(`/orgs/${MOCK_IDS.globex}/sessions/new`);
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Hello",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    expect(
      await screen.findByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeTruthy();
  });

  test("clears a rejected creation error when the agent changes", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") {
          throw new ConnectError(SESSION_LIMIT_MESSAGE, Code.ResourceExhausted);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Hello",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    const rejected = await screen.findByText(
      `${SESSION_LIMIT_MESSAGE} (resource_exhausted)`,
    );
    expect(rejected).toBeTruthy();

    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    expect(
      screen.queryByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeNull();
    expect(
      await screen.findByText(/There is no OpenAI Codex credential/),
    ).toBeTruthy();
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "Claude Code",
    );
    expect(
      screen.queryByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeNull();
  });

  test("directs users to open a listed session after an incomplete reply and warns that a restored form can create another session", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording(
      withReplySession(base, "CreateSession", undefined),
    );
    const sessions = createClient(SessionService, base);
    const benchmarkSessions = async () =>
      (
        await sessions.listSessions({
          organizationId: ACME,
          pageSize: 100,
        })
      ).sessions.filter((session) => session.label === "Benchmark A");
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Run the benchmark",
    );
    await type(
      screen.getByRole("textbox", { name: "Label (optional)" }),
      "Benchmark A",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    const notice = await screen.findByText(INCOMPLETE_REPLY_MESSAGE);
    expect(notice.textContent).toBe(
      "The service did not return the new session. If it is listed on the Sessions page, open it there. Starting the restored form again can create another session.",
    );
    expect(await benchmarkSessions()).toHaveLength(1);

    // A direct retry in the open form keeps the request ID and creates no duplicate.
    await click(screen.getByRole("button", { name: "Start session" }));
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(2),
    );
    await settle();
    const requests = calls
      .filter((call) => call.method === "CreateSession")
      .map((call) => call.input as { clientRequestId: string });
    expect(requests[1]!.clientRequestId).toBe(requests[0]!.clientRequestId);
    expect(await benchmarkSessions()).toHaveLength(1);

    // Following the notice: open the listed session from the Sessions page.
    await click(screen.getByRole("link", { name: "Sessions" }));
    const listed = await screen.findByRole("link", {
      name: /^Benchmark A · /,
    });
    await click(listed);
    await waitFor(() =>
      expect(window.location.pathname).toMatch(
        new RegExp(`^/orgs/${ACME}/sessions/[0-9a-f-]{36}$`),
      ),
    );
  });

  test("creates a second session when the unchanged restored draft is submitted again after an incomplete reply", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording(
      withReplySession(base, "CreateSession", undefined),
    );
    const sessions = createClient(SessionService, base);
    const benchmarkSessions = async () =>
      (
        await sessions.listSessions({
          organizationId: ACME,
          pageSize: 100,
        })
      ).sessions.filter((session) => session.label === "Benchmark A");
    const newSessionPath = `/orgs/${ACME}/sessions/new`;
    renderConsole(newSessionPath, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Run the benchmark",
    );
    await type(
      screen.getByRole("textbox", { name: "Label (optional)" }),
      "Benchmark A",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    expect(await screen.findByText(INCOMPLETE_REPLY_MESSAGE)).toBeTruthy();
    expect(await benchmarkSessions()).toHaveLength(1);

    await click(screen.getByRole("link", { name: "Sessions" }));
    await screen.findByRole("link", { name: /^Benchmark A · / });
    await click(screen.getByRole("link", { name: "New session" }));
    expect(
      (
        (await screen.findByRole("textbox", {
          name: "First message",
        })) as HTMLInputElement
      ).value,
    ).toBe("Run the benchmark");
    expect(
      (
        screen.getByRole("textbox", {
          name: "Label (optional)",
        }) as HTMLInputElement
      ).value,
    ).toBe("Benchmark A");
    await click(screen.getByRole("button", { name: "Start session" }));
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(2),
    );
    await settle();
    const requests = calls
      .filter((call) => call.method === "CreateSession")
      .map((call) => call.input as { clientRequestId: string });
    expect(requests[1]!.clientRequestId).not.toBe(requests[0]!.clientRequestId);
    expect(await benchmarkSessions()).toHaveLength(2);
  });

  test("clears an incomplete creation reply notice when the agent changes", async () => {
    const transport = withReplySession(
      createMockTransport({ agentStepMs: 5 }),
      "CreateSession",
      undefined,
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Build",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    expect(await screen.findByText(INCOMPLETE_REPLY_MESSAGE)).toBeTruthy();

    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    expect(screen.queryByText(INCOMPLETE_REPLY_MESSAGE)).toBeNull();
  });

  test("hides a creation error that settles after the agent changes", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Hello",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    await act(async () =>
      held.reject(
        new ConnectError(SESSION_LIMIT_MESSAGE, Code.ResourceExhausted),
      ),
    );
    await settle();

    expect(
      screen.queryByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeNull();
    expect(
      await screen.findByText(/There is no OpenAI Codex credential/),
    ).toBeTruthy();
  });

  test("requires the first message", async () => {
    renderConsole(`/orgs/${ACME}/sessions/new`);
    await screen.findByRole("textbox", { name: "First message" });
    await click(screen.getByRole("button", { name: "Start session" }));
    expect(await screen.findByText("Enter the first message.")).toBeTruthy();
  });

  test("announces a pending start and keeps focus on Start session after a rejected request", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") {
          await held.promise;
          throw new ConnectError(
            "first_message is empty",
            Code.InvalidArgument,
          );
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Fix the build",
    );
    const start = screen.getByRole<HTMLButtonElement>("button", {
      name: "Start session",
    });
    const form = start.closest("form")!;
    await act(async () => {
      start.focus();
      fireEvent.keyDown(start, { key: "Enter" });
      fireEvent.click(start);
    });
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(1),
    );

    await settle(750);
    expect(start.disabled).toBe(false);
    expect(start.getAttribute("aria-disabled")).toBe("true");
    expect(start.getAttribute("aria-busy")).toBe("true");
    expect(start.hasAttribute("data-pending")).toBe(true);
    expect(screen.getByRole("button", { name: "Starting session…" })).toBe(
      start,
    );
    expect(within(form).getByRole("status").textContent).toBe(
      "Starting session…",
    );
    expect(document.activeElement).toBe(start);
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions/new`);

    await act(async () => held.resolve());
    const alert = await within(form).findByText(/\(invalid_argument\)/);
    expect(alert.closest('[role="alert"]')).not.toBeNull();
    await waitFor(() => {
      expect(start.disabled).toBe(false);
      expect(start.getAttribute("aria-disabled")).toBeNull();
      expect(start.getAttribute("aria-busy")).toBeNull();
      expect(start.hasAttribute("data-pending")).toBe(false);
      expect(screen.getByRole("button", { name: "Start session" })).toBe(start);
      expect(within(form).getByRole("status").textContent).toBe("");
      expect(document.activeElement).toBe(start);
    });
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions/new`);
  });

  test("rejects a pasted tab in the label before creating a session", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Build the feature",
    );
    const label = screen.getByRole("textbox", { name: "Label (optional)" });
    await type(label, "QA\tDemo");

    await click(screen.getByRole("button", { name: "Start session" }));

    expect(
      await screen.findByText(
        "Enter at most 100 characters and no control characters.",
      ),
    ).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(label));
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
  });

  test("scrolls to the first invalid field at 375x540", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const originalMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) =>
      ({
        matches: query.includes("max-width: 760px"),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList) as typeof window.matchMedia;
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    const scrolled: Element[] = [];
    Element.prototype.scrollIntoView = function () {
      scrolled.push(this);
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
      const message = await screen.findByRole("textbox", {
        name: "First message",
      });
      const label = screen.getByRole("textbox", { name: "Label (optional)" });
      await click(screen.getByRole("button", { name: "Start session" }));
      await screen.findByText("Enter the first message.");
      await waitFor(() => expect(scrolled.at(-1)).toBe(message));

      await type(message, "Build the feature");
      await type(label, "x".repeat(101));
      await click(screen.getByRole("button", { name: "Start session" }));
      await screen.findByText(
        "Enter at most 100 characters and no control characters.",
      );
      await waitFor(() => expect(scrolled.at(-1)).toBe(label));
      expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView;
      window.matchMedia = originalMatchMedia;
    }
  });

  test.each([
    ["omits the session", undefined],
    ["has an empty session id", create(SessionSchema, { sessionId: "" })],
  ])(
    "shows an error and keeps the draft when the reply %s",
    async (_, session) => {
      const transport = withReplySession(
        createMockTransport({ agentStepMs: 5 }),
        "CreateSession",
        session,
      );
      const newSessionPath = `/orgs/${ACME}/sessions/new`;
      renderConsole(newSessionPath, { transport });
      await type(
        await screen.findByRole("textbox", { name: "First message" }),
        "Build",
      );
      await click(screen.getByRole("button", { name: "Start session" }));
      const notice = await screen.findByText(INCOMPLETE_REPLY_MESSAGE);
      expect(notice.closest('[role="alert"]')).not.toBeNull();
      expect(window.location.pathname).toBe(newSessionPath);
      expect(
        (
          screen.getByRole("textbox", {
            name: "First message",
          }) as HTMLInputElement
        ).value,
      ).toBe("Build");
      expect(
        (
          screen.getByRole("button", {
            name: "Start session",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(false);
    },
  );
});

describe("new-session draft", () => {
  const newSessionPath = `/orgs/${ACME}/sessions/new`;
  const messageField = () =>
    screen.findByRole("textbox", { name: "First message" });
  const value = (element: HTMLElement) => (element as HTMLInputElement).value;
  const startButton = () =>
    screen.getByRole("button", { name: "Start session" }) as HTMLButtonElement;

  /** Changes the route the way the browser history does. */
  async function visit(path: string) {
    await act(async () => {
      window.history.pushState(null, "", path);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await settle();
  }

  async function back() {
    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    await settle();
  }

  test("keeps the draft across the credential setup link", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(newSessionPath, { transport });
    await type(await messageField(), "Clone the repository");
    await type(
      screen.getByRole("textbox", { name: "Label (optional)" }),
      "Fix",
    );
    await click(screen.getByRole("checkbox", { name: "GITHUB_TOKEN" }));
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    await click(
      await screen.findByRole("link", {
        name: "Add a credential in your settings",
      }),
    );
    expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
    await back();

    expect(window.location.pathname).toBe(newSessionPath);
    expect(value(await messageField())).toBe("Clone the repository");
    expect(
      value(screen.getByRole("textbox", { name: "Label (optional)" })),
    ).toBe("Fix");
    expect(
      screen.getByRole("combobox", { name: "Agent" }).textContent,
    ).toContain("OpenAI Codex");
    expect(
      screen
        .getByRole("checkbox", { name: "GITHUB_TOKEN" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
    expect(storedText()).not.toContain("Clone the repository");
  });

  test("keeps the draft across the secret setup link", async () => {
    // Globex has no session secret, so the form links to the settings.
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const path = `/orgs/${MOCK_IDS.globex}/sessions/new`;
    renderConsole(path, { transport });
    await type(await messageField(), "Clone the repository");
    await click(
      await screen.findByRole("link", { name: "Add one in your settings" }),
    );
    await back();

    expect(window.location.pathname).toBe(path);
    expect(value(await messageField())).toBe("Clone the repository");
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
  });

  test("keeps the runner profile, mode and model", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(newSessionPath, { transport });
    await type(await messageField(), "Build");
    const chosen: string[] = [];
    for (const name of ["Runner profile", "Mode", "Model"]) {
      await click(await screen.findByRole("combobox", { name }));
      const options = await screen.findAllByRole("option");
      const last = options[options.length - 1]!;
      chosen.push(last.textContent ?? "");
      await click(last);
    }
    await click(screen.getByRole("link", { name: "Settings" }));
    await visit(newSessionPath);

    expect(value(await messageField())).toBe("Build");
    for (const [index, name] of ["Runner profile", "Mode", "Model"].entries()) {
      expect(
        (await screen.findByRole("combobox", { name })).textContent,
      ).toContain(chosen[index]);
    }
    await click(startButton());
    await waitFor(() =>
      expect(window.location.pathname).not.toBe(newSessionPath),
    );
    const request = calls.find((call) => call.method === "CreateSession")!
      .input as { modeId: string; configOptions: unknown[] };
    expect(request.modeId).not.toBe("");
    expect(request.configOptions).toHaveLength(1);
  });

  test("keeps a separate draft for each organization", async () => {
    const globexPath = `/orgs/${MOCK_IDS.globex}/sessions/new`;
    renderConsole(newSessionPath);
    await type(await messageField(), "Only for Acme");
    await visit(globexPath);
    expect(value(await messageField())).toBe("");
    await type(await messageField(), "Only for Globex");
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("Only for Acme");
    await visit(globexPath);
    expect(value(await messageField())).toBe("Only for Globex");
  });

  test.each([
    ["another user signs in", { ...auth(), userId: "another-user" }],
    ["the user signs out", auth(false)],
  ])("does not show the draft after %s", async (_, next) => {
    window.history.replaceState(null, "", newSessionPath);
    const transport = createMockTransport({ agentStepMs: 5 });
    const queryClient = testQueryClient();
    const tree = (value: Auth) => (
      <AuthContextProvider value={value}>
        <Console
          config={config}
          transport={transport}
          queryClient={queryClient}
        />
      </AuthContextProvider>
    );
    const view = render(tree(auth()));
    await type(await messageField(), "Private prompt");
    await act(async () => view.rerender(tree(next)));
    await settle();
    if (!next.isAuthenticated) {
      await act(async () => view.rerender(tree(auth())));
    }
    expect(value(await messageField())).toBe("");
  });

  test("starts empty after the draft started a session", async () => {
    renderConsole(newSessionPath);
    await type(await messageField(), "Build");
    await click(startButton());
    await waitFor(() =>
      expect(window.location.pathname).not.toBe(newSessionPath),
    );
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("");
  });

  test.each(["succeeds", "fails"])(
    "does not offer a sent draft again while its creation runs, and after it %s",
    async (outcome) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "CreateSession") await held.promise;
          return base.unary(method, ...rest);
        },
      };
      renderConsole(newSessionPath, { transport });
      await type(await messageField(), "Build");
      await click(startButton());
      await click(screen.getByRole("link", { name: "Settings" }));
      await visit(newSessionPath);
      expect(value(await messageField())).toBe("");

      await act(async () => {
        if (outcome === "succeeds") held.resolve();
        else held.reject(new ConnectError("unavailable", Code.Unavailable));
      });
      await settle();
      await click(screen.getByRole("link", { name: "Settings" }));
      await visit(newSessionPath);
      expect(value(await messageField())).toBe(
        outcome === "succeeds" ? "" : "Build",
      );
    },
  );

  test("keeps a pending draft detached when the displayed runner is reselected", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") {
          return {
            ...(await base.unary(method, ...rest)),
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
            }),
          } as never;
        }
        if (method.name === "CreateSession") await held.promise;
        return base.unary(method, ...rest);
      },
    });
    renderConsole(newSessionPath, { transport });
    await type(await messageField(), "Build");
    const profile = await screen.findByRole("combobox", {
      name: "Runner profile",
    });
    expect(profile.textContent).toContain("Linux 4 vCPU");
    await click(startButton());
    const pendingStart = screen.getByRole<HTMLButtonElement>("button", {
      name: "Starting session…",
    });
    expect(pendingStart.disabled).toBe(false);
    expect(pendingStart.getAttribute("aria-disabled")).toBe("true");

    await choose(profile, "Linux 4 vCPU");
    await click(
      await screen.findByRole("link", { name: "Add one in your settings" }),
    );
    expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
    await back();
    expect(window.location.pathname).toBe(newSessionPath);
    expect(value(await messageField())).toBe("");

    await click(startButton());
    expect(
      calls.filter((call) => call.method === "CreateSession"),
    ).toHaveLength(1);
    await act(async () => held.resolve());
    await settle();
  });

  test.each(["fails", "returns without a session"])(
    "restores the submitted draft in the reopened untouched form when the request %s",
    async (outcome) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "ListSessionSecrets") {
            return {
              ...(await base.unary(method, ...rest)),
              message: create(ListSessionSecretsResponseSchema, {
                secrets: [],
              }),
            } as never;
          }
          if (method.name === "CreateSession") {
            await held.promise;
            if (outcome === "fails") {
              throw new ConnectError("invalid_argument", Code.InvalidArgument);
            }
            const response = await base.unary(method, ...rest);
            return {
              ...response,
              message: { ...(response.message as object), session: undefined },
            } as never;
          }
          return base.unary(method, ...rest);
        },
      };
      renderConsole(newSessionPath, { transport });
      await type(await messageField(), "Build");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Plan",
      );
      await click(startButton());
      await click(
        await screen.findByRole("link", {
          name: "Add one in your settings",
        }),
      );
      expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
      await back();
      expect(window.location.pathname).toBe(newSessionPath);
      expect(value(await messageField())).toBe("");

      await act(async () => {
        if (outcome === "fails") {
          held.reject(
            new ConnectError("invalid_argument", Code.InvalidArgument),
          );
        } else {
          held.resolve();
        }
      });
      await settle();
      expect(value(await messageField())).toBe("Build");
      expect(
        screen.getByRole("combobox", { name: "Mode" }).textContent,
      ).toContain("Plan");
    },
  );

  test("keeps a newer draft when an earlier creation fails", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(newSessionPath, { transport });
    await type(await messageField(), "Sent");
    await click(startButton());
    await type(await messageField(), "Typed later");
    await click(screen.getByRole("link", { name: "Settings" }));
    await act(async () =>
      held.reject(new ConnectError("unavailable", Code.Unavailable)),
    );
    await settle();
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("Typed later");
  });

  test.each([
    ["older first", 0, 1],
    ["newer first", 1, 0],
  ])(
    "restores the newest failed submission when failures settle %s",
    async (_, firstFailure, secondFailure) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = [holdResponse(), holdResponse()];
      let attempts = 0;
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "CreateSession") {
            const reply = held[attempts++];
            if (reply === undefined) {
              throw new Error("unexpected CreateSession");
            }
            await reply.promise;
          }
          return base.unary(method, ...rest);
        },
      };
      const labelField = () =>
        screen.getByRole("textbox", { name: "Label (optional)" });
      renderConsole(newSessionPath, { transport });

      await type(await messageField(), "First prompt");
      await type(labelField(), "First label");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Plan",
      );
      await click(startButton());
      await click(screen.getByRole("link", { name: "Settings" }));
      await back();

      expect(value(await messageField())).toBe("");
      await type(await messageField(), "Second prompt");
      await type(labelField(), "Second label");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Default",
      );
      await click(startButton());
      await click(screen.getByRole("link", { name: "Settings" }));
      await back();
      expect(value(await messageField())).toBe("");

      const invalid = new ConnectError(
        "invalid_argument",
        Code.InvalidArgument,
      );
      await act(async () => held[firstFailure]!.reject(invalid));
      await settle();
      await act(async () => held[secondFailure]!.reject(invalid));
      await settle();

      await click(screen.getByRole("link", { name: "Settings" }));
      await back();
      expect(value(await messageField())).toBe("Second prompt");
      expect(value(labelField())).toBe("Second label");
      expect(
        (await screen.findByRole("combobox", { name: "Mode" })).textContent,
      ).toContain("Default");
    },
  );

  /** A console whose `CreateSession` reply waits for the test. */
  function renderHeldCreation() {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held.promise;
        return base.unary(method, ...rest);
      },
    });
    renderConsole(newSessionPath, { transport });
    return { ...held, calls };
  }

  test("keeps a pending draft detached after an edit and undo", async () => {
    const held = renderHeldCreation();
    const creations = () =>
      held.calls.filter((call) => call.method === "CreateSession");
    const message = await messageField();
    await type(message, "Build");
    await click(startButton());
    expect(creations()).toHaveLength(1);
    await type(message, "Build!");
    expect(value(message)).toBe("Build!");
    await type(message, "Build");
    expect(value(message)).toBe("Build");

    await click(screen.getByRole("link", { name: "Settings" }));
    expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
    await visit(newSessionPath);
    const reopened = await messageField();
    await click(startButton());
    expect(creations()).toHaveLength(1);
    expect(value(reopened)).toBe("");
    expect(await screen.findByText("Enter the first message.")).toBeTruthy();

    await act(async () => {
      held.reject(new ConnectError("unavailable", Code.Unavailable));
    });
    await waitFor(() => expect(value(reopened)).toBe("Build"));
  });

  test("keeps a newer draft with the sent text when an earlier creation succeeds", async () => {
    const held = renderHeldCreation();
    await type(await messageField(), "Build");
    await click(startButton());
    await click(screen.getByRole("link", { name: "Settings" }));
    await visit(newSessionPath);
    await type(await messageField(), "Build");
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    await act(async () => held.resolve());
    await settle();
    await click(screen.getByRole("link", { name: "Settings" }));
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("Build");
    expect(
      screen.getByRole("combobox", { name: "Agent" }).textContent,
    ).toContain("OpenAI Codex");
  });

  test("drops the sent text that the submitting form stored again", async () => {
    const held = renderHeldCreation();
    await type(await messageField(), "Build");
    await click(startButton());
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    await click(screen.getByRole("link", { name: "Settings" }));

    await act(async () => held.resolve());
    await settle();
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("");
  });

  test("waits for the secrets before it starts a restored selection", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let held: ReturnType<typeof holdResponse> | undefined;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") await held?.promise;
        return base.unary(method, ...rest);
      },
    });
    const queryClient = testQueryClient();
    renderConsole(newSessionPath, { transport, queryClient });
    await type(await messageField(), "Build");
    await click(screen.getByRole("checkbox", { name: "GITHUB_TOKEN" }));
    await click(screen.getByRole("link", { name: "Settings" }));
    // A long visit of the settings can drop the cached list.
    held = holdResponse();
    await act(async () => {
      queryClient.removeQueries();
    });
    await visit(newSessionPath);
    await messageField();
    await settle();
    expect(startButton().disabled).toBe(true);

    await act(async () => held!.resolve());
    await waitFor(() => expect(startButton().disabled).toBe(false));
    await click(startButton());
    await waitFor(() =>
      expect(window.location.pathname).not.toBe(newSessionPath),
    );
    const request = calls.find((call) => call.method === "CreateSession")!
      .input as { sessionSecretIds: string[] };
    expect(request.sessionSecretIds).toHaveLength(1);
  });

  test("waits for both cached selections to refresh before starting a restored draft", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const options = holdResponse();
    const secrets = holdResponse();
    let refreshing = false;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (refreshing && method.name === "GetAgentOptions") {
          await options.promise;
          return {
            ...(await base.unary(method, ...rest)),
            message: create(GetAgentOptionsResponseSchema),
          } as never;
        }
        if (refreshing && method.name === "ListSessionSecrets") {
          await secrets.promise;
          return {
            ...(await base.unary(method, ...rest)),
            message: create(ListSessionSecretsResponseSchema),
          } as never;
        }
        return base.unary(method, ...rest);
      },
    });
    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    renderConsole(newSessionPath, {
      transport,
      queryClient: createQueryClient(),
    });
    await type(await messageField(), "Build");
    await choose(await screen.findByRole("combobox", { name: "Mode" }), "Plan");
    await click(screen.getByRole("checkbox", { name: "GITHUB_TOKEN" }));
    await click(screen.getByRole("link", { name: "Settings" }));
    now += QUERY_STALE_TIME_MS + 1;
    refreshing = true;
    await back();

    expect(screen.getByRole("combobox", { name: "Mode" }).textContent).toBe(
      "Plan",
    );
    expect(
      screen
        .getByRole("checkbox", { name: "GITHUB_TOKEN" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(startButton().disabled).toBe(true);

    await act(async () => options.resolve());
    await waitFor(() =>
      expect(screen.queryByRole("combobox", { name: "Mode" })).toBeNull(),
    );
    expect(startButton().disabled).toBe(true);
    await act(async () => {
      fireEvent.submit(startButton().closest("form")!);
    });
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);

    await act(async () => secrets.resolve());
    await waitFor(() => expect(startButton().disabled).toBe(false));
    expect(screen.queryByRole("checkbox", { name: "GITHUB_TOKEN" })).toBeNull();
    await click(startButton());
    expect(
      calls.find((call) => call.method === "CreateSession")?.input,
    ).toEqual(
      expect.objectContaining({
        firstMessage: "Build",
        modeId: "",
        sessionSecretIds: [],
      }),
    );
  });

  test("waits for a pending agent option check before it starts a restored selection", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    let holdingOptions = false;
    let interceptCreation = true;
    const optionsResponse = (selected: boolean) =>
      create(GetAgentOptionsResponseSchema, {
        availableModes: [
          create(SessionModeSchema, {
            modeId: selected ? "view" : "default",
            name: selected ? "View" : "Default",
            description: selected ? "View the workspace" : "Ask before edits",
          }),
        ],
        configOptions: [
          create(ConfigOptionSchema, {
            configOptionId: "model",
            name: "Model",
            category: ConfigOptionCategory.MODEL,
            values: [
              create(ConfigOptionValueSchema, {
                valueId: selected ? "a" : "b",
                name: selected ? "Option A" : "Option B",
              }),
            ],
          }),
        ],
      });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") {
          return {
            ...(await base.unary(method, ...rest)),
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
            }),
          } as never;
        }
        if (method.name === "GetAgentOptions") {
          if (holdingOptions) await held.promise;
          return {
            ...(await base.unary(method, ...rest)),
            message: optionsResponse(!holdingOptions),
          } as never;
        }
        if (method.name === "CreateSession" && interceptCreation) {
          throw new ConnectError(
            "unexpected early start",
            Code.FailedPrecondition,
          );
        }
        return base.unary(method, ...rest);
      },
    });
    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    renderConsole(newSessionPath, {
      transport,
      queryClient: createQueryClient(),
    });
    await type(await messageField(), "Build");
    await choose(await screen.findByRole("combobox", { name: "Mode" }), "View");
    await choose(screen.getByRole("combobox", { name: "Model" }), "Option A");
    await click(
      await screen.findByRole("link", { name: "Add one in your settings" }),
    );
    now += QUERY_STALE_TIME_MS + 1;
    holdingOptions = true;
    await back();

    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "GetAgentOptions"),
      ).toHaveLength(2),
    );
    expect(screen.getByRole("combobox", { name: "Mode" }).textContent).toBe(
      "View",
    );
    expect(screen.getByRole("combobox", { name: "Model" }).textContent).toBe(
      "Option A",
    );
    expect(startButton().disabled).toBe(true);
    await click(startButton());
    await act(async () => {
      fireEvent.submit(startButton().closest("form")!);
    });
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);

    await act(async () => held.resolve());
    await waitFor(() => expect(startButton().disabled).toBe(false));
    expect(screen.getByRole("combobox", { name: "Mode" }).textContent).toBe(
      "Agent default",
    );
    expect(screen.getByRole("combobox", { name: "Model" }).textContent).toBe(
      "Agent default model",
    );

    interceptCreation = false;
    await click(startButton());
    await waitFor(() =>
      expect(calls.some((call) => call.method === "CreateSession")).toBe(true),
    );
    expect(
      calls.find((call) => call.method === "CreateSession")!.input,
    ).toEqual(expect.objectContaining({ modeId: "", configOptions: [] }));
  });

  test("applies agent defaults after a restored draft fails its options check", async () => {
    const optionsResponse = () =>
      create(GetAgentOptionsResponseSchema, {
        availableModes: [
          create(SessionModeSchema, {
            modeId: "plan",
            name: "Plan",
            description: "Plan the work",
          }),
        ],
        configOptions: [
          create(ConfigOptionSchema, {
            configOptionId: "model",
            name: "Model",
            category: ConfigOptionCategory.MODEL,
            values: [
              create(ConfigOptionValueSchema, {
                valueId: "large",
                name: "Large",
              }),
            ],
          }),
        ],
      });
    const makeTransport = () => {
      const base = createMockTransport({ agentStepMs: 5 });
      let failOptions = false;
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name === "ListSessionSecrets") {
            return {
              ...(await base.unary(method, ...rest)),
              message: create(ListSessionSecretsResponseSchema, {
                secrets: [],
              }),
            } as never;
          }
          if (method.name === "GetAgentOptions") {
            if (failOptions) {
              throw new ConnectError(
                "agent options unavailable",
                Code.Internal,
              );
            }
            return {
              ...(await base.unary(method, ...rest)),
              message: optionsResponse(),
            } as never;
          }
          return base.unary(method, ...rest);
        },
      });
      return {
        transport,
        calls,
        fail: () => {
          failOptions = true;
        },
      };
    };
    const creationInput = (calls: { method: string; input: unknown }[]) => {
      const call = calls.find((call) => call.method === "CreateSession");
      expect(call).toBeDefined();
      return call!.input as {
        firstMessage: string;
        modeId: string;
        configOptions: unknown[];
      };
    };

    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    const restored = makeTransport();
    renderConsole(newSessionPath, {
      transport: restored.transport,
      queryClient: createQueryClient(),
    });
    await type(await messageField(), "Build");
    await choose(await screen.findByRole("combobox", { name: "Mode" }), "Plan");
    await choose(screen.getByRole("combobox", { name: "Model" }), "Large");
    await click(
      await screen.findByRole("link", { name: "Add one in your settings" }),
    );
    now += QUERY_STALE_TIME_MS + 1;
    restored.fail();
    await back();
    await screen.findByText(/Could not load agent options/);
    await screen.findByRole("button", { name: "Try again" });
    await waitFor(() => expect(startButton().disabled).toBe(false));
    await click(startButton());
    await waitFor(() =>
      expect(
        restored.calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(1),
    );
    const restoredInput = creationInput(restored.calls);

    cleanup();
    const fresh = makeTransport();
    fresh.fail();
    renderConsole(newSessionPath, {
      transport: fresh.transport,
      queryClient: createQueryClient(),
    });
    await type(await messageField(), "Build");
    await screen.findByText(/Could not load agent options/);
    await screen.findByRole("button", { name: "Try again" });
    await waitFor(() => expect(startButton().disabled).toBe(false));
    await click(startButton());
    await waitFor(() =>
      expect(
        fresh.calls.filter((call) => call.method === "CreateSession"),
      ).toHaveLength(1),
    );
    const freshInput = creationInput(fresh.calls);

    expect(restoredInput).toEqual(
      expect.objectContaining({
        firstMessage: freshInput.firstMessage,
        modeId: freshInput.modeId,
        configOptions: freshInput.configOptions,
      }),
    );
    expect(restoredInput).toEqual(
      expect.objectContaining({
        firstMessage: "Build",
        modeId: "",
        configOptions: [],
      }),
    );
  });
});

describe("session creation retry identity", () => {
  const UUID_V7 =
    /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
  const forms = [
    {
      form: "new-session",
      path: `/orgs/${ACME}/sessions/new`,
      method: "CreateSession",
      field: "First message",
      button: "Start session",
    },
    {
      form: "restart",
      path: `/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`,
      method: "RestartSessionFromTranscript",
      field: "First message of the new session",
      button: "Start new session from transcript",
    },
  ];

  test.each(
    forms.flatMap((form) => [
      { ...form, failure: "is unavailable" },
      { ...form, failure: "lacks the session" },
    ]),
  )(
    "the $form form keeps the request ID while the reply $failure",
    async ({ path, method, field, button, failure }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      let failing = true;
      const failingTransport: Transport =
        failure === "is unavailable"
          ? {
              ...base,
              async unary(descriptor, ...rest) {
                if (descriptor.name === method && failing) {
                  throw new ConnectError("unavailable", Code.Unavailable);
                }
                return base.unary(descriptor, ...rest);
              },
            }
          : {
              ...base,
              async unary(descriptor, ...rest) {
                const response = await base.unary(descriptor, ...rest);
                if (descriptor.name !== method || !failing) return response;
                return {
                  ...response,
                  message: {
                    ...(response.message as object),
                    session: undefined,
                  },
                } as never;
              },
            };
      const { transport, calls } = recording(failingTransport);
      const requests = () =>
        calls
          .filter((call) => call.method === method)
          .map((call) => call.input as { clientRequestId: string });
      const submit = async (message: string) => {
        const sent = requests().length;
        const textbox = await screen.findByRole("textbox", { name: field });
        await type(textbox, message);
        const start = screen.getByRole("button", {
          name: button,
        }) as HTMLButtonElement;
        await waitFor(() => expect(start.disabled).toBe(false));
        await click(start);
        await waitFor(() => expect(requests()).toHaveLength(sent + 1));
        await settle();
      };

      renderConsole(path, { transport });
      await submit("Continue");
      await submit("Continue");
      // A changed draft is another action; the first draft keeps its ID.
      await submit("Continue with the tests");
      await submit("Continue");
      // A newly opened form is a new action, even with the same values.
      cleanup();
      failing = false;
      renderConsole(path, { transport });
      await submit("Continue");
      await waitFor(() => expect(window.location.pathname).not.toBe(path));

      const ids = requests().map((request) => request.clientRequestId);
      expect(ids).toHaveLength(5);
      for (const id of ids) expect(id).toMatch(UUID_V7);
      const [first, retry, changed, reverted, fresh] = ids;
      expect(retry).toBe(first);
      expect(changed).not.toBe(first);
      expect(reverted).toBe(first);
      expect(fresh).not.toBe(first);
      expect(fresh).not.toBe(changed);
    },
  );

  test("keeps the request ID when refreshed agent options arrive in a different order", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let reversed = false;
    const transported: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") {
          throw new ConnectError("local failure", Code.Internal);
        }
        const response = await base.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          return {
            ...response,
            message: create(ListRunnerProfilesResponseSchema, {
              profiles: [
                create(RunnerProfileSchema, {
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  name: "Linux 4 vCPU",
                  guestOs: GuestOs.LINUX,
                  vcpuCount: 4,
                  memoryMib: 8192n,
                  diskGib: 64n,
                  allowed: true,
                  selectable: true,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "credential-1",
                  scope: CredentialScope.ORGANIZATION,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.API_KEY,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
          const options = [
            create(ConfigOptionSchema, {
              configOptionId: "main",
              name: "Main model",
              category: ConfigOptionCategory.MODEL,
              values: [
                create(ConfigOptionValueSchema, {
                  valueId: "small",
                  name: "Small",
                }),
                create(ConfigOptionValueSchema, {
                  valueId: "large",
                  name: "Large",
                }),
              ],
            }),
            create(ConfigOptionSchema, {
              configOptionId: "review",
              name: "Review model",
              category: ConfigOptionCategory.MODEL,
              values: [
                create(ConfigOptionValueSchema, {
                  valueId: "small",
                  name: "Small",
                }),
                create(ConfigOptionValueSchema, {
                  valueId: "large",
                  name: "Large",
                }),
              ],
            }),
          ];
          return {
            ...response,
            message: create(GetAgentOptionsResponseSchema, {
              availableModes: [],
              configOptions: reversed ? options.reverse() : options,
            }),
          } as never;
        }
        return response;
      },
    };
    const { transport, calls } = recording(transported);
    const requests = () =>
      calls
        .filter((call) => call.method === "CreateSession")
        .map(
          (call) =>
            call.input as {
              clientRequestId: string;
              configOptions: { configOptionId: string; valueId: string }[];
            },
        );
    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    const queryClient = createQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Continue",
    );
    await choose(
      await screen.findByRole("combobox", { name: "Main model" }),
      "Small",
    );
    await choose(
      screen.getByRole("combobox", { name: "Review model" }),
      "Large",
    );
    const submit = async () => {
      const sent = requests().length;
      const start = screen.getByRole<HTMLButtonElement>("button", {
        name: "Start session",
      });
      await waitFor(() => expect(start.disabled).toBe(false));
      await click(start);
      await waitFor(() => expect(requests()).toHaveLength(sent + 1));
      await settle();
    };
    await submit();
    await submit();

    now += QUERY_STALE_TIME_MS + 1;
    reversed = true;
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "GetAgentOptions"),
      ).toHaveLength(2),
    );
    await waitFor(() => {
      const main = screen.getByText("Main model");
      const review = screen.getByText("Review model");
      expect(
        review.compareDocumentPosition(main) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });
    await settle();
    await submit();

    expect(requests()).toHaveLength(3);
    for (const request of requests()) {
      expect(request.clientRequestId).toMatch(UUID_V7);
      expect(
        request.configOptions.map(({ configOptionId, valueId }) => [
          configOptionId,
          valueId,
        ]),
      ).toEqual([
        ["main", "small"],
        ["review", "large"],
      ]);
    }
    const [first, retry, afterRefresh] = requests();
    expect(retry.clientRequestId).toBe(first.clientRequestId);
    expect(afterRefresh.clientRequestId).toBe(first.clientRequestId);
  });
});

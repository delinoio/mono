// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  type TransportHandlers,
} from "@delino/byoa-protocol/transport";
import {
  AccountKind,
  Agent,
  AgentCapability,
  InstallState,
  LoginState,
} from "@delino/byoa-protocol/v1/agent_pb";
import { RunOutcome, ToolKind } from "@delino/byoa-protocol/v1/run_pb";
import {
  type ClientMessage,
  ErrorCode,
  type ServerMessage,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";
import { type ByoaError, RunStatus } from "@delino/byoa-react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import koMessages from "../i18n/messages/ko.json";
import source from "../i18n/messages/en.json";
import { I18nProvider } from "./i18n.ts";
import { setBackend } from "./ipc.ts";
import { createQueryClient } from "./queries.ts";
import {
  createByoaMessages,
  LocalAgentsWorkspace,
} from "./screens/local-agents.tsx";
import { FakeBackend } from "./testing/fake-backend.ts";
import { WorkspaceProvider } from "./workspace-context.tsx";

afterEach(cleanup);

class FakeByoaTransport implements Transport {
  connections = 0;
  closes = 0;
  readonly cancelledTargets: string[] = [];
  #handlers: TransportHandlers | undefined;
  #activeRunId: string | undefined;

  connect = async (handlers: TransportHandlers) => {
    this.connections++;
    this.#handlers = handlers;
    return {
      send: async (message: ClientMessage) => {
        queueMicrotask(() => this.#handle(message));
      },
      close: async () => {
        this.closes++;
        if (this.#handlers === handlers) {
          this.#handlers = undefined;
          handlers.onClose(TransportCloseReason.Closed);
        }
      },
    };
  };

  #handle(message: ClientMessage) {
    switch (message.request.case) {
      case "hello":
        this.#send(message.id, {
          case: "hello",
          value: { protocolVersion: { major: 1 } },
        });
        break;
      case "listAgents":
        this.#send(message.id, {
          case: "listAgents",
          value: {
            agents: [
              {
                agent: Agent.CODEX,
                installState: InstallState.INSTALLED,
                version: "1.0.0",
                minimumVersion: "1.0.0",
                loginState: LoginState.LOGGED_IN,
                account: { kind: AccountKind.SUBSCRIPTION },
                capabilities: [
                  AgentCapability.PERMISSION_REQUESTS,
                  AgentCapability.RESUME_SESSION,
                ],
              },
            ],
          },
        });
        break;
      case "startRun":
        this.#activeRunId = message.id;
        this.#send(message.id, {
          case: "runEvent",
          value: {
            sequence: 1,
            event: {
              case: "started",
              value: { sessionId: "sess-1", model: "gpt-5" },
            },
          },
        });
        break;
      case "cancel":
        this.cancelledTargets.push(message.request.value.targetId);
        this.#send(message.id, { case: "cancel", value: {} });
        this.#send(message.request.value.targetId, {
          case: "error",
          value: { code: ErrorCode.CANCELLED, message: "" },
        });
        break;
    }
  }

  finishRun() {
    if (!this.#activeRunId) return;
    const id = this.#activeRunId;
    this.#activeRunId = undefined;
    this.#send(id, {
      case: "run",
      value: { outcome: RunOutcome.COMPLETED },
    });
  }

  #send(
    requestId: string,
    message: NonNullable<
      MessageInitShape<typeof ServerMessageSchema>["message"]
    >,
  ) {
    this.#handlers?.onMessage(
      create(ServerMessageSchema, { requestId, message }) as ServerMessage,
    );
  }
}

test("disables allowed folder changes and defers provider replacement while a local run is active", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: false, session: null }))
    .on("byoa_dirs_read", () => ["/repo/one"]);
  setBackend(backend);

  const queryClient = createQueryClient();
  const transport = new FakeByoaTransport();

  render(
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <QueryClientProvider client={queryClient}>
        <WorkspaceProvider>
          <LocalAgentsWorkspace transport={transport} />
        </WorkspaceProvider>
      </QueryClientProvider>
    </I18nProvider>,
  );

  // Wait for folder list and agent list to load.
  await screen.findAllByText("/repo/one");
  const codexRadio = await screen.findByRole("radio", { name: "Codex" });
  const connectionsBeforeRun = transport.connections;
  const closesBeforeRun = transport.closes;

  const addButton = screen.getByRole<HTMLButtonElement>("button", {
    name: /\+ Add folder/,
  });
  const removeButton = screen.getByRole<HTMLButtonElement>("button", {
    name: "Remove",
  });
  expect(addButton.disabled).toBe(false);
  expect(removeButton.disabled).toBe(false);

  // Start a local run.
  fireEvent.click(codexRadio);
  const promptField = screen.getByLabelText("Message");
  fireEvent.input(promptField, { target: { value: "Check build" } });
  fireEvent.click(screen.getByRole("button", { name: "Run locally" }));

  // While the run is active, folder controls are disabled.
  await screen.findByText("Codex is working");
  await waitFor(() => {
    expect(addButton.disabled).toBe(true);
    expect(removeButton.disabled).toBe(true);
  });

  // Even if the allowed folders query updates mid-run, the provider is NOT
  // unmounted and the active run is NOT cancelled.
  act(() => {
    queryClient.setQueryData(["byoa-allowed-dirs"], ["/repo/one", "/repo/two"]);
  });
  await screen.findByText("/repo/two");
  expect(transport.connections).toBe(connectionsBeforeRun);
  expect(transport.closes).toBe(closesBeforeRun);
  expect(transport.cancelledTargets).toEqual([]);

  // Once the run finishes, controls re-enable and the deferred provider swap
  // applies for subsequent runs.
  act(() => {
    transport.finishRun();
  });
  await waitFor(() => {
    expect(addButton.disabled).toBe(false);
    expect(transport.connections).toBe(connectionsBeforeRun + 1);
  });
  expect(transport.cancelledTargets).toEqual([]);
});

test("passes localized BYOA messages derived from the selected language catalog", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: false, session: null }))
    .on("byoa_dirs_read", () => ["/repo/one"]);
  setBackend(backend);

  const transport = new FakeByoaTransport();
  render(
    <I18nProvider initial={{ lang: "ko", messages: koMessages }}>
      <QueryClientProvider client={createQueryClient()}>
        <WorkspaceProvider>
          <LocalAgentsWorkspace transport={transport} />
        </WorkspaceProvider>
      </QueryClientProvider>
    </I18nProvider>,
  );

  // AgentSetup receives localized setup title and subscription status from ko.json.
  expect(
    await screen.findByText(koMessages["byoa.msg.setupTitle"]),
  ).toBeTruthy();
  expect(
    await screen.findByText(koMessages["byoa.msg.agentStatus.subscription"]),
  ).toBeTruthy();

  // Start a run and verify RunView shows the localized running status.
  fireEvent.click(await screen.findByRole("radio", { name: "Codex" }));
  fireEvent.input(screen.getByLabelText(koMessages["chat.composer.label"]), {
    target: { value: "Check build" },
  });
  fireEvent.click(
    screen.getByRole("button", { name: koMessages["byoa.run.start"] }),
  );
  expect(await screen.findByText("Codex 작업 중")).toBeTruthy();

  // Verify permission explanations and logout warnings are also localized.
  const messages = createByoaMessages(
    (key, values) =>
      Object.entries(values ?? {}).reduce(
        (text, [name, value]) => text.replaceAll(`{${name}}`, String(value)),
        koMessages[key],
      ),
    "ko",
  );
  expect(messages.permissionTitle("Codex", ToolKind.EXECUTE)).toBe(
    "Codex이(가) 명령을 실행하려고 합니다",
  );
  // The BYOA command reports a login or logout that is active in this
  // connection, so the message names the agent and no other window.
  expect(
    messages.loginError(
      { code: ErrorCode.LOGIN_IN_PROGRESS } as ByoaError,
      "Codex",
    ),
  ).toBe(
    "Codex의 로그인 또는 로그아웃이 이미 진행 중입니다. 먼저 완료하거나 취소하세요.",
  );
  expect(messages.logOutHint("Codex")).toBe(
    "여기에서 로그아웃하면 터미널과 다른 앱에서도 Codex 계정이 함께 로그아웃됩니다.",
  );
  expect(messages.workingDirectoryOutsideRun).toBe(
    koMessages["byoa.msg.workingDirectoryOutsideRun"],
  );
  expect(
    messages.runStatus(RunStatus.WaitingForPermission, "Codex", undefined),
  ).toBe(koMessages["byoa.msg.runStatus.waitingForPermission"]);
});

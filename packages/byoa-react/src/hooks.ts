// SPDX-License-Identifier: Apache-2.0
import type { Agent, LoginMethod } from "@delino/byoa-protocol/v1/agent_pb";
import { PermissionMode } from "@delino/byoa-protocol/v1/run_pb";
import { ErrorCode } from "@delino/byoa-protocol/v1/wire_pb";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { type AgentView, agentView } from "./agents.ts";
import {
  type ByoaClient,
  type ByoaError,
  type ConnectionStatus,
  type LoginAttempt,
  toByoaError,
} from "./client.ts";
import { useByoa, useClientState } from "./provider.tsx";
import {
  applyRunEvent,
  finishRun,
  idleRun,
  isActive,
  type RunState,
  RunStatus,
  statusOfOutcome,
} from "./run-state.ts";

export interface AgentsResult {
  connection: ConnectionStatus;
  /** Undefined until the first answer. */
  agents: readonly AgentView[] | undefined;
  refreshing: boolean;
  error: ByoaError | undefined;
  /** Reads the agents again, and opens the connection when it ended. */
  refresh: () => void;
}

/** The agents on the machine of the user. */
export function useAgents(): AgentsResult {
  const { client } = useByoa();
  const { connection, agents, logins, refreshing, refreshError } =
    useClientState();
  const views = useMemo(
    () => agents?.map((status) => agentView(status, logins.has(status.agent))),
    [agents, logins],
  );
  const refresh = useCallback(() => void client.refresh(), [client]);
  return {
    connection,
    agents: views,
    refreshing,
    error: refreshError,
    refresh,
  };
}

export interface LoginResult {
  /** Undefined when no login is active. */
  attempt: LoginAttempt | undefined;
  /** The error of the last login or logout. */
  error: ByoaError | undefined;
  loggingOut: boolean;
  logIn: (method: LoginMethod) => void;
  cancel: () => void;
  /** Logs the agent out for all programs. Warn the user before you call it. */
  logOut: () => void;
}

/** The login of one agent. */
export function useLogin(agent: Agent): LoginResult {
  const { client } = useByoa();
  const { logins, loginErrors, logouts } = useClientState();
  return {
    attempt: logins.get(agent),
    error: loginErrors.get(agent),
    loggingOut: logouts.has(agent),
    logIn: useCallback(
      (method) => void client.login(agent, method),
      [client, agent],
    ),
    cancel: useCallback(() => client.cancelLogin(agent), [client, agent]),
    logOut: useCallback(() => void client.logout(agent), [client, agent]),
  };
}

export interface RunRequest {
  agent: Agent;
  prompt: string;
  /** An absolute path in a directory that the application permitted. */
  workingDirectory: string;
  /** Continues a session. The default starts a new one. */
  sessionId?: string;
  /** The default is the default model of the agent. */
  model?: string;
  /**
   * Lets the agent act without asking. The Rust code of the application must
   * permit it.
   */
  autoApprove?: boolean;
}

export interface RunResult extends RunState {
  /** The request of the current or last run. */
  request: RunRequest | undefined;
  /** Starts a run. It has no effect while a run is active. */
  start: (request: RunRequest) => void;
  /** Stops the active run. */
  cancel: () => void;
  answer: (permissionId: string, optionId: string) => void;
}

/** One run at a time. A run is cancelled when the component unmounts. */
export function useRun(): RunResult {
  const { client } = useByoa();
  const [state, setState] = useState(idleRun);
  const [request, setRequest] = useState<RunRequest>();
  const active = useRef<ActiveRun>(undefined);

  const start = useCallback(
    (next: RunRequest) => {
      if (active.current) return;
      const run = new ActiveRun(client, (update) => {
        if (active.current === run) setState(update);
      });
      active.current = run;
      setRequest(next);
      setState({ ...idleRun, status: RunStatus.Starting });
      void run.start(next).then((end) => {
        if (active.current !== run) return;
        active.current = undefined;
        setState(end);
      });
    },
    [client],
  );
  const cancel = useCallback(() => active.current?.cancel(), []);
  const answer = useCallback(
    (permissionId: string, optionId: string) =>
      active.current?.answer(permissionId, optionId),
    [],
  );
  useEffect(
    () => () => {
      active.current?.cancel();
      active.current = undefined;
      // The provider got another client, or React checks the effects.
      setState((state) =>
        isActive(state.status) ? finishRun(state, RunStatus.Cancelled) : state,
      );
    },
    [client],
  );
  return { ...state, request, start, cancel, answer };
}

class ActiveRun {
  readonly #client: ByoaClient;
  readonly #update: (update: (state: RunState) => RunState) => void;
  #id: string | undefined;
  #cancelled = false;

  constructor(
    client: ByoaClient,
    update: (update: (state: RunState) => RunState) => void,
  ) {
    this.#client = client;
    this.#update = update;
  }

  /** Resolves with the last change of the state. */
  async start(request: RunRequest): Promise<(state: RunState) => RunState> {
    try {
      const { outcome } = await this.#client.run(
        {
          agent: request.agent,
          prompt: request.prompt,
          workingDirectory: request.workingDirectory,
          sessionId: request.sessionId ?? "",
          model: request.model ?? "",
          permissionMode: request.autoApprove
            ? PermissionMode.AUTO_APPROVE
            : PermissionMode.ASK,
        },
        (event) => this.#update((state) => applyRunEvent(state, event)),
        (id) => {
          this.#id = id;
          // The client sends the request after this call.
          if (this.#cancelled) queueMicrotask(() => this.#client.cancel(id));
        },
      );
      return (state) => finishRun(state, statusOfOutcome(outcome));
    } catch (error) {
      const failure = toByoaError(error);
      return (state) =>
        failure.code === ErrorCode.CANCELLED
          ? finishRun(state, RunStatus.Cancelled)
          : finishRun(state, RunStatus.Failed, failure);
    }
  }

  cancel() {
    if (this.#cancelled) return;
    this.#cancelled = true;
    // Without an open connection, the run has no ID yet.
    if (this.#id !== undefined) this.#client.cancel(this.#id);
  }

  answer(permissionId: string, optionId: string) {
    if (this.#id === undefined) return;
    // The request can close before the answer arrives. `permissionResolved`
    // then removes it, so the error needs no reaction.
    this.#client
      .request(
        {
          case: "answerPermission",
          value: {
            runId: this.#id,
            permissionRequestId: permissionId,
            optionId,
          },
        },
        "answerPermission",
      )
      .catch(() => {});
  }
}

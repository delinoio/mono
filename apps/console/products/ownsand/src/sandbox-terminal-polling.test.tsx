// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type GetSandboxResponse,
  type ListSandboxesResponse,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, waitFor } from "@testing-library/react";
import { POLL_INTERVAL_MS } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, TEST_SETUP_MS } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

/** Each terminal-recovery case awaits five request counts in series. */
const TERMINAL_RECOVERY_TIMEOUT_MS = 5 * WAIT.timeout + TEST_SETUP_MS;

/** Each transient-recovery case awaits three request counts in series. */
const TRANSIENT_RECOVERY_TIMEOUT_MS = 3 * WAIT.timeout + TEST_SETUP_MS;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

/**
 * Serves a settling (`CREATING`) sandbox from `rpc` and counts its requests.
 * While `state.code` is set, the request fails with that code instead.
 */
function settlingTransport(rpc: "GetSandbox" | "ListSandboxes") {
  const mock = createMockTransport();
  const state = { calls: 0, code: undefined as Code | undefined };
  const transport: Transport = {
    ...mock,
    async unary(m, ...rest) {
      if (m.name !== rpc) return mock.unary(m, ...rest);
      state.calls += 1;
      if (state.code !== undefined) {
        throw new ConnectError("the read failed", state.code);
      }
      const response = await mock.unary(m, ...rest);
      if (rpc === "GetSandbox") {
        const { sandbox } = response.message as GetSandboxResponse;
        sandbox!.state = SandboxState.CREATING;
      } else {
        const { sandboxes } = response.message as ListSandboxesResponse;
        sandboxes[0]!.state = SandboxState.CREATING;
      }
      return response;
    },
  };
  return { transport, state };
}

const advance = (ms: number) =>
  act(async () => {
    rs.advanceTimersByTime(ms);
  });

const TERMINAL_CODES = [
  Code.NotFound,
  Code.PermissionDenied,
  Code.Unauthenticated,
];

for (const [name, rpc, path] of [
  [
    "sandbox detail",
    "GetSandbox",
    `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
  ],
  ["sandbox list", "ListSandboxes", `/orgs/${MOCK_IDS.acme}/sandboxes`],
] as const) {
  describe(`${name} polling after a failed refresh`, () => {
    for (const code of TERMINAL_CODES) {
      test(
        `stops on ${Code[code]} and resumes when a retry restores the sandbox`,
        async () => {
          rs.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
          const { transport, state } = settlingTransport(rpc);
          const queryClient = new QueryClient({
            defaultOptions: { queries: { retry: false } },
          });
          renderConsole(path, { transport, queryClient });
          await waitFor(() => expect(state.calls).toBe(1), WAIT);

          // A settling sandbox polls on the interval.
          await advance(POLL_INTERVAL_MS);
          await waitFor(() => expect(state.calls).toBe(2), WAIT);

          // The next poll fails terminally and the stale data stays cached.
          state.code = code;
          await advance(POLL_INTERVAL_MS);
          await waitFor(() => expect(state.calls).toBe(3), WAIT);
          await advance(3 * POLL_INTERVAL_MS);
          expect(state.calls).toBe(3);

          // A retry that restores the settling sandbox restores polling.
          state.code = undefined;
          await act(async () => {
            await queryClient.refetchQueries();
          });
          await waitFor(() => expect(state.calls).toBe(4), WAIT);
          await advance(POLL_INTERVAL_MS);
          await waitFor(() => expect(state.calls).toBe(5), WAIT);
        },
        TERMINAL_RECOVERY_TIMEOUT_MS,
      );
    }

    test(
      "keeps polling after a transient error",
      async () => {
        rs.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
        const { transport, state } = settlingTransport(rpc);
        renderConsole(path, { transport });
        await waitFor(() => expect(state.calls).toBe(1), WAIT);

        state.code = Code.Unavailable;
        await advance(POLL_INTERVAL_MS);
        await waitFor(() => expect(state.calls).toBe(2), WAIT);
        await advance(POLL_INTERVAL_MS);
        await waitFor(() => expect(state.calls).toBe(3), WAIT);
      },
      TRANSIENT_RECOVERY_TIMEOUT_MS,
    );
  });
}

test(
  "keeps polling an unreachable sandbox whose last known state is deleting",
  async () => {
    rs.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    const mock = createMockTransport();
    let calls = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name !== "GetSandbox") return mock.unary(method, ...rest);
        calls += 1;
        const response = await mock.unary(method, ...rest);
        const { sandbox } = response.message as GetSandboxResponse;
        if (calls === 1) {
          sandbox!.state = SandboxState.UNREACHABLE;
          sandbox!.lastKnownState = SandboxState.DELETING;
        } else {
          sandbox!.state = SandboxState.DELETED;
        }
        return response;
      },
    };
    renderConsole(
      `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
      { transport },
    );

    await waitFor(() => expect(calls).toBe(1), WAIT);
    await advance(POLL_INTERVAL_MS);
    await waitFor(() => expect(calls).toBe(2), WAIT);
    await advance(3 * POLL_INTERVAL_MS);
    expect(calls).toBe(2);
  },
  2 * WAIT.timeout + TEST_SETUP_MS,
);

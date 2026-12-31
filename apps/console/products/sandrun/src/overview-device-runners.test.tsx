// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  DeviceState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const queryClients = new Set<QueryClient>();

afterEach(async () => {
  cleanup();
  const clients = [...queryClients];
  queryClients.clear();
  for (const queryClient of clients) {
    await queryClient.cancelQueries();
    queryClient.clear();
  }
});

function renderConsole(path: string, transport: Transport) {
  window.history.replaceState(null, "", path);
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: true,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  queryClients.add(queryClient);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={config}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((settle) => {
    resolve = settle;
  });
  return { promise, resolve };
}

function untilAbort(signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    if (signal.aborted) resolve();
    else signal.addEventListener("abort", () => resolve(), { once: true });
  });
}

test("updates device runner counts from the live runner summary", async () => {
  const busy = deferred();
  const warm = deferred();
  const ended = deferred();
  const queue = createRouterTransport((routes) => {
    routes.service(WorkService, {
      getCapacity: () => ({
        devices: [
          {
            ownsandDeviceId: MOCK_IDS.linuxDevice,
            name: "build-box",
            state: DeviceState.ONLINE,
            hostOs: "linux",
            arch: "amd64",
            limits: {
              vcpuCount: 16,
              memoryMib: 65536n,
              diskGib: 1000n,
              vcpuOvercommitPercent: 100,
            },
            effectiveVcpuLimit: 16n,
            allocation: { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
            runners: [],
          },
        ],
      }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        yield { event: { case: "snapshotComplete", value: {} } };
        const runner = (state: RunnerState) => ({
          runnerId: "0193b000-0000-7000-8000-0000000000c1",
          runnerProfileId: MOCK_IDS.linuxProfile,
          kind: WorkloadKind.GITHUB_JOB,
          state,
          ownsandDeviceId: MOCK_IDS.linuxDevice,
        });
        for (const [step, state] of [
          [busy, RunnerState.BUSY],
          [warm, RunnerState.WARM],
          [ended, RunnerState.DELETED],
        ] as const) {
          await Promise.race([step.promise, untilAbort(signal)]);
          if (signal.aborted) return;
          yield { event: { case: "runner", value: runner(state) } };
        }
        await untilAbort(signal);
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    unary: (method, ...rest) =>
      (method.name === "GetCapacity" ? queue : mock).unary(method, ...rest),
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? queue : mock).stream(method, ...rest),
  };
  renderConsole(`/orgs/${MOCK_IDS.acme}`, transport);

  const table = await screen.findByRole("table", { name: "Devices" });
  const deviceRow = within(table).getByText("build-box").closest("tr");
  expect(deviceRow).not.toBeNull();
  const runnerCell = () => within(deviceRow!).getAllByRole("cell").at(-1)!;
  const busyCard = () =>
    screen.getByRole("button", { name: /Busy runners/ }).textContent;
  expect(runnerCell().textContent).toBe("0");
  expect(busyCard()).toBe("Busy runners0");

  busy.resolve();
  await waitFor(() => expect(runnerCell().textContent).toBe("1 (Busy 1)"));
  expect(busyCard()).toBe("Busy runners1");

  warm.resolve();
  await waitFor(() => expect(runnerCell().textContent).toBe("1 (Warm 1)"));
  expect(busyCard()).toBe("Busy runners0");

  ended.resolve();
  await waitFor(() => expect(runnerCell().textContent).toBe("0"));
});

test("keeps delegated device runner counts and tracks live direct runners", async () => {
  const directBusy = deferred();
  const directEnded = deferred();
  const directWarm = {
    runnerId: "0193b000-0000-7000-8000-0000000000d1",
    runnerProfileId: MOCK_IDS.linuxProfile,
    kind: WorkloadKind.GITHUB_JOB,
    ownsandDeviceId: MOCK_IDS.linuxDevice,
  };
  const queue = createRouterTransport((routes) => {
    routes.service(WorkService, {
      getCapacity: () => ({
        devices: [
          {
            ownsandDeviceId: MOCK_IDS.linuxDevice,
            name: "build-box",
            state: DeviceState.ONLINE,
            hostOs: "linux",
            arch: "amd64",
            limits: {
              vcpuCount: 16,
              memoryMib: 65536n,
              diskGib: 1000n,
              vcpuOvercommitPercent: 100,
            },
            effectiveVcpuLimit: 16n,
            allocation: { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
            // GetCapacity counts delegated and direct runners. WatchQueue
            // omits the delegated runner below.
            runners: [
              { state: RunnerState.BUSY, count: 1 },
              { state: RunnerState.WARM, count: 1 },
            ],
            delegatedRunners: [{ state: RunnerState.BUSY, count: 1 }],
          },
        ],
      }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        yield {
          event: {
            case: "runner",
            value: { ...directWarm, state: RunnerState.WARM },
          },
        };
        yield { event: { case: "snapshotComplete", value: {} } };
        for (const [step, state] of [
          [directBusy, RunnerState.BUSY],
          [directEnded, RunnerState.DELETED],
        ] as const) {
          await Promise.race([step.promise, untilAbort(signal)]);
          if (signal.aborted) return;
          yield { event: { case: "runner", value: { ...directWarm, state } } };
        }
        await untilAbort(signal);
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    unary: (method, ...rest) =>
      (method.name === "GetCapacity" ? queue : mock).unary(method, ...rest),
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? queue : mock).stream(method, ...rest),
  };
  renderConsole(`/orgs/${MOCK_IDS.acme}`, transport);

  const table = await screen.findByRole("table", { name: "Devices" });
  const deviceRow = within(table).getByText("build-box").closest("tr");
  expect(deviceRow).not.toBeNull();
  const runnerCell = () => within(deviceRow!).getAllByRole("cell").at(-1)!;
  await waitFor(() =>
    expect(
      screen.getByRole("status", { name: "Queue updates" }).textContent,
    ).toBe("Live"),
  );
  // One delegated BUSY runner stays counted, and the direct WARM runner is
  // not counted twice.
  expect(runnerCell().textContent).toBe("2 (Busy 1, Warm 1)");

  directBusy.resolve();
  await waitFor(() => expect(runnerCell().textContent).toBe("2 (Busy 2)"));

  directEnded.resolve();
  await waitFor(() => expect(runnerCell().textContent).toBe("1 (Busy 1)"));
});

test("keeps capacity device counts when live runners have no device", async () => {
  const queue = createRouterTransport((routes) => {
    routes.service(WorkService, {
      getCapacity: () => ({
        devices: [
          {
            ownsandDeviceId: "capacity-fixture",
            name: "capacity-fixture",
            state: DeviceState.ONLINE,
            hostOs: "linux",
            arch: "amd64",
            limits: {
              vcpuCount: 16,
              memoryMib: 65536n,
              diskGib: 1000n,
              vcpuOvercommitPercent: 100,
            },
            effectiveVcpuLimit: 16n,
            allocation: { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
            runners: [
              { state: RunnerState.BUSY, count: 1000 },
              { state: RunnerState.WARM, count: 1 },
            ],
            delegatedRunners: [
              { state: RunnerState.BUSY, count: 1000 },
              { state: RunnerState.WARM, count: 1 },
            ],
          },
        ],
      }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        for (let index = 0; index < 1000; index++) {
          yield {
            event: {
              case: "runner",
              value: { runnerId: `runner-${index}`, state: RunnerState.BUSY },
            },
          };
        }
        yield { event: { case: "snapshotComplete", value: {} } };
        await untilAbort(signal);
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    unary: (method, ...rest) =>
      (method.name === "GetCapacity" ? queue : mock).unary(method, ...rest),
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? queue : mock).stream(method, ...rest),
  };
  renderConsole(`/orgs/${MOCK_IDS.acme}`, transport);

  const table = await screen.findByRole("table", { name: "Devices" });
  const deviceRow = within(table).getByText("capacity-fixture").closest("tr");
  expect(deviceRow).not.toBeNull();
  await waitFor(() =>
    expect(
      screen.getByRole("status", { name: "Queue updates" }).textContent,
    ).toBe("Live"),
  );
  expect(within(deviceRow!).getAllByRole("cell").at(-1)!.textContent).toBe(
    "1,001 (Busy 1,000, Warm 1)",
  );
});

test("does not infer delegated counts from runner state changes between snapshots", async () => {
  const ended = deferred();
  const directRunner = {
    runnerId: "0193b000-0000-7000-8000-0000000000e1",
    runnerProfileId: MOCK_IDS.linuxProfile,
    kind: WorkloadKind.GITHUB_JOB,
    ownsandDeviceId: MOCK_IDS.linuxDevice,
  };
  const queue = createRouterTransport((routes) => {
    routes.service(WorkService, {
      getCapacity: () => ({
        devices: [
          {
            ownsandDeviceId: MOCK_IDS.linuxDevice,
            name: "build-box",
            state: DeviceState.ONLINE,
            hostOs: "linux",
            arch: "amd64",
            limits: {
              vcpuCount: 16,
              memoryMib: 65536n,
              diskGib: 1000n,
              vcpuOvercommitPercent: 100,
            },
            effectiveVcpuLimit: 16n,
            allocation: { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
            // The capacity snapshot saw the direct runner in WARM. The device
            // has no delegated runners.
            runners: [{ state: RunnerState.WARM, count: 1 }],
            delegatedRunners: [],
          },
        ],
      }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        yield {
          event: {
            case: "runner",
            value: { ...directRunner, state: RunnerState.BUSY },
          },
        };
        yield { event: { case: "snapshotComplete", value: {} } };
        await Promise.race([ended.promise, untilAbort(signal)]);
        if (signal.aborted) return;
        yield {
          event: {
            case: "runner",
            value: { ...directRunner, state: RunnerState.DELETED },
          },
        };
        await untilAbort(signal);
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    unary: (method, ...rest) =>
      (method.name === "GetCapacity" ? queue : mock).unary(method, ...rest),
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? queue : mock).stream(method, ...rest),
  };
  renderConsole(`/orgs/${MOCK_IDS.acme}`, transport);

  const table = await screen.findByRole("table", { name: "Devices" });
  const deviceRow = within(table).getByText("build-box").closest("tr");
  expect(deviceRow).not.toBeNull();
  const runnerCell = () => within(deviceRow!).getAllByRole("cell").at(-1)!;
  await waitFor(() =>
    expect(
      screen.getByRole("status", { name: "Queue updates" }).textContent,
    ).toBe("Live"),
  );
  expect(runnerCell().textContent).toBe("1 (Busy 1)");

  ended.resolve();
  await waitFor(() => expect(runnerCell().textContent).toBe("0"));
});

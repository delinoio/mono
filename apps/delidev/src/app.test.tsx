// SPDX-License-Identifier: Apache-2.0
import { AgentId, RunStatus } from "@delino/byoa-react";
import { expect, test } from "@rstest/core";
import { create, toBinary } from "@bufbuild/protobuf";
import {
  TopUpReplayRejectionReason,
  TopUpReplayRejectionSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import source from "../i18n/messages/en.json";
import { App } from "./App.tsx";
import { formatCredits, formatUsd } from "./api.ts";
import { I18nProvider } from "./i18n.ts";
import { isLocalRunBusy, resumableSessionId } from "./screens/local-agents.tsx";
import { countDiffLines, summarizeDiffs } from "./screens/session-diffs.ts";
import { TranscriptEventSchema } from "@delino/sandcrew-protos/v1/session_pb";
import {
  DiffSchema,
  ToolCallContentListSchema,
  ToolCallContentSchema,
  ToolCallSchema,
  ToolCallUpdateSchema,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import { FakeBackend } from "./testing/fake-backend.ts";
import { renderApp } from "./testing/render.tsx";

function signedIn(
  handlers: Record<string, (body: Record<string, unknown>) => unknown> = {},
) {
  return new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_TEAM",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListSessionSecrets" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ secrets: [] }) };
      }
      if (name === "ListWorkflows" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ workflows: [] }) };
      }
      if (name === "ListRunners" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ runners: [] }) };
      }
      if (name === "ListRunnerProfiles" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ profiles: [] }) };
      }
      if (name === "ListGitHubInstallations" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ installations: [] }) };
      }
      if (name === "GetOwnSandLink" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({}) };
      }
      if (name === "ListSnapshots" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ snapshots: [] }) };
      }
      if (name === "ListTemplates" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ templates: [] }) };
      }
      if (name === "ListEnrollmentTokens" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({ tokens: [] }) };
      }
      if (name === "GetAgentVersionPolicy" && !handlers[name]) {
        return { status: 200, body: JSON.stringify({}) };
      }
      const reply = handlers[name]?.(body as Record<string, unknown>);
      if (!reply) throw { code: "internal" };
      if (reply instanceof Response) {
        return reply.text().then((body) => ({ status: reply.status, body }));
      }
      return { status: 200, body: JSON.stringify(reply) };
    });
}

test("a plain browser gives the native launch instructions", () => {
  render(
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <App />
    </I18nProvider>,
  );
  expect(screen.getByText(source["app.browser"])).toBeTruthy();
});

test("starts at Sessions with no browser console links when sign-in is unavailable", async () => {
  const backend = new FakeBackend().on("sand_status", () => ({
    configured: false,
    session: null,
  }));
  renderApp(backend);
  expect(await screen.findByRole("heading", { name: "Sessions" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: /Open SandCrew/ })).toBeNull();
  expect(
    screen.getByRole("button", { name: "Use local agents without signing in" }),
  ).toBeTruthy();
  expect(backend.argsOf("sand_rpc")).toEqual([]);
});

test("cancel ignores a late browser sign-in", async () => {
  const pending = Promise.withResolvers<string>();
  const backend = new FakeBackend().on("sand_sign_in", () => pending.promise);
  renderApp(backend);
  fireEvent.click(await screen.findByText(source["auth.signIn"]));
  await screen.findByText(source["auth.continueInBrowser"]);
  expect(backend.argsOf("sand_sign_in")).toEqual([{}]);
  fireEvent.click(screen.getByText(source["common.cancel"]));
  await screen.findByText(source["auth.signIn"]);
  await act(async () => pending.resolve("late"));
  expect(screen.getByText(source["auth.signIn"])).toBeTruthy();
  expect(backend.argsOf("sand_rpc")).toEqual([]);
});

test("pages through the caller's sessions and clears the workspace on sign-out", async () => {
  const backend = signedIn({
    ListSessions: (body) =>
      body.pageToken
        ? { sessions: [{ sessionId: "s", label: "Review tests" }] }
        : { nextPageToken: "more" },
  });
  renderApp(backend, "#/sessions");
  expect(await screen.findByRole("button", { name: "Load more" })).toBeTruthy();
  expect(screen.queryByText("Review tests")).toBeNull();
  expect(
    backend
      .argsOf("sand_rpc")
      .filter(
        (call) =>
          String(call.path).endsWith(
            "/delino.sandcrew.v1.SessionService/ListSessions",
          ) && (call.body as Record<string, unknown>).pageSize === 200,
      ),
  ).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "Load more" }));
  expect(await screen.findByText("Review tests")).toBeTruthy();
  expect(
    backend
      .argsOf("sand_rpc")
      .some(
        (call) =>
          call.path === "/delino.sandcrew.v1.SessionService/ListSessions" &&
          (call.body as Record<string, unknown>).pageToken === "more",
      ),
  ).toBe(true);
  fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
  expect(await screen.findByText("Sign in with Delino")).toBeTruthy();
  expect(screen.queryByText("Review tests")).toBeNull();
});

test("hides the workspace during sign-out and retries failed storage deletion before sign-in", async () => {
  const deletion = Promise.withResolvers<void>();
  const backend = signedIn({
    ListSessions: () => ({
      sessions: [{ sessionId: "s", label: "Private work" }],
    }),
  }).on("sand_sign_out", () => deletion.promise);
  renderApp(backend, "#/sessions");
  await screen.findByText("Private work");
  backend.on("sand_status", () => {
    throw { code: "storage-failed" };
  });

  fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
  await waitFor(() => expect(screen.queryByText("Private work")).toBeNull());
  expect(screen.queryByText("Sign in with Delino")).toBeNull();

  deletion.reject({ code: "storage-failed" });
  const retry = await screen.findByRole("button", { name: "Try again" });
  expect(screen.queryByText("Private work")).toBeNull();
  expect(screen.queryByText("Sign in with Delino")).toBeNull();

  backend.on("sand_status", () => ({ configured: true, session: null }));
  fireEvent.click(retry);
  await screen.findByText("Sign in with Delino");
  expect(backend.argsOf("sand_sign_out")).toHaveLength(1);
});

test("keeps the draft and request ID when a message reply is lost", async () => {
  const sent: unknown[] = [];
  const backend = signedIn({
    ListSessions: () => ({
      sessions: [
        { sessionId: "s", label: "Refactor", state: "SESSION_STATE_RUNNING" },
      ],
    }),
    GetSession: () => ({
      session: {
        sessionId: "s",
        label: "Refactor",
        state: "SESSION_STATE_RUNNING",
      },
    }),
    ListSessionEvents: () => ({
      events: [
        { sequence: "1", agentMessageChunk: { content: { text: "Ready" } } },
      ],
    }),
    SendMessage: (body) => {
      sent.push(body.clientMessageId);
      if (sent.length === 1) throw { code: "timed-out" };
      return {};
    },
  });
  renderApp(backend, "#/sessions/s");
  const field = (await screen.findByLabelText(
    "Message",
  )) as HTMLTextAreaElement;
  expect(await screen.findByText(/Ready/)).toBeTruthy();
  fireEvent.input(field, { target: { value: "Continue" } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByRole("alert");
  expect(field.value).toBe("Continue");
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await waitFor(() => expect(field.value).toBe(""));
  expect(sent).toHaveLength(2);
  expect(sent[0]).toBe(sent[1]);
});

test("keeps a Stop retry ID only until the targeted turn ends", async () => {
  const stopped: unknown[] = [];
  const working = { state: "AGENT_ACTIVITY_WORKING" };
  const transcript = [
    { sequence: "1", sessionState: working },
    { sequence: "2", turnEnded: { stopReason: "STOP_REASON_CANCELLED" } },
    { sequence: "3", sessionState: working },
    {
      sequence: "4",
      agentMessageChunk: { content: { text: "Second turn is working" } },
    },
  ];
  let secondTurnStarted = false;
  const session = {
    sessionId: "s",
    label: "Refactor",
    state: "SESSION_STATE_RUNNING",
  };
  const backend = signedIn({
    ListSessions: () => ({ sessions: [session] }),
    GetSession: () => ({ session }),
    ListSessionEvents: ({ afterSequence }) => ({
      events: (secondTurnStarted ? transcript : transcript.slice(0, 1)).filter(
        (event) => BigInt(event.sequence) > BigInt(String(afterSequence ?? 0)),
      ),
    }),
    SendMessage: () => {
      secondTurnStarted = true;
      return {};
    },
    CancelTurn: ({ clientMessageId }) => {
      stopped.push(clientMessageId);
      if (stopped.length <= 2) throw { code: "timed-out" };
      return {};
    },
  });
  renderApp(backend, "#/sessions/s");

  const [headerStop, composerStop] = await screen.findAllByRole("button", {
    name: "Stop",
  });
  fireEvent.click(headerStop);
  await screen.findByText(source["error.internal"]);
  fireEvent.click(composerStop);
  await waitFor(() => expect(stopped).toHaveLength(2));
  await screen.findByText(source["error.internal"]);
  expect(stopped).toEqual([expect.any(String), stopped[0]]);

  fireEvent.input(screen.getByLabelText("Message"), {
    target: { value: "Start another turn" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByText("Second turn is working");
  fireEvent.click(headerStop);
  await waitFor(() => expect(stopped).toHaveLength(3));
  expect(stopped[2]).toEqual(expect.any(String));
  expect(stopped[2]).not.toBe(stopped[0]);
});

test("cancels the confirmed attempt of a queued run through an Esc-dismissible alert dialog", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({
      requests: [
        { requestId: "job", state: "REQUEST_STATE_QUEUED", startAttempts: 3 },
      ],
    }),
    CancelRequest: () => ({}),
  });
  renderApp(backend, "#/compute");
  const trigger = await screen.findByRole("button", { name: "Cancel request" });
  fireEvent.click(trigger);
  const dialog = await screen.findByRole("alertdialog");
  expect(within(dialog).getByText("Cancel this request?")).toBeTruthy();

  fireEvent.keyDown(dialog, { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

  fireEvent.click(trigger);
  const reopened = await screen.findByRole("alertdialog");
  fireEvent.click(
    within(reopened).getByRole("button", { name: "Cancel request" }),
  );
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.sandrun.v1.WorkService/CancelRequest",
      body: {
        organizationId: "org",
        requestId: "job",
        expectedStartAttempts: 3,
      },
    }),
  );
});

test("lists the devices and resumes a paused OwnSand sandbox", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListDevices: () => ({
      devices: [
        {
          name: "Builder",
          deviceId: "d",
          allocation: { vcpuTotalCount: "2147483648" },
          effectiveVcpuLimitCount: "4294967296",
          hostOs: "HOST_OS_MACOS",
          state: "DEVICE_STATE_ONLINE",
        },
      ],
    }),
    ListSandboxes: () => ({
      sandboxes: [
        { sandboxId: "box", state: "SANDBOX_STATE_PAUSED", deviceId: "d" },
      ],
    }),
    ResumeSandbox: () => ({}),
  });
  renderApp(backend, "#/environments");
  expect(await screen.findByText("Unknown · Builder")).toBeTruthy();
  fireEvent.click(await screen.findByRole("button", { name: "Resume" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.ownsand.v1.SandboxService/ResumeSandbox",
      body: { organizationId: "org", sandboxId: "box" },
    }),
  );
  fireEvent.click(screen.getByRole("tab", { name: /Devices/ }));
  expect(await screen.findByText("Builder")).toBeTruthy();
  expect(screen.getByText(/macOS.*2147483648\/4294967296 vCPU/)).toBeTruthy();
});

test("displays and copies the supported delino ownsand sandbox exec command", async () => {
  const copied: string[] = [];
  const originalClipboard = navigator.clipboard;
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: {
      writeText: (text: string) => {
        copied.push(text);
        return Promise.resolve();
      },
    },
  });
  try {
    const backend = signedIn({
      ListSessions: () => ({ sessions: [] }),
      ListDevices: () => ({ devices: [] }),
      ListSandboxes: () => ({
        sandboxes: [
          {
            sandboxId: "box-exec",
            state: "SANDBOX_STATE_RUNNING",
            deviceId: "d",
          },
        ],
      }),
    });
    renderApp(backend, "#/environments");
    expect(
      await screen.findByText(/\$ delino ownsand sandbox exec box-exec -- sh/),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Copy shell command" }));
    expect(copied).toEqual(["delino ownsand sandbox exec box-exec -- sh"]);
  } finally {
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: originalClipboard,
    });
  }
});

test("reuses the sandbox idempotency key on failure and consumes it after success", async () => {
  const keys: string[] = [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListDevices: () => ({ devices: [] }),
    ListSandboxes: () => ({ sandboxes: [] }),
    CreateSandbox: (body) => {
      keys.push(String(body.idempotencyKey));
      if (keys.length === 1) throw { code: "timed-out" };
      return { sandbox: { sandboxId: `box-${keys.length}` } };
    },
  });
  renderApp(backend, "#/environments");
  const openBtn = (
    await screen.findAllByRole("button", { name: /Create sandbox/ })
  )[0]!;
  fireEvent.click(openBtn);
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
  await waitFor(() => expect(keys).toHaveLength(1));

  // Retry after uncertain failure reuses the same key.
  fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
  await waitFor(() => expect(keys).toHaveLength(2));
  expect(keys[1]).toBe(keys[0]);

  // Reopening after confirmed success issues a fresh key.
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.click(openBtn);
  const reopened = await screen.findByRole("dialog");
  fireEvent.click(within(reopened).getByRole("button", { name: "Create" }));
  await waitFor(() => expect(keys).toHaveLength(3));
  expect(keys[2]).not.toBe(keys[1]);
});

test("uses NONE networking when creating a Windows sandbox", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListDevices: () => ({ devices: [] }),
    ListSandboxes: () => ({ sandboxes: [] }),
    CreateSandbox: () => ({ sandbox: { sandboxId: "win-1" } }),
  });
  renderApp(backend, "#/environments");
  const openBtn = (
    await screen.findAllByRole("button", { name: /Create sandbox/ })
  )[0]!;
  fireEvent.click(openBtn);
  const dialog = await screen.findByRole("dialog");
  const guestSelect = within(dialog).getByRole("combobox", {
    name: "Guest OS",
  });
  fireEvent.click(guestSelect);
  fireEvent.click(await screen.findByRole("option", { name: "Windows" }));
  fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual(
      expect.objectContaining({
        session: "one",
        path: "/delino.ownsand.v1.SandboxService/CreateSandbox",
        body: expect.objectContaining({
          source: { baseImage: "BASE_IMAGE_WINDOWS" },
          network: { mode: "NETWORK_MODE_NONE" },
        }),
      }),
    ),
  );
});

test("preserves exact MiB device memory limits when editing other fields", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListDevices: () => ({
      devices: [
        {
          deviceId: "dev-mem",
          name: "Edge box",
          hostOs: "HOST_OS_LINUX",
          state: "DEVICE_STATE_ONLINE",
          limits: {
            vcpuCount: 4,
            memoryMib: "512",
            diskGib: "100",
          },
        },
      ],
    }),
    ListSandboxes: () => ({ sandboxes: [] }),
    ReplaceDeviceLimits: () => ({
      device: {
        deviceId: "dev-mem",
        name: "Edge box",
        hostOs: "HOST_OS_LINUX",
        state: "DEVICE_STATE_ONLINE",
        limits: {
          vcpuCount: 8,
          memoryMib: "512",
          diskGib: "100",
        },
      },
    }),
  });
  renderApp(backend, "#/environments/devices");
  fireEvent.click(await screen.findByRole("button", { name: "Device limits" }));
  const dialog = await screen.findByRole("dialog");
  const ramInput = within(dialog).getByLabelText(
    "RAM (MiB)",
  ) as HTMLInputElement;
  expect(ramInput.value).toBe("512");
  const vcpuInput = within(dialog).getByLabelText("vCPU");
  fireEvent.input(vcpuInput, { target: { value: "8" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.ownsand.v1.DeviceService/ReplaceDeviceLimits",
      body: {
        organizationId: "org",
        deviceId: "dev-mem",
        preserveVcpuOvercommit: true,
        limits: {
          vcpuCount: 8,
          memoryMib: "512",
          diskGib: "100",
        },
      },
    }),
  );
});

test("offers the Export action to retry a failed snapshot export", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListDevices: () => ({ devices: [] }),
    ListSandboxes: () => ({ sandboxes: [] }),
    ListSnapshots: () => ({
      snapshots: [
        {
          snapshotId: "snap-failed",
          guestOs: "GUEST_OS_LINUX",
          state: "SNAPSHOT_STATE_READY",
          exportState: "SNAPSHOT_EXPORT_STATE_EXPORT_FAILED",
        },
      ],
    }),
    ExportSnapshot: () => ({}),
  });
  renderApp(backend, "#/environments");
  fireEvent.click(
    await screen.findByRole("tab", { name: "Snapshots & templates" }),
  );
  fireEvent.click(await screen.findByRole("button", { name: "Export" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.ownsand.v1.SnapshotService/ExportSnapshot",
      body: { organizationId: "org", snapshotId: "snap-failed" },
    }),
  );
});

test("polls snapshots until creating and exporting operations finish", async () => {
  let polls = 0;
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListDevices: () => ({ devices: [] }),
    ListSandboxes: () => ({ sandboxes: [] }),
    ListSnapshots: () => {
      polls++;
      return {
        snapshots: [
          {
            snapshotId: "snap-async",
            guestOs: "GUEST_OS_LINUX",
            state:
              polls === 1 ? "SNAPSHOT_STATE_CREATING" : "SNAPSHOT_STATE_READY",
            exportState:
              polls === 1
                ? "SNAPSHOT_EXPORT_STATE_EXPORTING"
                : "SNAPSHOT_EXPORT_STATE_EXPORT_FAILED",
          },
        ],
      };
    },
  });
  renderApp(backend, "#/environments/snapshots");
  expect(await screen.findByText(/CREATING/)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Export" })).toBeNull();
  expect(
    await screen.findByRole("button", { name: "Export" }, { timeout: 5000 }),
  ).toBeTruthy();
  expect(screen.getByText(/READY/)).toBeTruthy();
  expect(polls).toBeGreaterThanOrEqual(2);
});

test("displays an enrollment command that passes the token over stdin", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListDevices: () => ({ devices: [] }),
    ListSandboxes: () => ({ sandboxes: [] }),
    CreateEnrollmentToken: () => ({ enrollmentToken: "ose_test_secret_123" }),
  });
  renderApp(backend, "#/environments");
  fireEvent.click(
    await screen.findByRole("button", { name: /Create enrollment token/ }),
  );
  const cmd = await screen.findByText(/ownsand-agent enroll/);
  expect(cmd.textContent).toBe(
    "printf '%s\\n' 'ose_test_secret_123' | ownsand-agent enroll",
  );
  expect(cmd.textContent).not.toContain("--token");
});

test("clears OwnSand secrets when switching organizations and ignores late responses", async () => {
  let resolveLateKey:
    ((value: { status: number; body: string }) => void) | undefined;
  let keyCalls = 0;
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org-1",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_PERSONAL",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org-1",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_PERSONAL",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListDevices") {
        return { status: 200, body: JSON.stringify({ devices: [] }) };
      }
      if (name === "ListSandboxes") {
        return { status: 200, body: JSON.stringify({ sandboxes: [] }) };
      }
      if (name === "ListSnapshots") {
        return { status: 200, body: JSON.stringify({ snapshots: [] }) };
      }
      if (name === "ListEnrollmentTokens") {
        return { status: 200, body: JSON.stringify({ tokens: [] }) };
      }
      if (name === "CreateEnrollmentToken") {
        return {
          status: 200,
          body: JSON.stringify({ enrollmentToken: "ose_org1_token_secret" }),
        };
      }
      if (name === "ListApiKeys") {
        const orgId = (body as Record<string, unknown>).organizationId;
        return {
          status: 200,
          body: JSON.stringify({
            apiKeys:
              orgId === "org-2"
                ? [
                    {
                      apiKeyId: "ok-2",
                      name: "Platform OwnSand key",
                      keyPrefix: "osk_plat",
                      state: "API_KEY_STATE_ACTIVE",
                    },
                  ]
                : [],
          }),
        };
      }
      if (name === "CreateApiKey") {
        keyCalls++;
        if (keyCalls === 1) {
          return {
            status: 200,
            body: JSON.stringify({ apiKeySecret: "osk_org1_key_secret" }),
          };
        }
        return new Promise((resolve) => {
          resolveLateKey = resolve;
        });
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/environments");
  fireEvent.click(
    (
      await screen.findAllByRole("button", { name: /Create enrollment token/ })
    )[0]!,
  );
  expect(await screen.findByText(/ose_org1_token_secret/)).toBeTruthy();

  fireEvent.click(screen.getByRole("tab", { name: "API keys" }));
  const keyInput = await screen.findByLabelText("Key name");
  fireEvent.input(keyInput, { target: { value: "Eng key" } });
  fireEvent.click(screen.getByRole("button", { name: "+ Create" }));
  expect(await screen.findByText("osk_org1_key_secret")).toBeTruthy();

  // Start a second key creation in org-1, then switch to org-2 before it resolves.
  fireEvent.input(keyInput, { target: { value: "Late key" } });
  fireEvent.click(screen.getByRole("button", { name: "+ Create" }));
  await waitFor(() => expect(resolveLateKey).toBeDefined());

  const switcher = screen.getByRole("combobox", { name: "Organization" });
  fireEvent.click(switcher);
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  expect(await screen.findByText("Platform OwnSand key")).toBeTruthy();
  expect(screen.queryByText("osk_org1_key_secret")).toBeNull();

  // Late response from org-1 must not appear in org-2.
  resolveLateKey?.({
    status: 200,
    body: JSON.stringify({ apiKeySecret: "osk_org1_late_secret" }),
  });
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(screen.queryByText("osk_org1_late_secret")).toBeNull();

  fireEvent.click(screen.getByRole("tab", { name: "Enrollment tokens" }));
  expect(screen.queryByText(/ose_org1_token_secret/)).toBeNull();
});

test("creates a SandRun runner profile from the Compute workspace", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    CreateRunnerProfile: () => ({
      profile: { runnerProfileId: "prof-1", name: "Linux CI" },
    }),
  });
  renderApp(backend, "#/compute");
  fireEvent.click(await screen.findByRole("button", { name: /New profile/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.input(within(dialog).getByLabelText("Profile name"), {
    target: { value: "Linux CI" },
  });
  fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual(
      expect.objectContaining({
        session: "one",
        path: "/delino.sandrun.v1.RunnerProfileService/CreateRunnerProfile",
        body: expect.objectContaining({
          organizationId: "org",
          profile: expect.objectContaining({ name: "Linux CI" }),
        }),
      }),
    ),
  );
});

test("labels the action of a Compute audit event", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    ListAuditEvents: () => ({
      events: [
        {
          auditEventId: "audit-1",
          action: "AUDIT_ACTION_MEMBER_JOINED",
          actorUserId: "user-1",
          targetId: "target-1",
        },
      ],
    }),
  });
  renderApp(backend, "#/compute/audit");
  expect(await screen.findByText("Member joined")).toBeTruthy();
});

test("offers only active workload filters and opens GitHub installation", async () => {
  const url = "https://github.com/apps/delino-sandrun/installations/new";
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    CreateGitHubInstallUrl: () => ({ url }),
  });
  renderApp(backend, "#/compute");
  expect(
    await screen.findByRole("button", { name: "GitHub job" }),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: "Dev session" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Agent session" })).toBeNull();
  fireEvent.click(screen.getByRole("tab", { name: "Integrations" }));
  expect(await screen.findByText("OwnSand Link")).toBeTruthy();
  expect(screen.queryByLabelText("OwnSand API key")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: /Install GitHub/ }));
  await waitFor(() =>
    expect(backend.argsOf("sand_open_external")).toEqual([{ url }]),
  );
});

test("removes the selected GitHub installation from Compute", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    ListGitHubInstallations: () => ({
      installations: [
        { installationId: "install-42", githubAccountLogin: "team" },
      ],
    }),
    UnlinkGitHubInstallation: () => ({}),
  });
  renderApp(backend, "#/compute/integrations");
  fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.sandrun.v1.GitHubService/UnlinkGitHubInstallation",
      body: {
        organizationId: "org",
        installationId: "install-42",
      },
    }),
  );
});

test("renders managed OwnSand links as read-only without manual save or remove controls", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    GetOwnSandLink: () => ({
      link: {
        ownsandLinkId: "link-managed",
        organizationId: "org",
        ownsandOrganizationId: "org",
        state: "OWN_SAND_LINK_STATE_ACTIVE",
        credentialSet: false,
      },
    }),
  });
  renderApp(backend, "#/compute/integrations");
  expect(
    await screen.findByText(
      "Delino Accounts manages this OwnSand connection automatically.",
    ),
  ).toBeTruthy();
  expect(screen.queryByLabelText("OwnSand API key")).toBeNull();
  expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
});

test("omits unsupported Windows from the runner profile guest OS selector", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
  });
  renderApp(backend, "#/compute");
  fireEvent.click(await screen.findByRole("button", { name: /New profile/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(within(dialog).getByRole("combobox", { name: "Guest OS" }));
  expect(await screen.findByRole("option", { name: "Linux" })).toBeTruthy();
  expect(screen.getByRole("option", { name: "macOS" })).toBeTruthy();
  expect(screen.queryByRole("option", { name: "Windows" })).toBeNull();
});

test("supplies a valid maxTtl when creating a GitHub job runner profile", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    CreateRunnerProfile: () => ({
      profile: { runnerProfileId: "prof-gh", name: "linux-gh" },
    }),
  });
  renderApp(backend, "#/compute");
  fireEvent.click(await screen.findByRole("button", { name: /New profile/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.input(within(dialog).getByLabelText("Profile name"), {
    target: { value: "linux-gh" },
  });
  fireEvent.click(
    within(dialog).getByRole("combobox", { name: "Workload kind" }),
  );
  fireEvent.click(await screen.findByRole("option", { name: "GitHub job" }));
  expect(within(dialog).getByLabelText("Max TTL (h)")).toBeTruthy();
  fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual(
      expect.objectContaining({
        session: "one",
        path: "/delino.sandrun.v1.RunnerProfileService/CreateRunnerProfile",
        body: expect.objectContaining({
          organizationId: "org",
          profile: expect.objectContaining({
            name: "linux-gh",
            workloadKind: "WORKLOAD_KIND_GITHUB_JOB",
            maxTtl: "21600s",
          }),
        }),
      }),
    ),
  );
});

test("polls dev sessions while an asynchronous transition is pending", async () => {
  let polls = 0;
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    ListDevSessions: () => {
      polls++;
      return {
        devSessions: [
          {
            devSessionId: "dev-1",
            label: "Workspace",
            runnerProfileId: "prof-1",
            guestOs: "GUEST_OS_LINUX",
            workspacePath: "/workspace",
            state:
              polls === 1 ? "REQUEST_STATE_PAUSING" : "REQUEST_STATE_PAUSED",
          },
        ],
      };
    },
  });
  renderApp(backend, "#/compute/dev-sessions");
  expect(await screen.findByText("Pausing")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Resume" })).toBeNull();
  expect(
    await screen.findByRole("button", { name: "Resume" }, { timeout: 5000 }),
  ).toBeTruthy();
  expect(polls).toBeGreaterThanOrEqual(2);
});

test("clears the displayed SandRun API-key secret when switching organizations", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org-1",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_PERSONAL",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org-1",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_PERSONAL",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListRequests") {
        return { status: 200, body: JSON.stringify({ requests: [] }) };
      }
      if (name === "ListRunners") {
        return { status: 200, body: JSON.stringify({ runners: [] }) };
      }
      if (name === "ListRunnerProfiles") {
        return { status: 200, body: JSON.stringify({ profiles: [] }) };
      }
      if (name === "ListGitHubInstallations") {
        return { status: 200, body: JSON.stringify({ installations: [] }) };
      }
      if (name === "GetOwnSandLink") {
        return { status: 200, body: JSON.stringify({}) };
      }
      if (name === "ListApiKeys") {
        const orgId = (body as Record<string, unknown>).organizationId;
        return {
          status: 200,
          body: JSON.stringify({
            apiKeys:
              orgId === "org-2"
                ? [
                    {
                      apiKeyId: "k-2",
                      name: "Platform key",
                      displayPrefix: "srk_plat",
                      state: "API_KEY_STATE_ACTIVE",
                    },
                  ]
                : [],
          }),
        };
      }
      if (name === "CreateApiKey") {
        return {
          status: 200,
          body: JSON.stringify({ secret: "srk_org1_secret_value" }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/compute/api-keys");
  const keyNameInput = await screen.findByLabelText("Key name");
  fireEvent.input(keyNameInput, { target: { value: "Eng key" } });
  fireEvent.click(screen.getByRole("button", { name: /Create/ }));
  expect(await screen.findByText("srk_org1_secret_value")).toBeTruthy();

  const switcher = screen.getByRole("combobox", { name: "Organization" });
  fireEvent.click(switcher);
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  expect(await screen.findByText("Platform key")).toBeTruthy();
  expect(screen.queryByText("srk_org1_secret_value")).toBeNull();
});

test("runs a SandFlow workflow and approves a waiting step inline", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListWorkflows: () => ({
      workflows: [
        {
          workflowId: "wf-1",
          name: "Nightly Release",
          definition: {
            case: "source",
            value: "export default async () => {}",
          },
        },
      ],
    }),
    ListRuns: () => ({
      runs: [
        {
          runId: "run-9",
          workflowId: "wf-1",
          status: "STATUS_WAITING",
        },
      ],
    }),
    GetRun: (body) => ({
      run: {
        runId: body.runId,
        workflowId: "wf-1",
        status: "STATUS_WAITING",
        steps: [
          {
            stepId: "s-approve",
            name: "Publish release",
            kind: "KIND_APPROVAL",
            status: "STATUS_WAITING",
          },
        ],
      },
    }),
    StartRun: () => ({ run: { runId: "run-10" } }),
    Intervene: () => ({ run: { runId: "run-9" } }),
  });
  renderApp(backend, "#/workflows/wf-1");
  expect(
    (await screen.findAllByText("Nightly Release")).length,
  ).toBeGreaterThan(0);
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      organizationId: "org",
      path: "/delino.sandflow.v1.WorkflowService/GetRun",
      body: { runId: "run-9" },
    }),
  );
  fireEvent.click(await screen.findByRole("button", { name: /Run now/ }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual(
      expect.objectContaining({
        session: "one",
        organizationId: "org",
        path: "/delino.sandflow.v1.WorkflowService/StartRun",
        body: expect.objectContaining({ workflowId: "wf-1" }),
      }),
    ),
  );
  fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      organizationId: "org",
      path: "/delino.sandflow.v1.WorkflowService/Intervene",
      body: {
        runId: "run-9",
        stepId: "s-approve",
        action: "ACTION_APPROVE",
      },
    }),
  );
});

test("sends the current head revision when saving workflow memory", async () => {
  let memoryEntries: { revision: number; markdown: string }[] = [];
  const savedRequests: Record<string, unknown>[] = [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListWorkflows: () => ({
      workflows: [
        {
          workflowId: "wf-1",
          name: "Nightly Release",
          source: "export default async () => {}",
        },
      ],
    }),
    ListRuns: () => ({ runs: [] }),
    ListMemory: () => ({ memories: memoryEntries }),
    SaveMemory: (body) => {
      savedRequests.push(body);
      const nextRev = Number(body.revision ?? 0) + 1;
      memoryEntries = [
        { revision: nextRev, markdown: String(body.markdown) },
        ...memoryEntries,
      ];
      return { memory: memoryEntries[0] };
    },
  });
  renderApp(backend, "#/workflows");
  fireEvent.click(await screen.findByRole("tab", { name: "Memory" }));
  await screen.findByText("No memory entries recorded yet.");

  const input = screen.getByLabelText("Append a memory entry");
  fireEvent.input(input, { target: { value: "First note" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText("Rev 1");

  fireEvent.input(input, { target: { value: "Second note" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText("Rev 2");

  // Connect JSON omits default uint32 0, then sends revision 1 for the next head.
  expect(savedRequests).toEqual([
    { workflowId: "wf-1", markdown: "First note" },
    { workflowId: "wf-1", markdown: "Second note", revision: 1 },
  ]);
});

test("includes the displayed default runner profile when creating a workflow", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListWorkflows: () => ({ workflows: [] }),
    ListRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "prof-default", name: "Default Runner" }],
    }),
    SaveWorkflow: (body) => ({
      workflow: {
        ...(body.workflow as Record<string, unknown>),
        workflowId: "wf-new",
        revision: 1,
      },
    }),
  });
  renderApp(backend, "#/workflows");
  const nameInput = await screen.findByLabelText("Workflow name");
  fireEvent.input(nameInput, { target: { value: "Deploy check" } });
  const saveButton = screen.getByRole("button", { name: "Save" });
  await waitFor(() =>
    expect((saveButton as HTMLButtonElement).disabled).toBe(false),
  );
  fireEvent.click(saveButton);
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual(
      expect.objectContaining({
        session: "one",
        organizationId: "org",
        path: "/delino.sandflow.v1.WorkflowService/SaveWorkflow",
        body: {
          workflow: expect.objectContaining({
            name: "Deploy check",
            runnerProfileId: "prof-default",
          }),
        },
      }),
    ),
  );
});

test("aggregates waiting sessions and workflow approvals in the unified Inbox", async () => {
  const backend = signedIn({
    ListSessions: () => ({
      sessions: [
        {
          sessionId: "s",
          label: "Confirm command",
          state: "SESSION_STATE_WAITING_FOR_INPUT",
        },
      ],
    }),
    ListWorkflows: () => ({
      workflows: [{ workflowId: "wf-1", name: "Release Prep" }],
    }),
    ListRuns: () => ({
      runs: [
        {
          runId: "run-1",
          workflowId: "wf-1",
          status: "STATUS_WAITING",
        },
      ],
    }),
    GetRun: () => ({
      run: {
        runId: "run-1",
        workflowId: "wf-1",
        status: "STATUS_WAITING",
        steps: [
          {
            stepId: "step-1",
            name: "Deploy staging",
            kind: "KIND_APPROVAL",
            status: "STATUS_WAITING",
            payloadJson: "Promote build #42?",
          },
        ],
      },
    }),
    Intervene: () => ({ run: { runId: "run-1" } }),
    ListRequests: () => ({ requests: [] }),
  });
  renderApp(backend, "#/inbox");
  expect(
    (await screen.findAllByText("Confirm command")).length,
  ).toBeGreaterThan(0);
  const approvalBtn = await screen.findByRole("button", {
    name: /Deploy staging/,
  });
  fireEvent.click(approvalBtn);
  fireEvent.click(await screen.findByRole("button", { name: /Approve/ }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      organizationId: "org",
      path: "/delino.sandflow.v1.WorkflowService/Intervene",
      body: {
        runId: "run-1",
        stepId: "step-1",
        action: "ACTION_APPROVE",
      },
    }),
  );
});

test("starts a session with a selectable profile and opens the conversation", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRunnerProfiles: () => ({
      profiles: [
        { runnerProfileId: "hidden", name: "Hidden", allowed: true },
        { runnerProfileId: "blocked", name: "Blocked", selectable: true },
        {
          runnerProfileId: "p",
          name: "Builder",
          selectable: true,
          allowed: true,
        },
      ],
    }),
    CreateSession: () => ({ session: { sessionId: "created" } }),
    GetSession: () => ({
      session: { sessionId: "created", label: "Started session" },
    }),
    ListSessionEvents: () => ({}),
  });
  renderApp(backend, "#/sessions/new");
  const field = await screen.findByLabelText("First message");
  fireEvent.input(field, { target: { value: "Check the tests" } });
  fireEvent.click(screen.getByRole("button", { name: "Start a session" }));
  expect(await screen.findByText("Started session")).toBeTruthy();
  expect(backend.argsOf("sand_rpc")).toContainEqual({
    session: "one",
    path: "/delino.sandcrew.v1.SessionService/CreateSession",
    body: {
      organizationId: "org",
      runnerProfileId: "p",
      vendor: "AGENT_VENDOR_CLAUDE_CODE",
      permissionMode: "PERMISSION_MODE_AUTO_APPROVE",
      firstMessage: "Check the tests",
      clientRequestId: expect.stringMatching(/^[a-f0-9]{8}-[a-f0-9]{4}-7/),
    },
  });
});

test("switches organizations globally from the sidebar switcher", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org-1",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_PERSONAL",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org-1",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_PERSONAL",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListSessions") {
        const orgId = (body as Record<string, unknown>).organizationId;
        return {
          status: 200,
          body: JSON.stringify({
            sessions: [
              {
                sessionId: `s-${orgId}`,
                label: orgId === "org-2" ? "Platform deploy" : "Eng task",
                state: "SESSION_STATE_RUNNING",
              },
            ],
          }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/sessions");
  expect(await screen.findByText("Eng task")).toBeTruthy();
  const switcher = screen.getByRole("combobox", { name: "Organization" });
  fireEvent.click(switcher);
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  expect(await screen.findByText("Platform deploy")).toBeTruthy();
});

test("leaves an open session and reloads new-session profiles on organization changes", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org-1",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_PERSONAL",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org-1",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_PERSONAL",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListSessionSecrets") {
        return { status: 200, body: JSON.stringify({ secrets: [] }) };
      }
      if (name === "ListSessions") {
        const orgId = (body as Record<string, unknown>).organizationId;
        return {
          status: 200,
          body: JSON.stringify({
            sessions: [
              {
                sessionId: `s-${orgId}`,
                label: orgId === "org-2" ? "Platform deploy" : "Eng task",
                state: "SESSION_STATE_RUNNING",
              },
            ],
          }),
        };
      }
      if (name === "GetSession") {
        return {
          status: 200,
          body: JSON.stringify({
            session: {
              sessionId: "s-org-1",
              label: "Eng task",
              state: "SESSION_STATE_RUNNING",
            },
          }),
        };
      }
      if (name === "ListSessionEvents") {
        return { status: 200, body: JSON.stringify({ events: [] }) };
      }
      if (name === "ListRunnerProfiles") {
        const orgId = (body as Record<string, unknown>).organizationId;
        return {
          status: 200,
          body: JSON.stringify({
            profiles: [
              {
                runnerProfileId: `p-${orgId}`,
                name: orgId === "org-2" ? "Platform runner" : "Eng runner",
                allowed: true,
                selectable: true,
              },
            ],
          }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/sessions/s-org-1");
  expect(await screen.findByRole("heading", { name: "Eng task" })).toBeTruthy();

  fireEvent.click(screen.getByRole("combobox", { name: "Organization" }));
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  expect(await screen.findByText("Platform deploy")).toBeTruthy();
  expect(window.location.hash).toBe("#/sessions");

  window.location.hash = "#/sessions/new";
  fireEvent(window, new HashChangeEvent("hashchange"));
  expect(await screen.findByText("Platform runner")).toBeTruthy();

  fireEvent.click(screen.getByRole("combobox", { name: "Organization" }));
  fireEvent.click(await screen.findByRole("option", { name: "Engineering" }));
  expect(await screen.findByText("Eng runner")).toBeTruthy();
  expect(window.location.hash).toBe("#/sessions/new");
});

test("opens the command palette with Cmd+K and navigates to Settings", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
  });
  renderApp(backend, "#/sessions");
  await screen.findByText("You have no sessions yet");
  fireEvent.keyDown(window, { key: "k", metaKey: true });
  const dialog = await screen.findByRole("dialog");
  const search = within(dialog).getByLabelText("Search commands");
  fireEvent.input(search, { target: { value: "Settings" } });
  const option = await within(dialog).findByRole("button", {
    name: /Settings/,
  });
  fireEvent.click(option);
  expect(await screen.findByRole("heading", { name: "Settings" })).toBeTruthy();
});

test("formats credits and USD with exact bigint precision", () => {
  expect(formatCredits(1_000_000n, "en")).toBe("1,000");
  expect(formatCredits(1n, "en")).toBe("0.001");
  expect(formatCredits(-1_500n, "en")).toBe("-1.5");
  expect(formatUsd(10_000_000n, "en")).toBe("$10.00");
});

test("shows the platform family in words, not as the raw IPC value", async () => {
  renderApp(
    new FakeBackend().on("app_info", () => ({
      version: "0.0.1",
      runtime: "wry",
      platform: "mobile",
      os: "android",
    })),
    "#/settings",
  );
  expect(await screen.findByText("Mobile (android)")).toBeTruthy();
});

test("shows the chosen language while its catalog still loads", async () => {
  renderApp(new FakeBackend(), "#/settings");
  const select = await screen.findByRole("combobox", { name: "Language" });
  fireEvent.click(select);
  const korean = await screen.findByRole("option", { name: "한국어" });
  fireEvent.click(korean);
  expect(select.textContent).toContain("한국어");
  await waitFor(() => expect(document.documentElement.lang).toBe("ko"));
});

test("applies the saved theme preference on startup without opening Settings", async () => {
  window.localStorage.setItem("delino.theme", "dark");
  try {
    const backend = signedIn({
      ListSessions: () => ({ sessions: [] }),
    });
    renderApp(backend, "#/sessions");
    await screen.findByText("You have no sessions yet");
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
  } finally {
    window.localStorage.removeItem("delino.theme");
    document.documentElement.removeAttribute("data-theme");
  }
});

test("treats Starting, Running, and WaitingForPermission local runs as busy", () => {
  expect(isLocalRunBusy(RunStatus.Starting)).toBe(true);
  expect(isLocalRunBusy(RunStatus.Running)).toBe(true);
  expect(isLocalRunBusy(RunStatus.WaitingForPermission)).toBe(true);
  expect(isLocalRunBusy(RunStatus.Idle)).toBe(false);
  expect(isLocalRunBusy(RunStatus.Completed)).toBe(false);
});

test("only reuses a local BYOA session ID when agent and directory match", () => {
  const prev = {
    sessionId: "sess-1",
    request: {
      agent: AgentId.CLAUDE_CODE,
      workingDirectory: "/work/repo-a",
      prompt: "hi",
    },
  };
  expect(resumableSessionId(prev, AgentId.CLAUDE_CODE, "/work/repo-a")).toBe(
    "sess-1",
  );
  expect(
    resumableSessionId(prev, AgentId.CODEX, "/work/repo-a"),
  ).toBeUndefined();
  expect(
    resumableSessionId(prev, AgentId.CLAUDE_CODE, "/work/repo-b"),
  ).toBeUndefined();
  expect(
    resumableSessionId(
      { sessionId: "", request: prev.request },
      AgentId.CLAUDE_CODE,
      "/work/repo-a",
    ),
  ).toBeUndefined();
});

test("opens the native BYOA folder picker without requiring a typed path", async () => {
  const backend = new FakeBackend()
    .on("byoa_dirs_read", () => [])
    .on("byoa_dirs_add", () => ["/Users/test/project"]);
  renderApp(backend, "#/settings");
  const addButton = await screen.findByRole("button", {
    name: /\+ Add folder/,
  });
  expect((addButton as HTMLButtonElement).disabled).toBe(false);
  fireEvent.click(addButton);
  expect(await screen.findByText("/Users/test/project")).toBeTruthy();
  expect(backend.argsOf("byoa_dirs_add")).toEqual([{}]);
});

test("resets chat draft state when switching sessions from the cockpit rail", async () => {
  const backend = signedIn({
    ListSessions: () => ({
      sessions: [
        {
          sessionId: "s-1",
          label: "First task",
          state: "SESSION_STATE_RUNNING",
        },
        {
          sessionId: "s-2",
          label: "Second task",
          state: "SESSION_STATE_RUNNING",
        },
      ],
    }),
    GetSession: (body) => ({
      session: {
        sessionId: body.sessionId,
        label: body.sessionId === "s-2" ? "Second task" : "First task",
        state: "SESSION_STATE_RUNNING",
      },
    }),
    ListSessionEvents: () => ({ events: [] }),
  });
  renderApp(backend, "#/sessions/s-1");
  const field = (await screen.findByLabelText(
    "Message",
  )) as HTMLTextAreaElement;
  fireEvent.input(field, { target: { value: "Draft for first session" } });
  expect(field.value).toBe("Draft for first session");

  fireEvent.click(screen.getByRole("link", { name: /Second task/ }));
  expect(
    await screen.findByRole("heading", { name: "Second task" }),
  ).toBeTruthy();
  const nextField = (await screen.findByLabelText(
    "Message",
  )) as HTMLTextAreaElement;
  expect(nextField.value).toBe("");
});

test("labels organization secrets in the session inspector as available secrets", async () => {
  const backend = signedIn({
    ListSessions: () => ({
      sessions: [
        { sessionId: "s-1", label: "Inspect", state: "SESSION_STATE_RUNNING" },
      ],
    }),
    GetSession: () => ({
      session: {
        sessionId: "s-1",
        label: "Inspect",
        state: "SESSION_STATE_RUNNING",
      },
    }),
    ListSessionEvents: () => ({ events: [] }),
    ListSessionSecrets: () => ({
      secrets: [{ sessionSecretId: "sec-1", name: "NPM_TOKEN" }],
    }),
  });
  renderApp(backend, "#/sessions/s-1");
  expect(
    await screen.findByRole("heading", { name: "Available secrets" }),
  ).toBeTruthy();
  expect(await screen.findByText("NPM_TOKEN")).toBeTruthy();
  const manage = screen.getByRole("link", { name: "Manage" });
  expect(manage.getAttribute("href")).toBe("#/admin/credentials");
  fireEvent.click(manage);
  await screen.findByRole("tab", {
    name: "Credentials & secrets",
    selected: true,
  });
});

test("opens native Compute profiles when no runner profile is available", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRunnerProfiles: () => ({ profiles: [] }),
    ListRequests: () => ({ requests: [] }),
  });
  renderApp(backend, "#/sessions/new");
  const button = await screen.findByRole("button", {
    name: "Manage runner profiles",
  });
  fireEvent.click(button);
  expect(window.location.hash).toBe("#/compute/profiles");
  expect(
    (await screen.findByRole("tab", { name: "Profiles (0)" })).getAttribute(
      "aria-selected",
    ),
  ).toBe("true");
});

test("requests FAILED and EXPIRED states when loading SandRun alerts in Inbox", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({
      requests: [
        {
          requestId: "req-fail",
          sourceKey: "nightly-build",
          state: "REQUEST_STATE_FAILED",
          startAttempts: 1,
        },
      ],
    }),
  });
  renderApp(backend, "#/inbox");
  expect((await screen.findAllByText("nightly-build")).length).toBeGreaterThan(
    0,
  );
  expect(backend.argsOf("sand_rpc")).toContainEqual({
    session: "one",
    path: "/delino.sandrun.v1.WorkService/ListRequests",
    body: {
      organizationId: "org",
      states: ["REQUEST_STATE_FAILED", "REQUEST_STATE_EXPIRED"],
      includeEnded: true,
    },
  });
});

test("gates SandCrew inbox queries by product access and isolates SandCrew errors from SandRun alerts", async () => {
  // 1. Member with SandRun grant only should not call ListSessions and still sees alerts.
  const sandrunOnly = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path }) => {
      const name = String(path).split("/").at(-1)!;
      const org = {
        organizationId: "org",
        name: "Ops",
        slug: "ops",
        kind: "ORGANIZATION_KIND_TEAM",
        membership: {
          membershipId: "m-1",
          userId: "u-1",
          role: "ORGANIZATION_ROLE_MEMBER",
          grants: [
            {
              product: "PRODUCT_SANDRUN",
              role: "PRODUCT_ROLE_MEMBER",
            },
          ],
        },
      };
      if (name === "EnsurePersonalOrganization") {
        return { status: 200, body: JSON.stringify({ organization: org }) };
      }
      if (name === "ListOrganizations") {
        return { status: 200, body: JSON.stringify({ organizations: [org] }) };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListRequests") {
        return {
          status: 200,
          body: JSON.stringify({
            requests: [
              {
                requestId: "req-1",
                sourceKey: "ops-alert",
                state: "REQUEST_STATE_FAILED",
                startAttempts: 1,
              },
            ],
          }),
        };
      }
      throw { code: "permission-denied" };
    });

  const view = renderApp(sandrunOnly, "#/inbox");
  expect((await screen.findAllByText("ops-alert")).length).toBeGreaterThan(0);
  expect(
    sandrunOnly
      .argsOf("sand_rpc")
      .some(
        (call) =>
          call.path === "/delino.sandcrew.v1.SessionService/ListSessions",
      ),
  ).toBe(false);
  view.unmount();

  // 2. When SandCrew fails, SandRun alerts remain visible in All and Alerts tabs.
  const sandcrewFails = signedIn({
    ListSessions: () => {
      throw { code: "internal" };
    },
    ListRequests: () => ({
      requests: [
        {
          requestId: "req-2",
          sourceKey: "deploy-alert",
          state: "REQUEST_STATE_EXPIRED",
          startAttempts: 1,
        },
      ],
    }),
  });
  renderApp(sandcrewFails, "#/inbox");
  expect((await screen.findAllByText("deploy-alert")).length).toBeGreaterThan(
    0,
  );
  expect(
    await screen.findByText("DeliDev could not do this. Try again."),
  ).toBeTruthy();
});

test("preserves Enter activation on focused buttons inside Inbox instead of hijacking navigation", async () => {
  const backend = signedIn({
    ListSessions: () => ({
      sessions: [
        {
          sessionId: "s-1",
          label: "First waiting",
          state: "SESSION_STATE_WAITING_FOR_INPUT",
        },
        {
          sessionId: "s-2",
          label: "Second waiting",
          state: "SESSION_STATE_WAITING_FOR_INPUT",
        },
      ],
    }),
    ListRequests: () => ({ requests: [] }),
  });
  renderApp(backend, "#/inbox");
  const secondBtn = await screen.findByRole("button", {
    name: /Second waiting/,
  });
  secondBtn.focus();
  fireEvent.keyDown(secondBtn, { key: "Enter" });
  expect(window.location.hash).toBe("#/inbox");

  // Pressing Enter on a non-interactive target still opens the selected item.
  fireEvent.keyDown(document.body, { key: "Enter" });
  expect(window.location.hash).toBe("#/sessions/s-1");
});

test("surfaces failed resume and approval actions in Inbox", async () => {
  const backend = signedIn({
    ListSessions: () => ({
      sessions: [
        {
          sessionId: "s-paused",
          label: "Paused task",
          state: "SESSION_STATE_PAUSED",
        },
      ],
    }),
    ResumeSession: () => {
      throw { code: "internal" };
    },
    ListWorkflows: () => ({
      workflows: [{ workflowId: "wf-1", name: "Deploy" }],
    }),
    ListRuns: () => ({
      runs: [{ runId: "run-1", workflowId: "wf-1", status: "STATUS_WAITING" }],
    }),
    GetRun: () => ({
      run: {
        runId: "run-1",
        workflowId: "wf-1",
        status: "STATUS_WAITING",
        steps: [
          {
            stepId: "step-1",
            name: "Ship prod",
            kind: "KIND_APPROVAL",
            status: "STATUS_WAITING",
            payloadJson: "Proceed?",
          },
        ],
      },
    }),
    Intervene: () => {
      throw { code: "internal" };
    },
    ListRequests: () => ({ requests: [] }),
  });

  renderApp(backend, "#/inbox");
  fireEvent.click(await screen.findByRole("button", { name: "Resume" }));
  expect(
    (await screen.findAllByText("DeliDev could not do this. Try again."))
      .length,
  ).toBeGreaterThan(0);

  fireEvent.click(await screen.findByRole("button", { name: /Ship prod/ }));
  fireEvent.click(await screen.findByRole("button", { name: /Approve/ }));
  expect(
    (await screen.findAllByText("DeliDev could not do this. Try again."))
      .length,
  ).toBeGreaterThan(0);
});

test("switches organizations from the mobile More drawer", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org-1",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_PERSONAL",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org-1",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_PERSONAL",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListSessions") {
        const orgId = (body as Record<string, unknown>).organizationId;
        return {
          status: 200,
          body: JSON.stringify({
            sessions: [
              {
                sessionId: `s-${orgId}`,
                label: orgId === "org-2" ? "Platform deploy" : "Eng task",
                state: "SESSION_STATE_RUNNING",
              },
            ],
          }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/sessions");
  expect(await screen.findByText("Eng task")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "More" }));
  const drawer = await screen.findByRole("dialog", { name: "More" });
  const switcher = within(drawer).getByRole("combobox", {
    name: "Organization",
  });
  fireEvent.click(switcher);
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  expect(await screen.findByText("Platform deploy")).toBeTruthy();
  await waitFor(() =>
    expect(screen.queryByRole("dialog", { name: "More" })).toBeNull(),
  );
});

test("paginates SandFlow workflows and runs when loading Inbox approvals", async () => {
  const firstPageWorkflows = Array.from({ length: 11 }, (_, idx) => ({
    workflowId: `wf-${idx + 1}`,
    name: `Workflow ${idx + 1}`,
  }));
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    ListWorkflows: (body) =>
      body.pageToken === "wf-page-2"
        ? {
            workflows: [{ workflowId: "wf-12", name: "Paged Release" }],
          }
        : {
            workflows: firstPageWorkflows,
            nextPageToken: "wf-page-2",
          },
    ListRuns: (body) => {
      if (body.workflowId !== "wf-12") return { runs: [] };
      return body.pageToken === "run-page-2"
        ? {
            runs: [
              {
                runId: "run-older",
                workflowId: "wf-12",
                status: "STATUS_WAITING",
              },
            ],
          }
        : {
            runs: [
              {
                runId: "run-newer",
                workflowId: "wf-12",
                status: "STATUS_SUCCEEDED",
              },
            ],
            nextPageToken: "run-page-2",
          };
    },
    GetRun: (body) => ({
      run: {
        runId: body.runId,
        workflowId: "wf-12",
        status: "STATUS_WAITING",
        steps: [
          {
            stepId: "step-older",
            name: "Approve paged rollout",
            kind: "KIND_APPROVAL",
            status: "STATUS_WAITING",
            payloadJson: "Ship paged release?",
          },
        ],
      },
    }),
  });

  renderApp(backend, "#/inbox");
  expect(
    await screen.findByRole("button", { name: /Approve paged rollout/ }),
  ).toBeTruthy();
  expect(
    backend
      .argsOf("sand_rpc")
      .some(
        (call) =>
          call.path === "/delino.sandflow.v1.WorkflowService/ListWorkflows" &&
          (call.body as Record<string, unknown>).pageToken === "wf-page-2",
      ),
  ).toBe(true);
  expect(
    backend
      .argsOf("sand_rpc")
      .some(
        (call) =>
          call.path === "/delino.sandflow.v1.WorkflowService/ListRuns" &&
          (call.body as Record<string, unknown>).workflowId === "wf-12" &&
          (call.body as Record<string, unknown>).pageToken === "run-page-2",
      ),
  ).toBe(true);
});

test("preserves Enter activation and syncs highlight for focused command palette buttons", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
  });
  renderApp(backend, "#/sessions");
  await screen.findByText("You have no sessions yet");

  fireEvent.keyDown(window, { key: "k", metaKey: true });
  const dialog = await screen.findByRole("dialog");
  const inboxBtn = within(dialog).getByRole("button", { name: /^Inbox/ });

  act(() => {
    inboxBtn.focus();
  });
  expect(inboxBtn.getAttribute("aria-current")).toBe("true");

  const enterOnButton = new KeyboardEvent("keydown", {
    key: "Enter",
    bubbles: true,
    cancelable: true,
  });
  inboxBtn.dispatchEvent(enterOnButton);
  expect(enterOnButton.defaultPrevented).toBe(false);
  expect(window.location.hash).toBe("#/sessions");

  // ArrowDown while focused on a command button moves both highlight and focus.
  fireEvent.keyDown(inboxBtn, { key: "ArrowDown" });
  const sessionsBtn = within(dialog).getByRole("button", {
    name: /^Sessions/,
  });
  expect(sessionsBtn.getAttribute("aria-current")).toBe("true");
  expect(document.activeElement).toBe(sessionsBtn);

  // Focusing Inbox again and pressing Enter in the search input runs Inbox.
  act(() => {
    inboxBtn.focus();
  });
  const searchInput = within(dialog).getByLabelText("Search commands");
  fireEvent.keyDown(searchInput, { key: "Enter" });
  expect(window.location.hash).toBe("#/inbox");
});

test("counts changed lines accurately in the session Changed files inspector", async () => {
  expect(countDiffLines("a\nb\n", "a\nc\n")).toEqual({ added: 1, removed: 1 });
  expect(countDiffLines(undefined, "a\nb\n")).toEqual({ added: 2, removed: 0 });
  expect(countDiffLines("a\nb\n", "")).toEqual({ added: 0, removed: 2 });
  expect(countDiffLines("a\nb\n", "a\nb\n")).toEqual({ added: 0, removed: 0 });
  expect(countDiffLines("a\r\nb\r\n", "a\r\nc\r\n")).toEqual({
    added: 1,
    removed: 1,
  });
  expect(countDiffLines("a\nb\nc\nd\n", "a\nx\nb\ny\nd\n")).toEqual({
    added: 2,
    removed: 1,
  });

  const backend = signedIn({
    ListSessions: () => ({
      sessions: [
        {
          sessionId: "s-diff",
          label: "Diff check",
          state: "SESSION_STATE_RUNNING",
        },
      ],
    }),
    GetSession: () => ({
      session: {
        sessionId: "s-diff",
        label: "Diff check",
        state: "SESSION_STATE_RUNNING",
      },
    }),
    ListSessionEvents: () => ({
      events: [
        {
          sequence: "1",
          toolCall: {
            toolCallId: "tc-1",
            title: "Edit file",
            content: [
              {
                diff: {
                  path: "src/example.ts",
                  oldText: "a\nb\n",
                  newText: "a\nc\n",
                },
              },
            ],
          },
        },
      ],
      nextSequence: "0",
    }),
  });

  const { container } = renderApp(backend, "#/sessions/s-diff");
  const inspector = await screen.findByRole("complementary", {
    name: "Context",
  });
  expect(await within(inspector).findByText("src/example.ts")).toBeTruthy();
  expect(within(inspector).getByText("+1")).toBeTruthy();
  expect(within(inspector).getByText("−1")).toBeTruthy();
  const [tool] = Array.from(
    container.querySelectorAll<HTMLElement>(".chat-tool"),
  );
  expect(tool).toBeTruthy();
  expect(within(tool!).getByText("Edit file")).toBeTruthy();
  fireEvent.click(
    within(tool!).getByRole("button", { name: "src/example.ts" }),
  );
  expect(tool!.querySelector(".diff-added")?.textContent).toBe("+ a\nc\n");
});

function diffContent(oldText: string, newText: string) {
  return create(ToolCallContentSchema, {
    content: {
      case: "diff",
      value: create(DiffSchema, { path: "a.go", oldText, newText }),
    },
  });
}

function toolCall(toolCallId: string, content: ReturnType<typeof diffContent>) {
  return create(TranscriptEventSchema, {
    event: {
      case: "toolCall",
      value: create(ToolCallSchema, { toolCallId, content: [content] }),
    },
  });
}

function toolCallUpdate(
  toolCallId: string,
  content?: ReturnType<typeof diffContent>[],
) {
  return create(TranscriptEventSchema, {
    event: {
      case: "toolCallUpdate",
      value: create(ToolCallUpdateSchema, {
        toolCallId,
        content:
          content === undefined
            ? undefined
            : create(ToolCallContentListSchema, { items: content }),
      }),
    },
  });
}

test("counts repeated tool call diffs once in Changed files totals", () => {
  const diff = diffContent("a\n", "b\n");

  expect(
    summarizeDiffs([toolCall("c1", diff), toolCallUpdate("c1", [diff])]),
  ).toEqual([{ path: "a.go", added: 1, removed: 1 }]);
});

test("clears a tool call diff when an update replaces content with an empty list", () => {
  const diff = diffContent("a\n", "b\n");

  expect(
    summarizeDiffs([toolCall("c1", diff), toolCallUpdate("c1", [])]),
  ).toEqual([]);
});

test("counts replacement diff content for a tool call", () => {
  const original = diffContent("a\n", "b\n");
  const replacement = diffContent("a\n", "c\nd\n");

  expect(
    summarizeDiffs([
      toolCall("c1", original),
      toolCallUpdate("c1", [replacement]),
    ]),
  ).toEqual([{ path: "a.go", added: 2, removed: 1 }]);
});

test("counts diffs from separate tool calls on the same path", () => {
  const diff = diffContent("a\n", "b\n");

  expect(summarizeDiffs([toolCall("c1", diff), toolCall("c2", diff)])).toEqual([
    { path: "a.go", added: 2, removed: 2 },
  ]);
});

test("keeps earlier content when a tool call update omits content", () => {
  const diff = diffContent("a\n", "b\n");

  expect(summarizeDiffs([toolCall("c1", diff), toolCallUpdate("c1")])).toEqual([
    { path: "a.go", added: 1, removed: 1 },
  ]);
});

test("keeps the single tool call diff totals", () => {
  const diff = diffContent("a\n", "b\n");

  expect(summarizeDiffs([toolCall("c1", diff)])).toEqual([
    { path: "a.go", added: 1, removed: 1 },
  ]);
});

function transcriptDiff(oldText: string, newText: string) {
  return { diff: { path: "a.go", oldText, newText } };
}

type TranscriptEventFixture = { sequence: string } & Record<string, unknown>;

function renderTranscript(events: TranscriptEventFixture[]) {
  const session = {
    sessionId: "s-transcript",
    label: "Transcript check",
    state: "SESSION_STATE_RUNNING",
  };
  const backend = signedIn({
    ListSessions: () => ({ sessions: [session] }),
    GetSession: () => ({ session }),
    ListSessionEvents: ({ afterSequence }) => ({
      events: events.filter(
        (event) => BigInt(event.sequence) > BigInt(String(afterSequence ?? 0)),
      ),
    }),
  });
  return renderApp(backend, "#/sessions/s-transcript");
}

function chatToolRows(container: HTMLElement): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(".chat-tool"));
}

test("shows a repeated tool call diff once in the transcript", async () => {
  const diff = transcriptDiff("a\n", "b\n");
  const { container } = renderTranscript([
    { sequence: "1", toolCall: { toolCallId: "c1", content: [diff] } },
    {
      sequence: "2",
      toolCallUpdate: { toolCallId: "c1", content: { items: [diff] } },
    },
  ]);

  await screen.findByRole("heading", { name: "Transcript check" });
  await waitFor(() => expect(chatToolRows(container)).toHaveLength(1));
  const [tool] = chatToolRows(container);
  expect(tool!.querySelectorAll(".chat-diff-disclosure")).toHaveLength(1);
  expect(within(tool!).getByRole("button", { name: "a.go" })).toBeTruthy();
});

test("replaces an earlier transcript diff with the latest update content", async () => {
  const { container } = renderTranscript([
    {
      sequence: "1",
      toolCall: { toolCallId: "c1", content: [transcriptDiff("a\n", "b\n")] },
    },
    {
      sequence: "2",
      toolCallUpdate: {
        toolCallId: "c1",
        content: { items: [transcriptDiff("a\n", "c\nd\n")] },
      },
    },
  ]);

  await screen.findByRole("heading", { name: "Transcript check" });
  await waitFor(() => expect(chatToolRows(container)).toHaveLength(1));
  const [tool] = chatToolRows(container);
  expect(tool!.querySelectorAll(".chat-diff-disclosure")).toHaveLength(1);
  fireEvent.click(within(tool!).getByRole("button", { name: "a.go" }));
  expect(tool!.querySelector(".diff-added")?.textContent).toBe("+ c\nd\n");
  expect(tool!.textContent).not.toContain("b\n");
});

test("clears a transcript tool call diff when an update replaces content with an empty list", async () => {
  const { container } = renderTranscript([
    {
      sequence: "1",
      toolCall: { toolCallId: "c1", content: [transcriptDiff("a\n", "b\n")] },
    },
    {
      sequence: "2",
      toolCallUpdate: { toolCallId: "c1", content: { items: [] } },
    },
  ]);

  await screen.findByRole("heading", { name: "Transcript check" });
  expect(await screen.findByText(source["chat.transcript.empty"])).toBeTruthy();
  expect(chatToolRows(container)).toHaveLength(0);
});

test("keeps a transcript tool call diff when an update omits content", async () => {
  const { container } = renderTranscript([
    {
      sequence: "1",
      toolCall: { toolCallId: "c1", content: [transcriptDiff("a\n", "b\n")] },
    },
    {
      sequence: "2",
      toolCallUpdate: {
        toolCallId: "c1",
        status: "TOOL_CALL_STATUS_COMPLETED",
      },
    },
  ]);

  await screen.findByRole("heading", { name: "Transcript check" });
  await waitFor(() => expect(chatToolRows(container)).toHaveLength(1));
  const [tool] = chatToolRows(container);
  expect(tool!.querySelectorAll(".chat-diff-disclosure")).toHaveLength(1);
  fireEvent.click(within(tool!).getByRole("button", { name: "a.go" }));
  expect(tool!.querySelector(".diff-added")?.textContent).toBe("+ b\n");
});

test("shows a tool call's latest title once in the transcript", async () => {
  const { container } = renderTranscript([
    { sequence: "1", toolCall: { toolCallId: "c1", title: "Edit a.go" } },
    {
      sequence: "2",
      toolCallUpdate: { toolCallId: "c1", title: "Edit a.go (done)" },
    },
  ]);

  await screen.findByRole("heading", { name: "Transcript check" });
  await waitFor(() => expect(chatToolRows(container)).toHaveLength(1));
  const [tool] = chatToolRows(container);
  expect(tool!.querySelector(".chat-tool-title")?.textContent).toBe(
    "Edit a.go (done)",
  );
  expect(screen.queryByText("Edit a.go")).toBeNull();
});

test("shows separate transcript diffs for tool calls on the same path", async () => {
  const diff = transcriptDiff("a\n", "b\n");
  const { container } = renderTranscript([
    { sequence: "1", toolCall: { toolCallId: "c1", content: [diff] } },
    { sequence: "2", toolCall: { toolCallId: "c2", content: [diff] } },
  ]);

  await screen.findByRole("heading", { name: "Transcript check" });
  await waitFor(() => expect(chatToolRows(container)).toHaveLength(2));
  for (const tool of chatToolRows(container)) {
    expect(tool.querySelectorAll(".chat-diff-disclosure")).toHaveLength(1);
    expect(within(tool).getByRole("button", { name: "a.go" })).toBeTruthy();
  }
});

test("keeps transcript messages, tool calls, and permissions in event order", async () => {
  const { container } = renderTranscript([
    {
      sequence: "1",
      agentMessageChunk: { content: { text: "Before" } },
    },
    {
      sequence: "2",
      toolCall: {
        toolCallId: "c1",
        title: "Edit a.go",
        content: [transcriptDiff("a\n", "b\n")],
      },
    },
    {
      sequence: "3",
      permissionRequest: {
        permissionRequestId: "p1",
        toolCallId: "c1",
        options: [
          {
            optionId: "allow",
            name: "Allow once",
            kind: "PERMISSION_OPTION_KIND_ALLOW_ONCE",
          },
        ],
      },
    },
    {
      sequence: "4",
      agentMessageChunk: { content: { text: "After" } },
    },
  ]);

  await screen.findByRole("heading", { name: "Transcript check" });
  await waitFor(() =>
    expect(container.querySelectorAll(".chat-stream > li")).toHaveLength(4),
  );
  const rows = Array.from(
    container.querySelectorAll<HTMLElement>(".chat-stream > li"),
  );
  expect(rows.map((row) => row.className)).toEqual([
    "chat-message chat-agent",
    "chat-tool",
    "chat-permission chat-permission-pending",
    "chat-message chat-agent",
  ]);
  expect(rows[0]!.textContent).toContain("Before");
  expect(rows[1]!.querySelector(".chat-tool-title")?.textContent).toBe(
    "Edit a.go",
  );
  expect(rows[3]!.textContent).toContain("After");
});

test("invites organization members and creates session secrets in Workspace Admin", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListOrganizationMembers: () => ({
      members: [
        {
          membershipId: "m-1",
          userId: "user-alice",
          role: "ORGANIZATION_ROLE_MEMBER",
          grants: [],
        },
      ],
    }),
    InviteOrganizationMember: () => ({ invitationId: "inv-123" }),
    ListVendorCredentials: () => ({ credentials: [] }),
    SetSessionSecret: () => ({
      secret: { sessionSecretId: "sec-1", name: "API_TOKEN" },
    }),
  });

  renderApp(backend, "#/admin");
  expect(await screen.findByText("user-alice")).toBeTruthy();
  fireEvent.click(screen.getAllByRole("button", { name: /Invite member/ })[0]!);
  const inviteDialog = await screen.findByRole("dialog");
  fireEvent.input(within(inviteDialog).getByLabelText("Email address"), {
    target: { value: "bob@delino.io" },
  });
  fireEvent.click(
    within(inviteDialog).getByRole("button", { name: "Create invitation" }),
  );
  expect(await screen.findByText("inv-123")).toBeTruthy();

  fireEvent.click(screen.getByRole("tab", { name: "Credentials & secrets" }));
  fireEvent.click(
    await screen.findByRole("button", { name: /Add session secret/ }),
  );
  const secretDialog = await screen.findByRole("dialog");
  fireEvent.input(
    within(secretDialog).getByLabelText("Environment variable name"),
    { target: { value: "API_TOKEN" } },
  );
  fireEvent.input(within(secretDialog).getByLabelText("Secret value"), {
    target: { value: "super-secret" },
  });
  fireEvent.click(within(secretDialog).getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual(
      expect.objectContaining({
        path: "/delino.sandcrew.v1.CredentialService/SetSessionSecret",
        body: expect.objectContaining({
          organizationId: "org",
          name: "API_TOKEN",
          value: "super-secret",
          writeMode: "SESSION_SECRET_WRITE_MODE_CREATE",
        }),
      }),
    ),
  );
});

test("preserves unlimited paused-session retention when saving SandCrew settings", async () => {
  const updates: Record<string, unknown>[] = [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListOrganizationMembers: () => ({ members: [] }),
    GetOrganizationSettings: () => ({
      settings: {
        organizationId: "org",
        allowedRunnerProfileIds: [],
        pauseDelay: "1800s",
        pausedSessionRetention: { unlimited: true },
      },
    }),
    UpdateOrganizationSettings: (body) => {
      updates.push(body);
      return { settings: body.settings };
    },
  });

  renderApp(backend, "#/admin");
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew policy" }));
  const unlimitedSwitch = await screen.findByRole("switch", {
    name: "Keep paused sessions indefinitely",
  });
  await waitFor(() =>
    expect(unlimitedSwitch.getAttribute("aria-checked")).toBe("true"),
  );
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(updates).toHaveLength(1));
  expect(
    (updates[0]!.settings as Record<string, unknown>).pausedSessionRetention,
  ).toEqual({ unlimited: true });
});

test("uses CREATE writeMode and handles already_exists when adding a session secret", async () => {
  const calls: Record<string, unknown>[] = [];
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_TEAM",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListSessions") {
        return { status: 200, body: JSON.stringify({ sessions: [] }) };
      }
      if (name === "ListOrganizationMembers") {
        return { status: 200, body: JSON.stringify({ members: [] }) };
      }
      if (name === "ListVendorCredentials") {
        return { status: 200, body: JSON.stringify({ credentials: [] }) };
      }
      if (name === "ListSessionSecrets") {
        return { status: 200, body: JSON.stringify({ secrets: [] }) };
      }
      if (name === "SetSessionSecret") {
        calls.push(body as Record<string, unknown>);
        return {
          status: 409,
          body: JSON.stringify({
            code: "already_exists",
            message: "A session secret with this name already exists.",
          }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/admin");
  fireEvent.click(
    await screen.findByRole("tab", { name: "Credentials & secrets" }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: /Add session secret/ }),
  );
  const dialog = await screen.findByRole("dialog");
  fireEvent.input(within(dialog).getByLabelText("Environment variable name"), {
    target: { value: "EXISTING_TOKEN" },
  });
  fireEvent.input(within(dialog).getByLabelText("Secret value"), {
    target: { value: "new-value" },
  });
  fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls).toHaveLength(1));
  expect(calls[0]).toMatchObject({
    organizationId: "org",
    name: "EXISTING_TOKEN",
    writeMode: "SESSION_SECRET_WRITE_MODE_CREATE",
  });
  expect(
    await within(dialog).findByText(
      "A session secret with this name already exists.",
    ),
  ).toBeTruthy();
});

test("disables product-grant selectors for organization admins while keeping invitations enabled", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_TEAM",
              membership: {
                role: "ORGANIZATION_ROLE_ADMIN",
                grants: [],
              },
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: {
                  role: "ORGANIZATION_ROLE_ADMIN",
                  grants: [],
                },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListSessions") {
        return { status: 200, body: JSON.stringify({ sessions: [] }) };
      }
      if (name === "ListOrganizationMembers") {
        return {
          status: 200,
          body: JSON.stringify({
            members: [
              {
                membershipId: "m-1",
                userId: "user-alice",
                role: "ORGANIZATION_ROLE_MEMBER",
                grants: [],
              },
            ],
          }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/admin");
  expect(await screen.findByText("user-alice")).toBeTruthy();
  expect(
    screen.getAllByRole("button", { name: /Invite member/ }).length,
  ).toBeGreaterThan(0);
  expect(
    screen.getAllByText(/ \(user-alice\)$/).map((label) => label.textContent),
  ).toEqual([
    "SandCrew (user-alice)",
    "SandRun (user-alice)",
    "OwnSand (user-alice)",
    "SandFlow (user-alice)",
  ]);
  const sandcrewGrant = screen.getByRole("combobox", {
    name: "SandCrew (user-alice)",
  }) as HTMLButtonElement;
  expect(sandcrewGrant.disabled).toBe(true);
});

test("hides organization-role selector for organization admins while keeping member removal and allowing owners to change roles", async () => {
  const roleUpdates: Record<string, unknown>[] = [];
  const makeBackend = (callerRole: string) =>
    new FakeBackend()
      .on("sand_status", () => ({ configured: true, session: "one" }))
      .on("sand_rpc", ({ path, body }) => {
        const name = String(path).split("/").at(-1)!;
        const org = {
          organizationId: "org",
          name: "Engineering",
          slug: "engineering",
          kind: "ORGANIZATION_KIND_TEAM",
          membership: {
            role: callerRole,
            grants: [],
          },
        };
        if (name === "EnsurePersonalOrganization") {
          return { status: 200, body: JSON.stringify({ organization: org }) };
        }
        if (name === "ListOrganizations") {
          return {
            status: 200,
            body: JSON.stringify({ organizations: [org] }),
          };
        }
        if (name === "ListBillingAccounts") {
          return {
            status: 200,
            body: JSON.stringify({ billingAccounts: [] }),
          };
        }
        if (name === "ListSessions") {
          return { status: 200, body: JSON.stringify({ sessions: [] }) };
        }
        if (name === "ListOrganizationMembers") {
          return {
            status: 200,
            body: JSON.stringify({
              members: [
                {
                  membershipId: "m-1",
                  userId: "user-alice",
                  role: "ORGANIZATION_ROLE_MEMBER",
                  grants: [],
                },
              ],
            }),
          };
        }
        if (name === "SetOrganizationRole") {
          roleUpdates.push(body as Record<string, unknown>);
          return { status: 200, body: JSON.stringify({}) };
        }
        throw { code: "internal" };
      });

  const adminView = renderApp(
    makeBackend("ORGANIZATION_ROLE_ADMIN"),
    "#/admin",
  );
  expect(await screen.findByText("user-alice")).toBeTruthy();
  expect(
    screen.queryByRole("combobox", { name: "Organization role" }),
  ).toBeNull();
  expect(screen.getByRole("button", { name: "Remove" })).toBeTruthy();
  adminView.unmount();

  renderApp(makeBackend("ORGANIZATION_ROLE_OWNER"), "#/admin");
  expect(await screen.findByText("user-alice")).toBeTruthy();
  const orgRoleSelect = screen.getByRole("combobox", {
    name: "Organization role",
  });
  fireEvent.click(orgRoleSelect);
  fireEvent.click(await screen.findByRole("option", { name: "Admin" }));
  await waitFor(() => expect(roleUpdates).toHaveLength(1));
  expect(roleUpdates[0]).toMatchObject({
    organizationId: "org",
    membershipId: "m-1",
    role: "ORGANIZATION_ROLE_ADMIN",
  });
});

test("restricts team organization renaming to organization owners", async () => {
  const renameRequests: Record<string, unknown>[] = [];
  const makeBackend = (callerRole: string) =>
    new FakeBackend()
      .on("sand_status", () => ({ configured: true, session: "one" }))
      .on("sand_rpc", ({ path, body }) => {
        const name = String(path).split("/").at(-1)!;
        const org = {
          organizationId: "org",
          name: "Engineering",
          slug: "engineering",
          kind: "ORGANIZATION_KIND_TEAM",
          membership: {
            role: callerRole,
            grants: [],
          },
        };
        if (name === "EnsurePersonalOrganization") {
          return { status: 200, body: JSON.stringify({ organization: org }) };
        }
        if (name === "ListOrganizations") {
          return {
            status: 200,
            body: JSON.stringify({ organizations: [org] }),
          };
        }
        if (name === "ListBillingAccounts") {
          return {
            status: 200,
            body: JSON.stringify({ billingAccounts: [] }),
          };
        }
        if (name === "ListSessions") {
          return { status: 200, body: JSON.stringify({ sessions: [] }) };
        }
        if (name === "ListOrganizationMembers") {
          return {
            status: 200,
            body: JSON.stringify({ members: [] }),
          };
        }
        if (name === "RenameOrganization") {
          renameRequests.push(body as Record<string, unknown>);
          return { status: 200, body: JSON.stringify({}) };
        }
        throw { code: "internal" };
      });

  const adminView = renderApp(
    makeBackend("ORGANIZATION_ROLE_ADMIN"),
    "#/admin",
  );
  expect(await screen.findByText("No members found.")).toBeTruthy();
  expect(screen.queryByText("Team settings")).toBeNull();
  expect(screen.queryByLabelText("Organization name")).toBeNull();
  adminView.unmount();

  renderApp(makeBackend("ORGANIZATION_ROLE_OWNER"), "#/admin");
  const teamSection = (await screen.findByText("Team settings")).closest(
    "section",
  )!;
  const nameInput = within(teamSection).getByLabelText("Organization name");
  const saveButton = within(teamSection).getByRole("button", { name: "Save" });
  fireEvent.input(nameInput, { target: { value: "Platform" } });
  fireEvent.click(saveButton);
  await waitFor(() => expect(renameRequests).toHaveLength(1));
  expect(renameRequests[0]).toMatchObject({
    organizationId: "org",
    name: "Platform",
  });
});

test("disables SandCrew settings Save until settings load for the current organization", async () => {
  const resolvers = new Map<
    string,
    (value: { status: number; body: string }) => void
  >();
  const updates: Record<string, unknown>[] = [];
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org-1",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_TEAM",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org-1",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "ListSessions") {
        return { status: 200, body: JSON.stringify({ sessions: [] }) };
      }
      if (name === "ListOrganizationMembers") {
        return { status: 200, body: JSON.stringify({ members: [] }) };
      }
      if (name === "ListRunnerProfiles") {
        return { status: 200, body: JSON.stringify({ profiles: [] }) };
      }
      if (name === "GetOrganizationSettings") {
        const orgId = String((body as Record<string, unknown>).organizationId);
        return new Promise((resolve) => {
          resolvers.set(orgId, resolve);
        });
      }
      if (name === "UpdateOrganizationSettings") {
        updates.push(body as Record<string, unknown>);
        return {
          status: 200,
          body: JSON.stringify({
            settings: (body as Record<string, unknown>).settings,
          }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/admin");
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew policy" }));
  const saveButton = (await screen.findByRole("button", {
    name: "Save",
  })) as HTMLButtonElement;
  expect(saveButton.disabled).toBe(true);

  await waitFor(() => expect(resolvers.has("org-1")).toBe(true));
  resolvers.get("org-1")!({
    status: 200,
    body: JSON.stringify({
      settings: {
        organizationId: "org-1",
        allowedRunnerProfileIds: [],
        pauseDelay: "1800s",
        pausedSessionRetention: { duration: "604800s" },
      },
    }),
  });
  await waitFor(() => expect(saveButton.disabled).toBe(false));

  // Switch organization; Save must disable again until org-2 settings load.
  const switcher = screen.getByRole("combobox", { name: "Organization" });
  fireEvent.click(switcher);
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  await waitFor(() => expect(saveButton.disabled).toBe(true));

  await waitFor(() => expect(resolvers.has("org-2")).toBe(true));
  resolvers.get("org-2")!({
    status: 200,
    body: JSON.stringify({
      settings: {
        organizationId: "org-2",
        allowedRunnerProfileIds: [],
        pauseDelay: "3600s",
        pausedSessionRetention: { unlimited: true },
      },
    }),
  });
  await waitFor(() => expect(saveButton.disabled).toBe(false));
  expect(updates).toHaveLength(0);
});

test("blocks selecting ineligible runner profiles while allowing existing ones to be removed", async () => {
  const updates: Record<string, unknown>[] = [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListOrganizationMembers: () => ({ members: [] }),
    GetOrganizationSettings: () => ({
      settings: {
        organizationId: "org",
        allowedRunnerProfileIds: ["prof-existing-ineligible"],
        pauseDelay: "1800s",
        pausedSessionRetention: { duration: "1209600s" },
      },
    }),
    ListRunnerProfiles: () => ({
      profiles: [
        {
          runnerProfileId: "prof-selectable",
          name: "Linux Small",
          vcpuCount: 4,
          selectable: true,
          ineligibility: [],
        },
        {
          runnerProfileId: "prof-ineligible",
          name: "Windows Ephemeral",
          vcpuCount: 4,
          selectable: false,
          ineligibility: [
            "PROFILE_INELIGIBILITY_GUEST_OS_UNSUPPORTED",
            "PROFILE_INELIGIBILITY_HAS_MAXIMUM_LIFETIME",
          ],
        },
        {
          runnerProfileId: "prof-existing-ineligible",
          name: "Legacy Profile",
          vcpuCount: 2,
          selectable: false,
          ineligibility: ["PROFILE_INELIGIBILITY_HAS_MAXIMUM_LIFETIME"],
        },
      ],
    }),
    UpdateOrganizationSettings: (body) => {
      updates.push(body);
      return { settings: body.settings };
    },
  });

  renderApp(backend, "#/admin");
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew policy" }));
  const blocked = (await screen.findByRole("checkbox", {
    name: /Windows Ephemeral/,
  })) as HTMLButtonElement;
  expect(blocked.disabled).toBe(true);
  expect(
    screen.getByText(/Guest OS is not supported by SandCrew/),
  ).toBeTruthy();

  const existing = screen.getByRole("checkbox", {
    name: /Legacy Profile/,
  }) as HTMLButtonElement;
  await waitFor(() =>
    expect(existing.getAttribute("aria-checked")).toBe("true"),
  );
  expect(existing.disabled).toBe(false);
  fireEvent.click(existing);
  await waitFor(() =>
    expect(existing.getAttribute("aria-checked")).toBe("false"),
  );
  // Once deselected, an ineligible profile cannot be re-added.
  expect(existing.disabled).toBe(true);

  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(updates).toHaveLength(1));
  expect(
    (updates[0]!.settings as Record<string, unknown>).allowedRunnerProfileIds ??
      [],
  ).toEqual([]);
});

test("preserves sub-minute pause delay seconds unless explicitly edited", async () => {
  const updates: Record<string, unknown>[] = [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListOrganizationMembers: () => ({ members: [] }),
    GetOrganizationSettings: () => ({
      settings: {
        organizationId: "org",
        allowedRunnerProfileIds: [],
        pauseDelay: "90s",
        pausedSessionRetention: { duration: "1209600s" },
      },
    }),
    UpdateOrganizationSettings: (body) => {
      updates.push(body);
      return { settings: body.settings };
    },
  });

  renderApp(backend, "#/admin");
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew policy" }));
  expect(await screen.findByText("90s")).toBeTruthy();

  // Toggle retention without editing pause delay.
  fireEvent.click(
    screen.getByRole("switch", { name: "Keep paused sessions indefinitely" }),
  );
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(updates).toHaveLength(1));
  expect(updates[0]!.updateMask).toBe(
    "allowedRunnerProfileIds,pausedSessionRetention",
  );
  expect((updates[0]!.settings as Record<string, unknown>).pauseDelay).toBe(
    "90s",
  );

  // Explicitly editing pause delay includes pause_delay in the update mask.
  const pauseInput = screen.getByLabelText("Idle pause delay (minutes)");
  fireEvent.input(pauseInput, { target: { value: "5" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(updates).toHaveLength(2));
  expect(String(updates[1]!.updateMask)).toContain("pauseDelay");
  expect((updates[1]!.settings as Record<string, unknown>).pauseDelay).toBe(
    "300s",
  );
});

test("displays prepaid credits and submits a top-up without browser checkout", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListBillingAccounts: () => ({
      billingAccounts: [{ billingAccountId: "ba-1", name: "Primary Billing" }],
    }),
    GetBalance: () => ({
      balanceUsdMicros: "50000000",
      creditGrants: [],
    }),
    GetSubscription: () => ({
      subscription: {
        status: "SUBSCRIPTION_STATUS_ACTIVE",
        priceUsdMicros: "10000000",
      },
    }),
    GetAutoTopUpSettings: () => ({
      settings: {
        enabled: false,
        thresholdUsdMicros: "10000000",
        amountUsdMicros: "25000000",
        monthlyCapUsdMicros: "250000000",
      },
    }),
    GetAlertSettings: () => ({
      settings: { lowBalanceThresholdUsdMicros: "10000000" },
    }),
    ListLedgerEntries: () => ({ ledgerEntries: [] }),
    ListInvoices: () => ({ invoices: [] }),
    ListLinkedOrganizations: () => ({ linkedOrganizations: [] }),
    CreateTopUp: () => ({}),
  });

  renderApp(backend, "#/billing");
  expect(await screen.findByText("50,000 credits")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /Top up credits/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(
    within(dialog).getByRole("button", { name: /Top up credits/ }),
  );
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(backend.argsOf("sand_open_external")).toEqual([]);
  expect(backend.argsOf("sand_rpc")).toContainEqual({
    session: "one",
    path: "/delino.accounts.v1.CreditService/CreateTopUp",
    body: {
      billingAccountId: "ba-1",
      amountUsdMicros: "50000000",
      idempotencyKey: expect.any(String),
    },
  });
});

test("uses credits with 10-credit increments for auto top-up and alert thresholds", async () => {
  const autoUpdates: Record<string, unknown>[] = [];
  const alertUpdates: Record<string, unknown>[] = [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListBillingAccounts: () => ({
      billingAccounts: [{ billingAccountId: "ba-1", name: "Primary Billing" }],
    }),
    GetBalance: () => ({ balanceUsdMicros: "50000000", creditGrants: [] }),
    GetSubscription: () => ({
      subscription: {
        status: "SUBSCRIPTION_STATUS_ACTIVE",
        priceUsdMicros: "10000000",
      },
    }),
    GetAutoTopUpSettings: () => ({
      settings: {
        enabled: true,
        thresholdUsdMicros: "12500000",
        amountUsdMicros: "25000000",
        monthlyCapUsdMicros: "250000000",
      },
    }),
    GetAlertSettings: () => ({
      settings: { lowBalanceThresholdUsdMicros: "10000000" },
    }),
    ListLedgerEntries: () => ({ ledgerEntries: [] }),
    ListInvoices: () => ({ invoices: [] }),
    ListLinkedOrganizations: () => ({ linkedOrganizations: [] }),
    UpdateAutoTopUpSettings: (body) => {
      autoUpdates.push(body);
      return { settings: body.settings };
    },
    UpdateAlertSettings: (body) => {
      alertUpdates.push(body);
      return { settings: body.settings };
    },
  });

  renderApp(backend, "#/billing");
  const thresholdInput = (await screen.findByLabelText(
    "Trigger below (credits)",
  )) as HTMLInputElement;
  await waitFor(() => expect(thresholdInput.value).toBe("12,500"));

  // Non-multiple of 10 credits shows an error and disables Save.
  fireEvent.input(thresholdInput, { target: { value: "12505" } });
  expect(
    await screen.findByText("Enter a whole multiple of 10 credits."),
  ).toBeTruthy();
  const saveButton = screen.getByRole("button", {
    name: "Save",
  }) as HTMLButtonElement;
  expect(saveButton.disabled).toBe(true);

  // Valid multiple of 10 credits converts cleanly to micro-USD.
  fireEvent.input(thresholdInput, { target: { value: "15010" } });
  const alertInput = screen.getByLabelText(
    "Low-balance alert threshold (credits)",
  );
  fireEvent.input(alertInput, { target: { value: "5020" } });
  await waitFor(() => expect(saveButton.disabled).toBe(false));
  fireEvent.click(saveButton);

  await waitFor(() => expect(autoUpdates).toHaveLength(1));
  expect(autoUpdates[0]).toMatchObject({
    billingAccountId: "ba-1",
    settings: {
      enabled: true,
      thresholdUsdMicros: "15010000",
      amountUsdMicros: "25000000",
      monthlyCapUsdMicros: "250000000",
    },
  });
  await waitFor(() => expect(alertUpdates).toHaveLength(1));
  expect(alertUpdates[0]).toMatchObject({
    billingAccountId: "ba-1",
    settings: {
      lowBalanceThresholdUsdMicros: "5020000",
    },
  });
});

function topUpBackend(createTopUp: (body: Record<string, unknown>) => unknown) {
  return signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListBillingAccounts: () => ({
      billingAccounts: [{ billingAccountId: "ba-1", name: "Primary Billing" }],
    }),
    GetBalance: () => ({ balanceUsdMicros: "50000000", creditGrants: [] }),
    GetSubscription: () => ({
      subscription: {
        status: "SUBSCRIPTION_STATUS_ACTIVE",
        priceUsdMicros: "10000000",
      },
    }),
    GetAutoTopUpSettings: () => ({
      settings: {
        enabled: false,
        thresholdUsdMicros: "10000000",
        amountUsdMicros: "25000000",
        monthlyCapUsdMicros: "250000000",
      },
    }),
    GetAlertSettings: () => ({
      settings: { lowBalanceThresholdUsdMicros: "10000000" },
    }),
    ListLedgerEntries: () => ({ ledgerEntries: [] }),
    ListInvoices: () => ({ invoices: [] }),
    ListLinkedOrganizations: () => ({ linkedOrganizations: [] }),
    CreateTopUp: createTopUp,
  });
}

test("requires a separate new top-up after Accounts cannot replay a charge", async () => {
  const attempts: Record<string, unknown>[] = [];
  const backend = topUpBackend((body) => {
    attempts.push(body);
    if (attempts.length === 1) throw { code: "internal" };
    if (attempts.length === 2) {
      return Response.json({ code: "not_found" }, { status: 404 });
    }
    if (attempts.length === 3) {
      const detail = toBinary(
        TopUpReplayRejectionSchema,
        create(TopUpReplayRejectionSchema, {
          reason: TopUpReplayRejectionReason.NOT_AVAILABLE,
        }),
      );
      return Response.json(
        {
          code: "not_found",
          details: [
            {
              type: TopUpReplayRejectionSchema.typeName,
              value: btoa(String.fromCharCode(...detail)).replace(/=+$/, ""),
            },
          ],
        },
        { status: 404 },
      );
    }
    return {};
  });
  renderApp(backend, "#/billing");
  const open = async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: /Top up credits/ }),
    );
    return within(await screen.findByRole("dialog"));
  };
  let dialog = await open();
  const submit = async (count: number) => {
    const button = dialog.getByRole("button", { name: /Top up credits/ });
    fireEvent.click(button);
    await waitFor(() => expect(attempts).toHaveLength(count));
    await waitFor(() => expect(button.hasAttribute("disabled")).toBe(false));
  };
  await submit(1);
  await submit(2);
  expect(dialog.queryByText("Make another top-up")).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: /Top up credits/ }));
  expect(await dialog.findByText(/Check your invoices/)).toBeTruthy();
  expect(attempts.slice(1)).toEqual([
    { ...attempts[0], replayOnly: true },
    { ...attempts[0], replayOnly: true },
  ]);
  fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  dialog = await open();
  expect(dialog.getByText(/Check your invoices/)).toBeTruthy();
  expect(dialog.queryByRole("button", { name: /Top up credits/ })).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: "Make another top-up" }));
  expect(attempts).toHaveLength(3);
  fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  dialog = await open();
  expect(dialog.getByText(/Check your invoices/)).toBeTruthy();
  fireEvent.click(dialog.getByRole("button", { name: "Make another top-up" }));
  fireEvent.click(dialog.getByRole("button", { name: /Top up credits/ }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(attempts).toHaveLength(4);
  expect(attempts[3]).toEqual({
    ...attempts[0],
    idempotencyKey: expect.any(String),
  });
  expect(attempts[3]!.idempotencyKey).not.toBe(attempts[0]!.idempotencyKey);
});

test("replays an uncertain top-up and uses a fresh key after acceptance", async () => {
  const attempts: Record<string, unknown>[] = [];
  const backend = topUpBackend((body) => {
    attempts.push(body);
    if (attempts.length === 1) throw { code: "internal" };
    return {};
  });

  renderApp(backend, "#/billing");
  const openAndSubmit = async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: /Top up credits/ }),
    );
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(
      within(dialog).getByRole("button", { name: /Top up credits/ }),
    );
    return dialog;
  };
  const dialog = await openAndSubmit();
  await waitFor(() => expect(attempts).toHaveLength(1));
  fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await openAndSubmit();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(attempts[1]).toEqual({ ...attempts[0], replayOnly: true });

  await openAndSubmit();
  await waitFor(() => expect(attempts).toHaveLength(3));
  expect(attempts[2]!.idempotencyKey).not.toBe(attempts[0]!.idempotencyKey);
  expect(attempts[2]!.replayOnly).toBeUndefined();
});

test("opens the Accounts checkout for a Paddle subscription", async () => {
  const checkoutUrl =
    "https://accounts.delino.io/checkout?_ptxn=txn_1&account=ba-1";
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListBillingAccounts: () => ({
      billingAccounts: [{ billingAccountId: "ba-1", name: "Primary Billing" }],
    }),
    GetSubscription: () => ({
      subscription: { status: "SUBSCRIPTION_STATUS_NONE" },
    }),
    StartSubscription: () => ({ checkoutUrl, paddleTransactionId: "txn_1" }),
    GetBalance: () => ({}),
    GetAutoTopUpSettings: () => ({}),
    GetAlertSettings: () => ({}),
    ListLedgerEntries: () => ({}),
    ListInvoices: () => ({}),
    ListLinkedOrganizations: () => ({}),
  });
  renderApp(backend, "#/billing");
  fireEvent.click(
    await screen.findByRole("button", { name: "Start subscription" }),
  );
  await waitFor(() =>
    expect(backend.argsOf("sand_open_external")).toEqual([
      { url: checkoutUrl },
    ]),
  );
});

test("waits for selected billing account settings before enabling Save and surfaces errors", async () => {
  let resolveSecondAuto:
    ((value: { status: number; body: string }) => void) | undefined;
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_TEAM",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListSessions") {
        return { status: 200, body: JSON.stringify({ sessions: [] }) };
      }
      if (name === "ListBillingAccounts") {
        return {
          status: 200,
          body: JSON.stringify({
            billingAccounts: [
              { billingAccountId: "ba-1", name: "Primary Billing" },
              { billingAccountId: "ba-2", name: "Secondary Billing" },
            ],
          }),
        };
      }
      if (name === "GetBalance") {
        return {
          status: 200,
          body: JSON.stringify({
            balanceUsdMicros: "50000000",
            creditGrants: [],
          }),
        };
      }
      if (name === "GetSubscription") {
        return {
          status: 200,
          body: JSON.stringify({
            subscription: {
              status: "SUBSCRIPTION_STATUS_ACTIVE",
              priceUsdMicros: "10000000",
            },
          }),
        };
      }
      if (name === "GetAutoTopUpSettings") {
        if ((body as Record<string, unknown>).billingAccountId === "ba-2") {
          return new Promise((resolve) => {
            resolveSecondAuto = resolve;
          });
        }
        return {
          status: 200,
          body: JSON.stringify({
            settings: {
              enabled: true,
              thresholdUsdMicros: "10000000",
              amountUsdMicros: "25000000",
              monthlyCapUsdMicros: "250000000",
            },
          }),
        };
      }
      if (name === "GetAlertSettings") {
        const threshold =
          (body as Record<string, unknown>).billingAccountId === "ba-2"
            ? "20000000"
            : "10000000";
        return {
          status: 200,
          body: JSON.stringify({
            settings: { lowBalanceThresholdUsdMicros: threshold },
          }),
        };
      }
      if (name === "ListLedgerEntries") {
        return { status: 200, body: JSON.stringify({ ledgerEntries: [] }) };
      }
      if (name === "ListInvoices") {
        return { status: 200, body: JSON.stringify({ invoices: [] }) };
      }
      if (name === "ListLinkedOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({ linkedOrganizations: [] }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/billing");
  const saveButton = (await screen.findByRole("button", {
    name: "Save",
  })) as HTMLButtonElement;
  await waitFor(() => expect(saveButton.disabled).toBe(false));

  // Switch billing accounts: Save must disable until ba-2 settings finish loading.
  const accountSelect = screen.getByRole("combobox", {
    name: "Billing account",
  });
  fireEvent.click(accountSelect);
  fireEvent.click(
    await screen.findByRole("option", { name: "Secondary Billing" }),
  );
  await waitFor(() => expect(saveButton.disabled).toBe(true));

  await waitFor(() => expect(resolveSecondAuto).toBeDefined());
  resolveSecondAuto!({
    status: 200,
    body: JSON.stringify({
      settings: {
        enabled: false,
        thresholdUsdMicros: "30000000",
        amountUsdMicros: "50000000",
        monthlyCapUsdMicros: "500000000",
      },
    }),
  });
  await waitFor(() => expect(saveButton.disabled).toBe(false));
});

test("polls pending subscriptions until checkout activation arrives and enables top-up", async () => {
  let subReads = 0;
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListBillingAccounts: () => ({
      billingAccounts: [{ billingAccountId: "ba-1", name: "Primary Billing" }],
    }),
    GetBalance: () => ({ balanceUsdMicros: "10000000", creditGrants: [] }),
    GetSubscription: () => {
      subReads++;
      return {
        subscription: {
          status:
            subReads === 1
              ? "SUBSCRIPTION_STATUS_PENDING"
              : "SUBSCRIPTION_STATUS_ACTIVE",
          priceUsdMicros: "10000000",
        },
      };
    },
    GetAutoTopUpSettings: () => ({
      settings: {
        enabled: false,
        thresholdUsdMicros: "10000000",
        amountUsdMicros: "25000000",
        monthlyCapUsdMicros: "250000000",
      },
    }),
    GetAlertSettings: () => ({
      settings: { lowBalanceThresholdUsdMicros: "10000000" },
    }),
    ListLedgerEntries: () => ({ ledgerEntries: [] }),
    ListInvoices: () => ({ invoices: [] }),
    ListLinkedOrganizations: () => ({ linkedOrganizations: [] }),
  });

  renderApp(backend, "#/billing");
  expect(await screen.findByText("PENDING")).toBeTruthy();
  const topUpButton = screen.getByRole("button", {
    name: /Top up credits/,
  }) as HTMLButtonElement;
  expect(topUpButton.disabled).toBe(true);
  expect(screen.getByRole("button", { name: "Refresh" })).toBeTruthy();

  // Polling refreshes the pending subscription to ACTIVE without manual navigation.
  expect(await screen.findByText("ACTIVE", {}, { timeout: 5000 })).toBeTruthy();
  await waitFor(() => expect(topUpButton.disabled).toBe(false));
  expect(subReads).toBeGreaterThanOrEqual(2);
});

test("waits for account preferences before enabling notification Save and preserves existing fields", async () => {
  let resolvePrefs:
    ((value: { status: number; body: string }) => void) | undefined;
  const prefUpdates: Record<string, unknown>[] = [];
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_TEAM",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListSessions") {
        return { status: 200, body: JSON.stringify({ sessions: [] }) };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "GetProfile") {
        return {
          status: 200,
          body: JSON.stringify({
            profile: { displayName: "Ada", username: "ada" },
          }),
        };
      }
      if (name === "GetAccountDeletionStatus") {
        return {
          status: 200,
          body: JSON.stringify({
            canDelete: true,
            blockingBillingAccounts: [],
          }),
        };
      }
      if (name === "GetPreferences") {
        return new Promise((resolve) => {
          resolvePrefs = resolve;
        });
      }
      if (name === "UpdatePreferences") {
        prefUpdates.push(body as Record<string, unknown>);
        return {
          status: 200,
          body: JSON.stringify({ preferences: body }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/billing");
  fireEvent.click(
    await screen.findByRole("tab", { name: "Account & security" }),
  );
  const notifSection = (await screen.findByText("Email preferences")).closest(
    "section",
  )!;
  const saveButton = within(notifSection).getByRole("button", {
    name: "Save",
  }) as HTMLButtonElement;
  expect(saveButton.disabled).toBe(true);

  await waitFor(() => expect(resolvePrefs).toBeDefined());
  resolvePrefs!({
    status: 200,
    body: JSON.stringify({
      preferences: {
        language: "ko",
        timeZone: "Asia/Seoul",
        appearance: "ACCOUNT_APPEARANCE_DARK",
        billingAndAccountNoticesEnabled: true,
        productUpdatesEnabled: false,
      },
    }),
  });
  await waitFor(() => expect(saveButton.disabled).toBe(false));

  fireEvent.click(
    within(notifSection).getByRole("switch", {
      name: "Product updates and release announcements",
    }),
  );
  fireEvent.click(saveButton);
  await waitFor(() => expect(prefUpdates).toHaveLength(1));
  expect(prefUpdates[0]).toMatchObject({
    language: "ko",
    timeZone: "Asia/Seoul",
    appearance: "ACCOUNT_APPEARANCE_DARK",
    billingAndAccountNoticesEnabled: true,
    productUpdatesEnabled: true,
  });
});

test("disables profile Save until GetProfile completes and preserves username and avatar", async () => {
  let resolveProfile:
    ((value: { status: number; body: string }) => void) | undefined;
  const profileUpdates: Record<string, unknown>[] = [];
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "EnsurePersonalOrganization") {
        return {
          status: 200,
          body: JSON.stringify({
            organization: {
              organizationId: "org",
              name: "Engineering",
              slug: "engineering",
              kind: "ORGANIZATION_KIND_TEAM",
            },
          }),
        };
      }
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              {
                organizationId: "org",
                name: "Engineering",
                slug: "engineering",
                kind: "ORGANIZATION_KIND_TEAM",
                membership: { role: "ORGANIZATION_ROLE_OWNER" },
              },
            ],
          }),
        };
      }
      if (name === "ListSessions") {
        return { status: 200, body: JSON.stringify({ sessions: [] }) };
      }
      if (name === "ListBillingAccounts") {
        return { status: 200, body: JSON.stringify({ billingAccounts: [] }) };
      }
      if (name === "GetPreferences") {
        return {
          status: 200,
          body: JSON.stringify({
            preferences: {
              language: "en",
              timeZone: "UTC",
              appearance: "ACCOUNT_APPEARANCE_SYSTEM",
              billingAndAccountNoticesEnabled: true,
              productUpdatesEnabled: false,
            },
          }),
        };
      }
      if (name === "GetAccountDeletionStatus") {
        return {
          status: 200,
          body: JSON.stringify({
            canDelete: true,
            blockingBillingAccounts: [],
          }),
        };
      }
      if (name === "GetProfile") {
        return new Promise((resolve) => {
          resolveProfile = resolve;
        });
      }
      if (name === "UpdateProfile") {
        profileUpdates.push(body as Record<string, unknown>);
        return {
          status: 200,
          body: JSON.stringify({ profile: body }),
        };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/billing");
  fireEvent.click(
    await screen.findByRole("tab", { name: "Account & security" }),
  );
  const profileSection = (
    await screen.findByText("Shared Delino profile")
  ).closest("section")!;
  const displayNameInput = within(profileSection).getByLabelText(
    "Display name",
  ) as HTMLInputElement;
  const saveButton = within(profileSection).getByRole("button", {
    name: "Save",
  }) as HTMLButtonElement;

  fireEvent.input(displayNameInput, { target: { value: "Early Edit" } });
  expect(displayNameInput.value).toBe("Early Edit");
  expect(saveButton.disabled).toBe(true);
  expect(profileUpdates).toHaveLength(0);

  await waitFor(() => expect(resolveProfile).toBeDefined());
  resolveProfile!({
    status: 200,
    body: JSON.stringify({
      profile: {
        displayName: "Ada Lovelace",
        username: "ada",
        avatarUrl: "https://example.com/ada.png",
      },
    }),
  });
  await waitFor(() => expect(saveButton.disabled).toBe(false));
  expect(displayNameInput.value).toBe("Ada Lovelace");

  fireEvent.input(displayNameInput, { target: { value: "Ada L." } });
  fireEvent.click(saveButton);
  await waitFor(() => expect(profileUpdates).toHaveLength(1));
  expect(profileUpdates[0]).toMatchObject({
    displayName: "Ada L.",
    username: "ada",
    avatarUrl: "https://example.com/ada.png",
  });
});

function openSession(
  permissionMode: string,
  state: string,
  initial?: Parameters<typeof renderApp>[2],
) {
  const session = {
    sessionId: "s-mode",
    label: "Mode check",
    vendor: "AGENT_VENDOR_CLAUDE_CODE",
    permissionMode,
    state,
  };
  const backend = signedIn({
    ListSessions: () => ({ sessions: [session] }),
    GetSession: () => ({ session }),
    ListSessionEvents: () => ({ events: [] }),
  });
  return renderApp(backend, "#/sessions/s-mode", initial);
}

async function expectPermissionLabel(container: HTMLElement, label: string) {
  await waitFor(() =>
    expect(container.querySelector(".chat-meta")?.textContent).toBe(
      `Cloud · Claude Code · ${label}`,
    ),
  );
  const inspector = container.querySelector<HTMLElement>(".cockpit-inspector")!;
  expect(within(inspector).getByText(label)).toBeTruthy();
}

test.each([
  ["PERMISSION_MODE_READ_ONLY", "SESSION_STATE_RUNNING", "Read-only"],
  ["PERMISSION_MODE_READ_ONLY", "SESSION_STATE_PAUSED", "Read-only"],
  ["PERMISSION_MODE_READ_ONLY", "SESSION_STATE_DISCONNECTED", "Read-only"],
  ["PERMISSION_MODE_READ_ONLY", "SESSION_STATE_ENDED", "Read-only"],
  ["PERMISSION_MODE_ASK", "SESSION_STATE_RUNNING", "Ask before tools run"],
  ["PERMISSION_MODE_AUTO_APPROVE", "SESSION_STATE_RUNNING", "Auto-approve"],
  ["PERMISSION_MODE_AUTO_APPROVE", "SESSION_STATE_ENDED", "Auto-approve"],
])("labels a %s session in %s as %s", async (mode, state, label) => {
  const { container } = openSession(mode, state);
  await expectPermissionLabel(container, label);
});

test.each(["en", "ko", "ja", "zh-Hans", "es", "fr", "de", "pt-BR"])(
  "translates the read-only permission label in %s",
  async (lang) => {
    const { default: messages } = await import(`../i18n/messages/${lang}.json`);
    const label: string = messages["enum.permissionMode.readOnly"];
    expect(label).toBeTruthy();
    const { container } = openSession(
      "PERMISSION_MODE_READ_ONLY",
      "SESSION_STATE_RUNNING",
      { lang, messages },
    );
    await expectPermissionLabel(container, label);
  },
);

test("loads run history in 200-item pages and merges repeated request IDs", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: (body) =>
      body.pageToken === "run-page-2"
        ? {
            requests: [
              {
                requestId: "run-1",
                sourceKey: "First run",
                state: "REQUEST_STATE_QUEUED",
              },
              {
                requestId: "run-2",
                sourceKey: "Second run",
                state: "REQUEST_STATE_RUNNING",
              },
            ],
          }
        : {
            requests: [
              {
                requestId: "run-1",
                sourceKey: "First run",
                state: "REQUEST_STATE_QUEUED",
              },
            ],
            nextPageToken: "run-page-2",
          },
  });

  renderApp(backend, "#/compute");
  expect(await screen.findByText("First run")).toBeTruthy();
  expect(screen.getAllByText("1+")).toHaveLength(2);
  const initialCalls = backend
    .argsOf("sand_rpc")
    .filter((call) => String(call.path).endsWith("/ListRequests"));
  expect(initialCalls).toHaveLength(1);
  expect((initialCalls[0]!.body as Record<string, unknown>).pageSize).toBe(200);

  fireEvent.click(screen.getByRole("button", { name: "Load more" }));
  expect(await screen.findByText("Second run")).toBeTruthy();
  expect(screen.getAllByText("First run")).toHaveLength(1);
  expect(
    backend
      .argsOf("sand_rpc")
      .filter((call) => String(call.path).endsWith("/ListRequests")),
  ).toHaveLength(2);
});

test("loads sessions in 200-item pages only after Load more", async () => {
  const backend = signedIn({
    ListSessions: (body) =>
      body.pageToken === "session-page-2"
        ? {
            sessions: [
              {
                sessionId: "session-2",
                label: "Second session",
                state: "SESSION_STATE_RUNNING",
              },
            ],
          }
        : {
            sessions: [
              {
                sessionId: "session-1",
                label: "First session",
                state: "SESSION_STATE_RUNNING",
              },
            ],
            nextPageToken: "session-page-2",
          },
    ListRequests: () => ({ requests: [] }),
  });

  renderApp(backend, "#/sessions");
  expect(await screen.findByText("First session")).toBeTruthy();
  expect(screen.getByText("1+")).toBeTruthy();
  const initialCalls = backend
    .argsOf("sand_rpc")
    .filter(
      (call) =>
        String(call.path).endsWith("/ListSessions") &&
        (call.body as Record<string, unknown>).pageSize === 200,
    );
  expect(initialCalls).toHaveLength(1);
  expect((initialCalls[0]!.body as Record<string, unknown>).pageSize).toBe(200);

  fireEvent.click(screen.getByRole("button", { name: "Load more" }));
  expect(await screen.findByText("Second session")).toBeTruthy();
  expect(
    backend
      .argsOf("sand_rpc")
      .filter(
        (call) =>
          String(call.path).endsWith("/ListSessions") &&
          (call.body as Record<string, unknown>).pageSize === 200,
      ),
  ).toHaveLength(2);
});

test("keeps loaded sessions visible when loading a later page fails", async () => {
  const backend = signedIn({
    ListSessions: (body) => {
      if (body.pageToken === "session-page-2") throw { code: "internal" };
      return {
        sessions: [
          {
            sessionId: "session-1",
            label: "First session",
            state: "SESSION_STATE_RUNNING",
          },
        ],
        nextPageToken: "session-page-2",
      };
    },
    ListRequests: () => ({ requests: [] }),
  });

  renderApp(backend, "#/sessions");
  expect(await screen.findByText("First session")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Load more" }));
  await waitFor(() =>
    expect(
      backend
        .argsOf("sand_rpc")
        .filter(
          (call) =>
            String(call.path).endsWith("/ListSessions") &&
            (call.body as Record<string, unknown>).pageSize === 200,
        ).length,
    ).toBeGreaterThan(1),
  );
  expect(screen.getByText("First session")).toBeTruthy();
});

test.each([
  "#/runs",
  "#/runs/org",
  "#/inbox/org",
  "#/compute/org",
  "#/compute/org/audit",
  "#/environments/org",
  "#/environments/org/devices",
  "#/sessions/org/new",
  "#/sessions/org/s",
  "#/sessions/local/extra",
  "#/workflows/org/workflow",
  "#/billing/org",
  "#/admin/org",
])("rejects obsolete or invalid route %s", async (route) => {
  renderApp(new FakeBackend(), route);
  expect(await screen.findByText(source["common.notFoundText"])).toBeTruthy();
});

test.each([200, 503])(
  "uses only the Accounts directory for a %i response",
  async (status) => {
    const backend = new FakeBackend()
      .on("sand_status", () => ({ configured: true, session: "one" }))
      .on("sand_rpc", ({ path }) => {
        if (
          path === "/delino.accounts.v1.OrganizationService/ListOrganizations"
        ) {
          return {
            status,
            body: JSON.stringify(
              status === 200 ? { organizations: [] } : { code: "unavailable" },
            ),
          };
        }
        return { status: 200, body: "{}" };
      });
    renderApp(backend);
    expect(
      await screen.findByText(
        status === 200
          ? source["organizations.empty.title"]
          : source["error.internal"],
      ),
    ).toBeTruthy();
    expect(
      backend
        .argsOf("sand_rpc")
        .filter(({ path }) => String(path).endsWith("/ListOrganizations"))
        .map(({ path }) => path),
    ).toEqual(["/delino.accounts.v1.OrganizationService/ListOrganizations"]);
  },
);

test("does not infer access from an organization without a membership", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path }) => ({
      status: 200,
      body: JSON.stringify(
        String(path).endsWith("/ListOrganizations")
          ? { organizations: [{ organizationId: "org", name: "Engineering" }] }
          : {},
      ),
    }));
  renderApp(backend, "#/inbox");
  await screen.findByRole("combobox", { name: "Organization" });
  expect(
    backend
      .argsOf("sand_rpc")
      .some(({ path }) => String(path).includes("/delino.sand")),
  ).toBe(false);
});

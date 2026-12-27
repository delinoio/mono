// SPDX-License-Identifier: Apache-2.0
import { AgentId, RunStatus } from "@delino/byoa-react";
import { expect, test } from "@rstest/core";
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
import { countDiffLines } from "./screens/sessions.tsx";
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
      return { status: 200, body: JSON.stringify(reply) };
    });
}

test("a plain browser gives the native launch instructions", () => {
  render(
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <App />
    </I18nProvider>,
  );
  expect(screen.getByText(/runs in the desktop and mobile apps/)).toBeTruthy();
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

test("pages through the caller's sessions and clears the workspace on sign-out", async () => {
  const backend = signedIn({
    ListSessions: (body) =>
      body.pageToken
        ? { sessions: [{ sessionId: "s", label: "Review tests" }] }
        : { nextPageToken: "more" },
  });
  renderApp(backend, "#/sessions/org");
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
  renderApp(backend, "#/sessions/org");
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
  renderApp(backend, "#/sessions/org/s");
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
  renderApp(backend, "#/runs/org");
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
  renderApp(backend, "#/environments/org");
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
  expect(screen.getByText(/macOS/)).toBeTruthy();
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
    renderApp(backend, "#/environments/org");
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
  renderApp(backend, "#/environments/org");
  const openBtn = (
    await screen.findAllByRole("button", { name: /Create Sandbox/ })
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
  renderApp(backend, "#/environments/org");
  const openBtn = (
    await screen.findAllByRole("button", { name: /Create Sandbox/ })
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
  renderApp(backend, "#/environments/org/devices");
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
  renderApp(backend, "#/environments/org");
  fireEvent.click(
    await screen.findByRole("tab", { name: "Snapshots & Templates" }),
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
  renderApp(backend, "#/environments/org/snapshots");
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
  renderApp(backend, "#/environments/org");
  fireEvent.click(
    await screen.findByRole("button", { name: /Create Enrollment Token/ }),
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
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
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
      await screen.findAllByRole("button", { name: /Create Enrollment Token/ })
    )[0]!,
  );
  expect(await screen.findByText(/ose_org1_token_secret/)).toBeTruthy();

  fireEvent.click(screen.getByRole("tab", { name: "API Keys" }));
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

  fireEvent.click(screen.getByRole("tab", { name: "Enrollment Tokens" }));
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
  renderApp(backend, "#/compute/org");
  fireEvent.click(await screen.findByRole("button", { name: /New Profile/ }));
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

test("passes expectedOwnsandLinkId when removing a standalone OwnSand link", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRequests: () => ({ requests: [] }),
    GetOwnSandLink: () => ({
      link: {
        ownsandLinkId: "link-42",
        organizationId: "org",
        ownsandOrganizationId: "ownsand-org-1",
        state: "OWN_SAND_LINK_STATE_ACTIVE",
        credentialSet: true,
      },
    }),
    RemoveOwnSandLink: () => ({}),
  });
  renderApp(backend, "#/compute/org/integrations");
  fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.sandrun.v1.OwnSandLinkService/RemoveOwnSandLink",
      body: {
        organizationId: "org",
        expectedOwnsandLinkId: "link-42",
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
  renderApp(backend, "#/compute/org/integrations");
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
  renderApp(backend, "#/compute/org");
  fireEvent.click(await screen.findByRole("button", { name: /New Profile/ }));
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
  renderApp(backend, "#/compute/org");
  fireEvent.click(await screen.findByRole("button", { name: /New Profile/ }));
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
  renderApp(backend, "#/compute/org/dev-sessions");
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
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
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

  renderApp(backend, "#/compute/org-1/api-keys");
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
  renderApp(backend, "#/workflows/org");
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
  renderApp(backend, "#/workflows/org");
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
  renderApp(backend, "#/workflows/org");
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
  renderApp(backend, "#/sessions/org/new");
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
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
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

test("updates org-qualified routes and leaves previous sessions when switching organizations", async () => {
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
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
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

  renderApp(backend, "#/sessions/org-1/s-org-1");
  expect(await screen.findByRole("heading", { name: "Eng task" })).toBeTruthy();

  fireEvent.click(screen.getByRole("combobox", { name: "Organization" }));
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  expect(await screen.findByText("Platform deploy")).toBeTruthy();
  expect(window.location.hash).toBe("#/sessions");

  // Also test org-qualified new-session route updates to the newly selected org.
  window.location.hash = "#/sessions/org-2/new";
  fireEvent(window, new HashChangeEvent("hashchange"));
  expect(await screen.findByText("Platform runner")).toBeTruthy();

  fireEvent.click(screen.getByRole("combobox", { name: "Organization" }));
  fireEvent.click(await screen.findByRole("option", { name: "Engineering" }));
  expect(await screen.findByText("Eng runner")).toBeTruthy();
  expect(window.location.hash).toBe("#/sessions/org-1/new");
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
  renderApp(backend, "#/sessions/org/s-1");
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
  renderApp(backend, "#/sessions/org/s-1");
  expect(
    await screen.findByRole("heading", { name: "Available secrets" }),
  ).toBeTruthy();
  expect(await screen.findByText("NPM_TOKEN")).toBeTruthy();
});

test("opens SandRun console when no runner profile is available", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListRunnerProfiles: () => ({ profiles: [] }),
  }).on("sand_console", () => null);
  renderApp(backend, "#/sessions/org/new");
  const button = await screen.findByRole("button", {
    name: "Manage runner profiles",
  });
  fireEvent.click(button);
  await waitFor(() =>
    expect(backend.argsOf("sand_console")).toEqual([
      { product: "sandrun", organizationId: "org" },
    ]),
  );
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
  expect(window.location.hash).toBe("#/sessions/org/s-1");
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
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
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

  renderApp(backend, "#/sessions/org/s-diff");
  const inspector = await screen.findByRole("complementary", {
    name: "Context",
  });
  expect(await within(inspector).findByText("src/example.ts")).toBeTruthy();
  expect(within(inspector).getByText("+1")).toBeTruthy();
  expect(within(inspector).getByText("−1")).toBeTruthy();
});

test("manages AI Gateway virtual keys and hybrid installations natively", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    RegisterInstallation: () => ({
      credentials: {
        installationId: "inst-1",
        token: "gw_tok_once",
        signingKey: "AQID",
      },
    }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      if (action === "usage.get") {
        return {
          requestId: "r2",
          resultJson: JSON.stringify({
            MicroUSD: 12_500_000,
            Requests: 42,
            Groups: {},
          }),
        };
      }
      if (action === "usage.list") {
        return {
          requestId: "r2b",
          resultJson: JSON.stringify([
            { ID: "u1", At: "2026-12-27T10:00:00Z", MicroUSD: 12_500_000 },
          ]),
        };
      }
      if (action === "key.issue") {
        return {
          requestId: "r3",
          resultJson: JSON.stringify({ Token: "vk_secret_once" }),
        };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  expect(await screen.findByText("$12.50")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /Issue virtual key/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.input(within(dialog).getByLabelText("Key name"), {
    target: { value: "ci-runner" },
  });
  fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
  expect(await screen.findByText("vk_secret_once")).toBeTruthy();
});

test("revokes AI Gateway virtual keys using key.revoke", async () => {
  const executed: Array<{ action: string; input: Record<string, unknown> }> =
    [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      const input = JSON.parse(String(body.inputJson ?? "{}")) as Record<
        string,
        unknown
      >;
      executed.push({ action, input });
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      if (action === "key.list") {
        return {
          requestId: "r2",
          resultJson: JSON.stringify([{ ID: "vk-1", Name: "ci-runner" }]),
        };
      }
      if (action === "key.revoke") {
        return { requestId: "r3", resultJson: "{}" };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  fireEvent.click(await screen.findByRole("tab", { name: /Virtual Keys/ }));
  expect(await screen.findByText("ci-runner")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Revoke" }));
  await waitFor(() =>
    expect(executed).toContainEqual({
      action: "key.revoke",
      input: { KeyID: "vk-1" },
    }),
  );
  expect(executed.some((e) => e.action === "key.cancel")).toBe(false);
});

test("loads AI Gateway usage totals without unsupported day grouping and buckets daily spend from usage.list", async () => {
  const usageInputs: Record<string, unknown>[] = [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      const input = JSON.parse(String(body.inputJson ?? "{}")) as Record<
        string,
        unknown
      >;
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      if (action === "usage.get") {
        usageInputs.push(input);
        return {
          requestId: "r2",
          resultJson: JSON.stringify({
            MicroUSD: 5_000_000,
            Requests: 7,
            Groups: {
              anthropic: { MicroUSD: 5_000_000, Requests: 7 },
            },
          }),
        };
      }
      if (action === "usage.list") {
        return {
          requestId: "r3",
          resultJson: JSON.stringify([
            { ID: "u1", At: "2026-12-26T09:00:00Z", MicroUSD: 2_000_000 },
            { ID: "u2", At: "2026-12-27T11:00:00Z", MicroUSD: 3_000_000 },
          ]),
        };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  expect(await screen.findByText("$5.00")).toBeTruthy();
  expect(await screen.findByText("12-26")).toBeTruthy();
  expect(screen.getByText("12-27")).toBeTruthy();
  expect(usageInputs).toEqual([{}]);
});

test("renders Gateway request traces using string Status, DurationMS, and MicroUSD", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      if (action === "request.list") {
        return {
          requestId: "r2",
          resultJson: JSON.stringify([
            {
              ID: "req-fail",
              Provider: "anthropic",
              Model: "claude-sonnet-4",
              Status: "failed",
              DurationMS: 412,
              MicroUSD: 1_500_000,
            },
            {
              ID: "req-unc",
              Provider: "openai",
              Model: "gpt-5",
              Status: "uncertain",
              DurationMS: 250,
              MicroUSD: 0,
            },
            {
              ID: "req-ok",
              Provider: "anthropic",
              Model: "claude-sonnet-4",
              Status: "completed",
              DurationMS: 95,
              MicroUSD: 500_000,
            },
          ]),
        };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  fireEvent.click(await screen.findByRole("tab", { name: "Observability" }));
  const failedBadge = await screen.findByText("failed");
  expect(failedBadge.getAttribute("data-variant")).toBe("danger");
  expect(screen.getByText("uncertain").getAttribute("data-variant")).toBe(
    "warning",
  );
  expect(screen.getByText("completed").getAttribute("data-variant")).toBe(
    "success",
  );
  expect(screen.getByText(/412 ms/)).toBeTruthy();
  expect(screen.getByText(/\$1\.50/)).toBeTruthy();
});

test("derives Gateway provider health from model health records", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      if (action === "provider.list") {
        return {
          requestId: "r2",
          resultJson: JSON.stringify([
            {
              Name: "anthropic",
              BaseURL: "https://api.anthropic.com",
              Models: {
                "claude-sonnet-4": { Status: "healthy" },
                "claude-opus-4": { Status: "unhealthy" },
              },
            },
            {
              Name: "openai",
              BaseURL: "https://api.openai.com",
              Models: {
                "gpt-5": { Status: "stale" },
              },
            },
            {
              Name: "google",
              BaseURL: "https://generativelanguage.googleapis.com",
              Models: {},
            },
            {
              Name: "mistral",
              BaseURL: "https://api.mistral.ai",
              Models: {
                "mistral-large": { Status: "healthy" },
              },
            },
          ]),
        };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  fireEvent.click(await screen.findByRole("tab", { name: /Provider Keys/ }));
  expect(
    (await screen.findByText("Unhealthy")).getAttribute("data-variant"),
  ).toBe("danger");
  expect(screen.getByText("Stale").getAttribute("data-variant")).toBe(
    "warning",
  );
  expect(screen.getByText("Unknown").getAttribute("data-variant")).toBe(
    "neutral",
  );
  expect(screen.getByText("Healthy").getAttribute("data-variant")).toBe(
    "success",
  );
});

test("sets RequiresKey true when adding a hosted Gateway provider", async () => {
  const payloads: Array<{ action: string; input: Record<string, unknown> }> =
    [];
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      const input = JSON.parse(String(body.inputJson ?? "{}")) as Record<
        string,
        unknown
      >;
      payloads.push({ action, input });
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  fireEvent.click(await screen.findByRole("tab", { name: /Provider Keys/ }));
  fireEvent.click(await screen.findByRole("button", { name: /Add provider/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.input(within(dialog).getByLabelText("Provider name"), {
    target: { value: "anthropic" },
  });
  fireEvent.input(within(dialog).getByLabelText("Base URL"), {
    target: { value: "https://api.anthropic.com" },
  });
  fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(payloads).toContainEqual({
      action: "provider.set",
      input: {
        Name: "anthropic",
        BaseURL: "https://api.anthropic.com",
        Local: false,
        RequiresKey: true,
        CreateOnly: true,
      },
    }),
  );
});

test("renders Gateway budget alerts from ledger.Alert fields", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      if (action === "budget.alerts") {
        return {
          requestId: "r2",
          resultJson: JSON.stringify([
            {
              ID: "al-1",
              ScopeID: "key:ci-runner",
              Kind: "threshold",
              Period: "daily",
              Percent: 80,
              Used: 8_000_000,
              Amount: 10_000_000,
            },
            {
              ID: "al-2",
              ScopeID: "workspace",
              Kind: "overage",
              Period: "monthly",
              Percent: 105,
              Used: 105_000_000,
              Amount: 100_000_000,
            },
            {
              ID: "al-3",
              ScopeID: "provider:anthropic",
              Kind: "unknown_price",
            },
            {
              ID: "al-4",
              ScopeID: "provider:openai",
              Kind: "unverified",
            },
          ]),
        };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  expect(await screen.findByText("key:ci-runner · daily")).toBeTruthy();
  expect(screen.getByText(/\$8\.00 \/ \$10\.00/)).toBeTruthy();
  expect(screen.getByText("80% threshold").getAttribute("data-variant")).toBe(
    "warning",
  );
  expect(screen.getByText("workspace · monthly")).toBeTruthy();
  expect(screen.getByText("Overage").getAttribute("data-variant")).toBe(
    "danger",
  );
  expect(screen.getByText("Unknown price").getAttribute("data-variant")).toBe(
    "warning",
  );
  expect(
    screen.getByText("Unverified charge").getAttribute("data-variant"),
  ).toBe("warning");
});

test("reads Gateway virtual key revocation from RevokedAt and ignores Go zero timestamps", async () => {
  const backend = signedIn({
    ListSessions: () => ({ sessions: [] }),
    ListInstallations: () => ({ installations: [] }),
    Execute: (body) => {
      const action = String(body.action ?? "");
      if (action === "identity.list") {
        return {
          requestId: "r1",
          resultJson: JSON.stringify({
            Workspaces: [{ ID: "ws-1", Name: "Default" }],
          }),
        };
      }
      if (action === "key.list") {
        return {
          requestId: "r2",
          resultJson: JSON.stringify([
            {
              ID: "vk-active",
              Name: "active-key",
              RevokedAt: "0001-01-01T00:00:00Z",
            },
            {
              ID: "vk-revoked",
              Name: "revoked-key",
              RevokedAt: "2026-12-27T10:00:00Z",
            },
          ]),
        };
      }
      return { requestId: "r0", resultJson: "[]" };
    },
  });

  renderApp(backend, "#/gateway");
  expect(
    await screen.findByRole("tab", { name: "Virtual Keys (2)" }),
  ).toBeTruthy();
  // Active virtual keys KPI counts only the non-revoked key.
  const activeCard = screen
    .getByText("Active virtual keys")
    .closest(".dui-stat-card");
  expect(activeCard?.querySelector(".dui-stat-value")?.textContent).toBe("1");

  fireEvent.click(screen.getByRole("tab", { name: "Virtual Keys (2)" }));
  expect(await screen.findByText("active-key")).toBeTruthy();
  expect(screen.getByText("revoked-key")).toBeTruthy();
  // Only the active key renders a Revoke button.
  expect(screen.getAllByRole("button", { name: "Revoke" })).toHaveLength(1);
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
    within(inviteDialog).getByRole("button", { name: "Send invitation" }),
  );
  expect(await screen.findByText("inv-123")).toBeTruthy();

  fireEvent.click(screen.getByRole("tab", { name: "Credentials & Secrets" }));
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
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew Policy" }));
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
    await screen.findByRole("tab", { name: "Credentials & Secrets" }),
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
              },
              {
                organizationId: "org-2",
                name: "Platform",
                slug: "platform",
                kind: "ORGANIZATION_KIND_TEAM",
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
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew Policy" }));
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
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew Policy" }));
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
  fireEvent.click(await screen.findByRole("tab", { name: "SandCrew Policy" }));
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

test("displays prepaid credits in Account & Billing and opens Polar checkout on top-up", async () => {
  const openedUrls: string[] = [];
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
    CreateTopUp: () => ({
      paymentUrl: "https://polar.sh/checkout/topup-1",
    }),
  }).on("sand_open_external", ({ url }) => {
    openedUrls.push(String(url));
  });

  renderApp(backend, "#/billing");
  expect(await screen.findByText("50,000 credits")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /Top up credits/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(
    within(dialog).getByRole("button", { name: /Top up credits/ }),
  );
  await waitFor(() =>
    expect(openedUrls).toContain("https://polar.sh/checkout/topup-1"),
  );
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

test("retains top-up idempotency key while bank confirmation paymentUrl is pending", async () => {
  const keys: string[] = [];
  const openedUrls: string[] = [];
  let attempt = 0;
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
    CreateTopUp: (body) => {
      attempt++;
      keys.push(String(body.idempotencyKey));
      if (attempt <= 2) {
        return {
          paymentUrl: `https://polar.sh/checkout/topup-confirm-${attempt}`,
        };
      }
      return {};
    },
  }).on("sand_open_external", ({ url }) => {
    openedUrls.push(String(url));
  });

  renderApp(backend, "#/billing");
  fireEvent.click(
    await screen.findByRole("button", { name: /Top up credits/ }),
  );
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(
    within(dialog).getByRole("button", { name: /Top up credits/ }),
  );

  // Pending bank confirmation keeps the dialog open and preserves the key.
  await waitFor(() =>
    expect(openedUrls).toEqual(["https://polar.sh/checkout/topup-confirm-1"]),
  );
  expect(
    await within(dialog).findByRole("button", {
      name: "Request fresh confirmation link",
    }),
  ).toBeTruthy();

  // Close and reopen the dialog: the pending attempt and its original key stay intact.
  fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.click(
    screen.getByRole("button", { name: "Request fresh confirmation link" }),
  );
  const reopened = await screen.findByRole("dialog");
  fireEvent.click(
    within(reopened).getByRole("button", {
      name: "Request fresh confirmation link",
    }),
  );
  await waitFor(() =>
    expect(openedUrls).toEqual([
      "https://polar.sh/checkout/topup-confirm-1",
      "https://polar.sh/checkout/topup-confirm-2",
    ]),
  );
  expect(keys).toHaveLength(2);
  expect(keys[1]).toBe(keys[0]);

  // Starting a fresh top-up after clearing issues a new key and closes when accepted without paymentUrl.
  fireEvent.click(
    within(reopened).getByRole("button", { name: "Start a new top-up" }),
  );
  fireEvent.click(
    within(reopened).getByRole("button", { name: /Top up credits/ }),
  );
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(keys).toHaveLength(3);
  expect(keys[2]).not.toBe(keys[0]);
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
    await screen.findByRole("tab", { name: "Account & Security" }),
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
    await screen.findByRole("tab", { name: "Account & Security" }),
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

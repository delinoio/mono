// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import source from "../i18n/messages/en.json";
import { App } from "./App.tsx";
import { I18nProvider } from "./i18n.ts";
import { FakeBackend } from "./testing/fake-backend.ts";
import { go, renderApp } from "./testing/render.tsx";

function signedIn(
  handlers: Record<string, (body: Record<string, unknown>) => unknown> = {},
) {
  return new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      const reply =
        name === "ListOrganizations"
          ? { organizations: [{ organizationId: "org", name: "Engineering" }] }
          : handlers[name]?.(body as Record<string, unknown>);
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

test("starts at Sessions and offers only the active console when sign-in is unavailable", async () => {
  const backend = new FakeBackend().on("sand_status", () => ({
    configured: false,
    session: null,
  }));
  renderApp(backend);
  expect(await screen.findByRole("heading", { name: "Sessions" })).toBeTruthy();
  fireEvent.click(await screen.findByRole("button", { name: /Open SandCrew/ }));
  await go("#/runs");
  fireEvent.click(await screen.findByRole("button", { name: /Open SandRun/ }));
  await go("#/environments");
  fireEvent.click(await screen.findByRole("button", { name: /Open OwnSand/ }));
  expect(backend.argsOf("sand_console")).toEqual([
    { product: "sandcrew" },
    { product: "sandrun" },
    { product: "ownsand" },
  ]);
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
  expect(backend.argsOf("sand_rpc").at(-1)).toMatchObject({
    path: "/delino.sandcrew.v1.SessionService/ListSessions",
    body: { ownedByCaller: true, organizationId: "org", pageToken: "more" },
  });
  fireEvent.click(screen.getByRole("button", { name: /Open SandCrew/ }));
  expect(backend.argsOf("sand_console")).toEqual([
    { product: "sandcrew", organizationId: "org" },
  ]);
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

  // Escape dismisses the confirmation dialog without canceling the request.
  fireEvent.keyDown(dialog, { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(
    backend
      .argsOf("sand_rpc")
      .filter((args) => String(args.path).endsWith("CancelRequest")),
  ).toHaveLength(0);

  // Confirming inside the alert dialog sends expectedStartAttempts.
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
  expect(await screen.findByText("Builder")).toBeTruthy();
  expect(screen.getByText("macOS")).toBeTruthy();
  // A sandbox without a reported guest OS has no enum name to show.
  expect(await screen.findByText("Unknown · Builder")).toBeTruthy();
  fireEvent.click(await screen.findByRole("button", { name: "Resume" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.ownsand.v1.SandboxService/ResumeSandbox",
      body: { organizationId: "org", sandboxId: "box" },
    }),
  );
});

test("limits Inbox to the caller's waiting and paused sessions", async () => {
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
  });
  renderApp(backend, "#/inbox/org");
  expect(await screen.findByText("Confirm command")).toBeTruthy();
  expect(backend.argsOf("sand_rpc").at(-1)).toMatchObject({
    body: {
      organizationId: "org",
      ownedByCaller: true,
      states: [
        "SESSION_STATE_WAITING_FOR_INPUT",
        "SESSION_STATE_PAUSING",
        "SESSION_STATE_PAUSED",
      ],
    },
  });
  expect(screen.queryByText(/New session/)).toBeNull();
});

test("starts a session with a selectable profile and opens the conversation", async () => {
  const backend = signedIn({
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
      firstMessage: "Check the tests",
      clientRequestId: expect.stringMatching(/^[a-f0-9]{8}-[a-f0-9]{4}-7/),
    },
  });
});

test("stops a turn that waits for permission without granting it", async () => {
  const backend = signedIn({
    GetSession: () => ({
      session: { sessionId: "s", state: "SESSION_STATE_WAITING_FOR_INPUT" },
    }),
    ListSessionEvents: () => ({
      events: [
        {
          sequence: "1",
          sessionState: { state: "AGENT_ACTIVITY_WAITING_FOR_PERMISSION" },
        },
        { sequence: "2", sessionState: { state: 99 } },
      ],
    }),
    CancelTurn: () => ({}),
  });
  renderApp(backend, "#/sessions/org/s");
  fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
  await waitFor(() =>
    expect(backend.argsOf("sand_rpc")).toContainEqual({
      session: "one",
      path: "/delino.sandcrew.v1.SessionService/CancelTurn",
      body: {
        organizationId: "org",
        sessionId: "s",
        clientMessageId: expect.stringMatching(/^[a-f0-9]{8}-[a-f0-9]{4}-7/),
      },
    }),
  );
});

test("hides Stop once the agent becomes idle", async () => {
  const backend = signedIn({
    GetSession: () => ({
      session: { sessionId: "s", state: "SESSION_STATE_RUNNING" },
    }),
    ListSessionEvents: () => ({
      events: [
        { sequence: "1", sessionState: { state: "AGENT_ACTIVITY_WORKING" } },
        { sequence: "2", agentMessageChunk: { content: { text: "Finished" } } },
        { sequence: "3", sessionState: { state: "AGENT_ACTIVITY_IDLE" } },
      ],
    }),
  });
  renderApp(backend, "#/sessions/org/s");
  expect(await screen.findByText(/Finished/)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
});

test("cannot start a session when the organization disallows every selectable profile", async () => {
  const backend = signedIn({
    ListRunnerProfiles: () => ({
      profiles: [
        { runnerProfileId: "blocked", name: "Blocked", selectable: true },
      ],
    }),
  });
  renderApp(backend, "#/sessions/org/new");
  expect(
    await screen.findByText("No runner profile is available"),
  ).toBeTruthy();
  expect(screen.queryByLabelText("First message")).toBeNull();
});

test("switches organizations from the unified top bar switcher", async () => {
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path, body }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [
              { organizationId: "org-1", name: "Engineering" },
              { organizationId: "org-2", name: "Platform" },
            ],
          }),
        };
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

  renderApp(backend, "#/sessions/org-1");
  expect(await screen.findByText("Eng task")).toBeTruthy();
  const switcher = screen.getByRole("combobox", { name: "Organization" });
  fireEvent.click(switcher);
  fireEvent.click(await screen.findByRole("option", { name: "Platform" }));
  expect(await screen.findByText("Platform deploy")).toBeTruthy();
  expect(window.location.hash).toBe("#/sessions/org-2");
});

test("stops auto-scrolling the chat transcript while the user scrolled up", async () => {
  const backend = signedIn({
    GetSession: () => ({
      session: {
        sessionId: "s",
        label: "Long output",
        state: "SESSION_STATE_RUNNING",
      },
    }),
    SendMessage: () => ({}),
    ListSessionEvents: (body) => {
      const after = body.afterSequence;
      if (after === "1") {
        return {
          events: [
            {
              sequence: "2",
              agentMessageChunk: { content: { text: "\nSecond chunk" } },
            },
          ],
        };
      }
      if (after === "2") {
        return {
          events: [
            {
              sequence: "3",
              agentMessageChunk: { content: { text: "\nThird chunk" } },
            },
          ],
        };
      }
      if (after === "3") {
        return {
          events: [
            {
              sequence: "4",
              agentMessageChunk: { content: { text: "\nFourth chunk" } },
            },
          ],
        };
      }
      return {
        events: [
          {
            sequence: "1",
            agentMessageChunk: { content: { text: "First chunk" } },
          },
        ],
        nextSequence: "1",
      };
    },
  });
  const scrollCalls: Array<ScrollIntoViewOptions | boolean | undefined> = [];
  const originalScrollIntoView = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (arg) {
    scrollCalls.push(arg);
  };
  try {
    const view = renderApp(backend, "#/sessions/org/s");
    expect(await screen.findByText(/First chunk/)).toBeTruthy();
    expect(await screen.findByText(/Second chunk/)).toBeTruthy();
    const initialCalls = scrollCalls.length;
    expect(initialCalls).toBeGreaterThan(0);

    const transcript = view.container.querySelector(".chat-transcript");
    const marker = transcript?.lastElementChild as HTMLElement | null;
    expect(marker).toBeTruthy();

    // Simulate scrolling up so the transcript end is below the viewport.
    marker!.getBoundingClientRect = () =>
      ({
        top: window.innerHeight + 240,
        bottom: window.innerHeight + 240,
        left: 0,
        right: 0,
        width: 0,
        height: 0,
        x: 0,
        y: window.innerHeight + 240,
        toJSON: () => ({}),
      }) as DOMRect;
    fireEvent.scroll(window);

    // Trigger an event refetch and verify auto-scroll does not fire.
    const field = screen.getByLabelText("Message") as HTMLTextAreaElement;
    fireEvent.input(field, { target: { value: "Check" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    expect(await screen.findByText(/Third chunk/)).toBeTruthy();
    expect(scrollCalls.length).toBe(initialCalls);

    // Scroll back near the bottom and verify auto-scroll resumes on the next update.
    marker!.getBoundingClientRect = () =>
      ({
        top: window.innerHeight - 200,
        bottom: window.innerHeight - 200,
        left: 0,
        right: 0,
        width: 0,
        height: 0,
        x: 0,
        y: window.innerHeight - 200,
        toJSON: () => ({}),
      }) as DOMRect;
    fireEvent.scroll(window);

    fireEvent.input(field, { target: { value: "Follow again" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    expect(await screen.findByText(/Fourth chunk/)).toBeTruthy();
    expect(scrollCalls.length).toBe(initialCalls + 1);
  } finally {
    Element.prototype.scrollIntoView = originalScrollIntoView;
  }
});

test("keeps a focusable heading while opening an uncached conversation", async () => {
  let resolveSession!: (value: { status: number; body: string }) => void;
  const sessionResponse = new Promise<{ status: number; body: string }>(
    (resolve) => {
      resolveSession = resolve;
    },
  );
  const backend = new FakeBackend()
    .on("sand_status", () => ({ configured: true, session: "one" }))
    .on("sand_rpc", ({ path }) => {
      const name = String(path).split("/").at(-1)!;
      if (name === "ListOrganizations") {
        return {
          status: 200,
          body: JSON.stringify({
            organizations: [{ organizationId: "org", name: "Engineering" }],
          }),
        };
      }
      if (name === "ListSessions") {
        return {
          status: 200,
          body: JSON.stringify({
            sessions: [
              {
                sessionId: "s",
                label: "Uncached chat",
                state: "SESSION_STATE_RUNNING",
              },
            ],
          }),
        };
      }
      if (name === "GetSession") {
        return sessionResponse;
      }
      if (name === "ListSessionEvents") {
        return { status: 200, body: JSON.stringify({ events: [] }) };
      }
      throw { code: "internal" };
    });

  renderApp(backend, "#/sessions/org");
  const link = await screen.findByRole("link", { name: /Uncached chat/ });
  link.focus();
  await go("#/sessions/org/s");

  const heading = await screen.findByRole("heading", { name: "Sessions" });
  expect(heading.hasAttribute("data-screen-title")).toBe(true);
  expect(document.activeElement).toBe(heading);

  resolveSession({
    status: 200,
    body: JSON.stringify({
      session: {
        sessionId: "s",
        label: "Uncached chat",
        state: "SESSION_STATE_RUNNING",
      },
    }),
  });
  expect(await screen.findByRole("heading", { name: "Uncached chat" })).toBe(
    heading,
  );
  expect(document.activeElement).toBe(heading);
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
  // The catalog is a separate chunk, so it cannot load before this turn ends.
  fireEvent.click(korean);
  expect(select.textContent).toContain("한국어");
  await waitFor(() => expect(document.documentElement.lang).toBe("ko"));
});

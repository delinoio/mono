// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { TransportCloseReason } from "@delino/byoa-protocol/transport";
import {
  Agent,
  AgentCapability,
  LoginMethod,
} from "@delino/byoa-protocol/v1/agent_pb";
import {
  PermissionMode,
  PermissionOptionKind,
  RunOutcome,
  type ToolCallSchema,
  ToolCallStatus,
  ToolKind,
} from "@delino/byoa-protocol/v1/run_pb";
import {
  type ClientMessage,
  ErrorCode,
} from "@delino/byoa-protocol/v1/wire_pb";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { type ReactNode, StrictMode } from "react";
import {
  AgentSetup,
  ByoaProvider,
  type ByoaProviderProps,
  Platform,
  Run,
  RunStatus,
  type RunRequest,
  RunView,
  useRun,
} from "./index.ts";
import type { RunResult } from "./hooks.ts";
import { idleRun, RunItemType } from "./run-state.ts";
import { FakeByoa, loggedOutAgent, readyAgent } from "./testing/fake-byoa.ts";

afterEach(cleanup);

function show(
  byoa: FakeByoa,
  children: ReactNode,
  props: Partial<ByoaProviderProps> = {},
) {
  return render(
    <StrictMode>
      <ByoaProvider transport={byoa} platform={Platform.MacOS} {...props}>
        {children}
      </ByoaProvider>
    </StrictMode>,
  );
}

/** Waits for the row of an agent. */
async function row(name: string) {
  const radio = await screen.findByRole("radio", { name });
  const element = radio.closest<HTMLElement>(".byoa-agent");
  if (!element) throw new Error("no row");
  return within(element);
}

const lastRequest = (
  byoa: FakeByoa,
  name: ClientMessage["request"]["case"],
) => {
  const message = byoa.requests.findLast(
    ({ request }) => request.case === name,
  );
  if (!message) throw new Error(`no ${name} request`);
  return message;
};

describe("AgentSetup", () => {
  test("selects only a ready agent", async () => {
    const onValueChange = rs.fn();
    show(new FakeByoa(), <AgentSetup onValueChange={onValueChange} />);
    const codex = await row("Codex");
    codex.getByText("Plus plan, dana@example.com");
    fireEvent.click(codex.getByRole("radio"));
    expect(onValueChange).toHaveBeenCalledWith(Agent.CODEX);
    expect(codex.getByRole<HTMLInputElement>("radio").checked).toBe(true);
    for (const name of ["Claude Code", "Grok", "Antigravity", "OpenCode"]) {
      const radio = (await row(name)).getByRole<HTMLInputElement>("radio");
      expect(radio.disabled).toBe(true);
    }
  });

  test("shows the command for each step in a terminal", async () => {
    show(new FakeByoa(), <AgentSetup />);
    for (const [name, button, command] of [
      ["OpenCode", "Set up", "curl -fsSL https://opencode.ai/install | bash"],
      ["Antigravity", "Update", "agy update"],
      ["Claude Code", "Log in", "claude auth login"],
    ] as const) {
      const agent = await row(name);
      const toggle = agent.getByRole("button", { name: `${button}, ${name}` });
      expect(toggle.getAttribute("aria-expanded")).toBe("false");
      fireEvent.click(toggle);
      agent.getByText(command);
      fireEvent.click(agent.getByRole("button", { name: `Close, ${name}` }));
      expect(agent.queryByText(command)).toBeNull();
    }
    expect(screen.getByText(/0\.9\.0 is too old/)).toBeTruthy();
  });

  test("copies a command", async () => {
    const writeText = rs.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    show(new FakeByoa(), <AgentSetup />, { platform: Platform.Windows });
    const agent = await row("OpenCode");
    fireEvent.click(agent.getByRole("button", { name: "Set up, OpenCode" }));
    fireEvent.click(agent.getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenCalledWith("npm install -g opencode-ai");
    await agent.findByRole("button", { name: "Copied" });
  });

  test("reports no copy when the page cannot copy", async () => {
    const errors: unknown[] = [];
    const onError = (event: ErrorEvent) => errors.push(event.error);
    window.addEventListener("error", onError);
    const rejecting = rs.fn().mockRejectedValue(new Error("denied"));
    try {
      // An insecure context has no Clipboard API.
      for (const clipboard of [undefined, { writeText: rejecting }]) {
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: clipboard,
        });
        show(new FakeByoa(), <AgentSetup />);
        const agent = await row("OpenCode");
        fireEvent.click(
          agent.getByRole("button", { name: "Set up, OpenCode" }),
        );
        await act(async () => {
          fireEvent.click(agent.getByRole("button", { name: "Copy" }));
        });
        agent.getByRole("button", { name: "Copy" });
        agent.getByText("curl -fsSL https://opencode.ai/install | bash");
        cleanup();
      }
    } finally {
      window.removeEventListener("error", onError);
    }
    expect(rejecting).toHaveBeenCalledTimes(1);
    expect(errors).toEqual([]);
  });

  test("completes a login with a code", async () => {
    const byoa = new FakeByoa();
    const openUrl = rs.fn();
    show(byoa, <AgentSetup />, { openUrl });
    const grok = await row("Grok");
    fireEvent.click(grok.getByRole("button", { name: "Log in, Grok" }));
    await grok.findByText("Starting the login");
    const { id, request } = lastRequest(byoa, "login");
    expect(request.value).toMatchObject({
      agent: Agent.GROK,
      method: LoginMethod.DEVICE_CODE,
    });
    const progress = (verificationUrl: string) =>
      act(() =>
        byoa.answer(id, {
          case: "loginProgress",
          value: {
            step: {
              case: "deviceCode",
              value: { verificationUrl, userCode: "AB12-CD34" },
            },
          },
        }),
      );
    progress("javascript:alert(1)");
    grok.getByText("AB12-CD34");
    fireEvent.click(grok.getByRole("button", { name: "Open login page" }));
    expect(openUrl).not.toHaveBeenCalled();
    progress("https://example.com/device");
    fireEvent.click(grok.getByRole("button", { name: "Open login page" }));
    expect(openUrl).toHaveBeenCalledWith("https://example.com/device");

    act(() =>
      byoa.answer(id, {
        case: "login",
        value: { status: readyAgent(Agent.GROK) },
      }),
    );
    await grok.findByText("Subscription");
    expect(grok.queryByText("AB12-CD34")).toBeNull();
  });

  test("cancels a login without an error and keeps the focus in the row", async () => {
    const byoa = new FakeByoa();
    show(byoa, <AgentSetup />);
    const grok = await row("Grok");
    fireEvent.click(grok.getByRole("button", { name: "Log in, Grok" }));
    const cancel = await grok.findByRole("button", { name: "Cancel, Grok" });
    cancel.focus();
    fireEvent.click(cancel);
    await grok.findByRole("button", { name: "Log in, Grok" });
    expect(grok.queryByRole("alert")).toBeNull();
    expect(document.activeElement?.className).toBe("byoa-agent");
  });

  test("shows why a login failed", async () => {
    const byoa = new FakeByoa();
    byoa.onRequest = ({ id }) => byoa.fail(id, ErrorCode.LOGIN_FAILED);
    show(byoa, <AgentSetup />);
    const grok = await row("Grok");
    fireEvent.click(grok.getByRole("button", { name: "Log in, Grok" }));
    const alert = await grok.findByRole("alert");
    expect(alert.textContent).toBe(
      "Grok did not complete the login. Try again.",
    );
  });

  test("does not blame another window for a login in progress", async () => {
    const byoa = new FakeByoa();
    byoa.onRequest = ({ id }) => byoa.fail(id, ErrorCode.LOGIN_IN_PROGRESS);
    show(byoa, <AgentSetup />);
    const grok = await row("Grok");
    fireEvent.click(grok.getByRole("button", { name: "Log in, Grok" }));
    const alert = await grok.findByRole("alert");
    expect(alert.textContent).toBe(
      "A login or logout of Grok is already in progress. Complete or cancel it first.",
    );
  });

  test.each([
    {
      agent: Agent.CODEX,
      name: "Codex",
      methods: [LoginMethod.BROWSER, LoginMethod.DEVICE_CODE],
      step: { case: "browser", value: { url: "https://example.com/login" } },
      progressText: "Complete the login in your browser.",
    },
    {
      agent: Agent.GROK,
      name: "Grok",
      methods: [LoginMethod.DEVICE_CODE],
      step: {
        case: "deviceCode",
        value: {
          verificationUrl: "https://example.com/device",
          userCode: "AB12-CD34",
        },
      },
      progressText: "AB12-CD34",
    },
  ] as const)(
    "keeps $name's logout confirmation closed after login",
    async ({ agent, name, methods, step, progressText }) => {
      const byoa = new FakeByoa();
      const options = {
        loginMethods: [...methods],
        capabilities: [AgentCapability.LOGOUT],
      };
      const ready = readyAgent(agent, options);
      byoa.agents = [ready];
      show(byoa, <AgentSetup defaultValue={agent} />);

      const current = await row(name);
      const trigger = `Log out, ${name}`;
      const hint = /also logs you out/;
      const logoutRequests = () =>
        byoa.requests.filter(({ request }) => request.case === "logout");

      fireEvent.click(current.getByRole("button", { name: trigger }));
      current.getByText(hint);
      expect(logoutRequests()).toHaveLength(0);
      fireEvent.click(
        current.getByRole("button", { name: "Keep me logged in" }),
      );
      expect(current.queryByText(hint)).toBeNull();
      expect(logoutRequests()).toHaveLength(0);
      expect(current.getByRole<HTMLInputElement>("radio").checked).toBe(true);

      fireEvent.click(current.getByRole("button", { name: trigger }));
      fireEvent.click(current.getByRole("button", { name: "Log out" }));
      expect(logoutRequests()).toHaveLength(1);
      act(() =>
        byoa.answer(lastRequest(byoa, "logout").id, {
          case: "logout",
          value: { status: loggedOutAgent(agent, options) },
        }),
      );
      await current.findByText("Not logged in");
      expect(current.getByRole<HTMLInputElement>("radio").checked).toBe(false);

      fireEvent.click(current.getByRole("button", { name: `Log in, ${name}` }));
      const login = lastRequest(byoa, "login");
      expect(login.request.value).toMatchObject({ agent, method: methods[0] });
      act(() =>
        byoa.answer(login.id, {
          case: "loginProgress",
          value: { step },
        }),
      );
      await current.findByText(progressText);
      current.getByRole("button", { name: `Cancel, ${name}` });
      act(() =>
        byoa.answer(login.id, {
          case: "login",
          value: { status: ready },
        }),
      );
      await current.findByText("Subscription");
      expect(current.queryByText(hint)).toBeNull();
      expect(
        current.queryByRole("button", { name: "Keep me logged in" }),
      ).toBeNull();
      expect(current.queryByRole("button", { name: "Log out" })).toBeNull();

      fireEvent.click(current.getByRole("button", { name: trigger }));
      current.getByText(hint);
      expect(logoutRequests()).toHaveLength(1);
    },
  );

  test("discards open details when a refresh changes the agent state", async () => {
    const byoa = new FakeByoa();
    const initial = byoa.agents;
    show(byoa, <AgentSetup />);
    const codex = await row("Codex");
    const openCode = await row("OpenCode");
    const refresh = screen.getByRole("button", { name: "Check again" });
    const install = "curl -fsSL https://opencode.ai/install | bash";

    fireEvent.click(codex.getByRole("button", { name: "Log out, Codex" }));
    codex.getByText(/also logs you out/);
    fireEvent.click(openCode.getByRole("button", { name: "Set up, OpenCode" }));
    openCode.getByText(install);
    byoa.agents = [loggedOutAgent(Agent.CODEX), readyAgent(Agent.OPENCODE)];
    fireEvent.click(refresh);
    await codex.findByText("Not logged in");
    await openCode.findByText("Subscription");
    expect(codex.queryByText(/also logs you out/)).toBeNull();
    expect(openCode.queryByText(install)).toBeNull();

    byoa.agents = initial;
    fireEvent.click(refresh);
    await codex.findByText("Plus plan, dana@example.com");
    expect(codex.queryByText(/also logs you out/)).toBeNull();
    expect(openCode.queryByText(install)).toBeNull();
    codex.getByRole("button", { name: "Log out, Codex" });
    openCode.getByRole("button", { name: "Set up, OpenCode" });
  });

  test("explains a problem of the command and recovers", async () => {
    const byoa = new FakeByoa();
    byoa.failure = TransportCloseReason.CommandNotFound;
    show(byoa, <AgentSetup />, { installCommand: "install byoa" });
    await screen.findByText("BYOA is not installed");
    screen.getByText("install byoa");
    byoa.failure = undefined;
    byoa.protocolSupported = false;
    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    await screen.findByText("BYOA needs an update");
    byoa.protocolSupported = true;
    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    await row("Codex");
    act(() => byoa.end(TransportCloseReason.UnexpectedExit));
    await screen.findByText("BYOA stopped");
    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    await row("Codex");
  });

  test("replaces the text", async () => {
    show(new FakeByoa(), <AgentSetup />, {
      messages: {
        setupTitle: "에이전트 선택",
        agentStatus: ({ state }) => state,
      },
    });
    await screen.findByRole("radiogroup", { name: "에이전트 선택" });
    screen.getByText("not-installed");
  });
});

const request: RunRequest = {
  agent: Agent.CODEX,
  prompt: "Fix it",
  workingDirectory: "/work",
};

function RunExample({ request }: { request: RunRequest }) {
  const run = useRun();
  return (
    <>
      <button type="button" onClick={() => run.start(request)}>
        Start
      </button>
      <RunView run={run} />
    </>
  );
}

async function startRun(byoa: FakeByoa, value = request) {
  const view = show(byoa, <RunExample request={value} />);
  await waitFor(() => lastRequest(byoa, "listAgents"));
  fireEvent.click(screen.getByRole("button", { name: "Start" }));
  await waitFor(() => lastRequest(byoa, "startRun"));
  const { id } = lastRequest(byoa, "startRun");
  act(() =>
    byoa.event(id, { case: "started", value: { sessionId: "s", model: "m" } }),
  );
  return { id, ...view };
}

const status = () => screen.getByRole("status").textContent;

test.each([
  ["/work/a.ts", "/", "work/a.ts"],
  ["/work/a.ts", "/work", "a.ts"],
  ["/work/a.ts", "/work/", "a.ts"],
  ["C:\\work\\a.ts", "C:\\", "work\\a.ts"],
  ["/workshop/b.ts", "/work", "/workshop/b.ts"],
  ["/work/a.ts", "", "/work/a.ts"],
  ["work/a.ts", "/", "work/a.ts"],
  ["/", "/", "/"],
])("displays %s relative to %s as %s", (path, directory, displayed) => {
  expect(Run.relativePath(path, directory)).toBe(displayed);
});

describe("RunView", () => {
  test.each([
    ["/", "work/a.ts"],
    ["/work", "a.ts"],
  ])("shows file paths in a run started from %s", async (directory, path) => {
    const byoa = new FakeByoa();
    const { id, container } = await startRun(byoa, {
      ...request,
      workingDirectory: directory,
    });
    const readCall = {
      toolCallId: "read",
      kind: ToolKind.READ,
      paths: ["/work/a.ts"],
    };
    act(() => {
      byoa.event(id, { case: "toolCall", value: readCall });
      byoa.event(id, {
        case: "permissionRequest",
        value: {
          permissionRequestId: "1",
          toolCall: { ...readCall, command: "cat a.ts" },
        },
      });
    });
    expect(container.querySelector(".byoa-tool-title code")?.textContent).toBe(
      path,
    );
    const permission = screen.getByRole("group", {
      name: "Codex wants to read files",
    });
    expect(permission.querySelector(".byoa-path")?.textContent).toBe(path);
    expect(container.textContent).not.toContain("/work/a.ts");
  });

  test("shows the output as text", async () => {
    const byoa = new FakeByoa();
    const { id, container } = await startRun(byoa);
    expect(lastRequest(byoa, "startRun").request.value).toMatchObject({
      permissionMode: PermissionMode.ASK,
      prompt: "Fix it",
      sessionId: "",
    });
    act(() => {
      byoa.event(id, {
        case: "messageChunk",
        value: { textId: "1", text: "<b>Hel" },
      });
      byoa.event(id, {
        case: "toolCall",
        value: {
          toolCallId: "t",
          title: "Edit",
          kind: ToolKind.EDIT,
          status: ToolCallStatus.IN_PROGRESS,
          paths: ["/work/src/a.ts", "/workshop/b.ts"],
        },
      });
      byoa.event(id, {
        case: "messageChunk",
        value: { textId: "1", text: "lo</b>" },
      });
      byoa.event(id, {
        case: "toolCall",
        value: {
          toolCallId: "t",
          title: "Edit",
          kind: ToolKind.EDIT,
          status: ToolCallStatus.COMPLETED,
          paths: ["/work/src/a.ts", "/workshop/b.ts"],
          diffs: [
            { path: "/work/src/a.ts", unifiedDiff: "@@ -1 +1 @@\n-a\n+b\n" },
          ],
        },
      });
    });
    screen.getByText("<b>Hello</b>");
    screen.getByText("src/a.ts, /workshop/b.ts");
    screen.getByText("Done");
    expect(container.querySelector('[data-line="added"]')?.textContent).toBe(
      "+b\n",
    );
    expect(status()).toBe("Codex is working");
    act(() =>
      byoa.answer(id, {
        case: "run",
        value: { outcome: RunOutcome.COMPLETED },
      }),
    );
    await waitFor(() => expect(status()).toBe("Finished"));
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
  });

  test("answers a permission request with an option of the agent", async () => {
    const byoa = new FakeByoa();
    const { id, container } = await startRun(byoa);
    act(() =>
      byoa.event(id, {
        case: "permissionRequest",
        value: {
          permissionRequestId: "7",
          toolCall: {
            toolCallId: "t",
            kind: ToolKind.EXECUTE,
            command: "rm a",
          },
          reason: "It is old",
          options: [
            {
              optionId: "yes",
              label: "Yes, once",
              kind: PermissionOptionKind.ALLOW_ONCE,
            },
            {
              optionId: "no",
              label: "No",
              kind: PermissionOptionKind.REJECT_ONCE,
            },
          ],
        },
      }),
    );
    const group = within(
      screen.getByRole("group", { name: "Codex wants to run a command" }),
    );
    group.getByText("rm a");
    group.getByText("It is old");
    expect(status()).toBe("Waiting for your answer");
    // A new request does not take the focus.
    expect(document.activeElement).not.toBe(
      group.getByRole("button", { name: "Yes, once" }),
    );
    const option = group.getByRole("button", { name: "Yes, once" });
    option.focus();
    fireEvent.click(option);
    await waitFor(() => expect(screen.queryByRole("group")).toBeNull());
    expect(lastRequest(byoa, "answerPermission").request.value).toMatchObject({
      runId: id,
      permissionRequestId: "7",
      optionId: "yes",
    });
    expect(document.activeElement).toBe(container.querySelector(".byoa-run"));
  });

  test("preserves the separation between requested access and the reason", async () => {
    const byoa = new FakeByoa();
    const { id } = await startRun(byoa);
    const reason =
      "Requested access: network, write /data with spaces\n\nSave the output.";
    act(() =>
      byoa.event(id, {
        case: "permissionRequest",
        value: {
          permissionRequestId: "1",
          toolCall: {
            toolCallId: "permissions",
            kind: ToolKind.OTHER,
            title: "Use additional permissions",
          },
          reason,
        },
      }),
    );
    const description = screen.getByText(
      "Requested access: network, write /data with spaces Save the output.",
    );
    expect(description.textContent).toBe(reason);
    expect(description.matches(".byoa-permission-reason")).toBe(true);
    // happy-dom does not apply the styles inside the byoa cascade layer.
    const css = readFileSync(new URL("./styles.css", import.meta.url), "utf8");
    const rule = css.match(/\.byoa-permission-reason\s*\{([^}]+)\}/)?.[1];
    expect(rule).toContain("white-space: pre-wrap;");
    expect(rule).toContain("overflow-wrap: anywhere;");
  });

  test("shows the complete action of a permission request", async () => {
    const byoa = new FakeByoa();
    const { id } = await startRun(byoa);
    const ask = (
      permissionRequestId: string,
      toolCall: MessageInitShape<typeof ToolCallSchema>,
    ) => {
      act(() =>
        byoa.event(id, {
          case: "permissionRequest",
          value: {
            permissionRequestId,
            toolCall,
            options: [{ optionId: "no", label: `No ${permissionRequestId}` }],
          },
        }),
      );
      const button = screen.getByRole("button", {
        name: `No ${permissionRequestId}`,
      });
      const card = button.closest<HTMLElement>('[role="group"]');
      if (!card) throw new Error("no card");
      return [...card.querySelectorAll("code, .byoa-hint")].map(
        (element) => element.textContent,
      );
    };
    const paths = ["/work/a", "/work/ab"];
    // The title has only a part of the paths.
    expect(
      ask("1", { title: "Delete ab", kind: ToolKind.OTHER, paths }),
    ).toEqual(["Delete ab", "a", "ab"]);
    // The command stays visible for an action that only reads.
    expect(
      ask("2", { command: "cat a", kind: ToolKind.READ, paths: ["/work/a"] }),
    ).toEqual(["cat a", "a"]);
    expect(ask("3", { kind: ToolKind.EDIT, paths })).toEqual(["a, ab"]);
    expect(
      ask("4", {
        title: "Patch",
        kind: ToolKind.OTHER,
        diffs: [{ path: "/work/c", unifiedDiff: "+x" }],
        truncated: true,
      }),
    ).toEqual([
      "Patch",
      "c",
      "This was too long, so only part of it is shown.",
    ]);
    expect(
      ask("5", {
        kind: ToolKind.EXECUTE,
        workingDirectory: "/outside\u202e\nwork",
        workingDirectoryOutsideRun: true,
      }),
    ).toEqual([
      "",
      "/outsidework",
      "This tool is working outside the run directory.",
    ]);
    screen.getByLabelText("c", { selector: "pre" });
  });

  test("shows diff paths relative to the working directory", async () => {
    const byoa = new FakeByoa();
    const { id, container } = await startRun(byoa);
    const diff = (path: string) => ({ path, unifiedDiff: "+x" });
    const shown = (parent: Element) => ({
      paths: [...parent.querySelectorAll(".byoa-path")].map(
        (element) => element.textContent,
      ),
      labels: [...parent.querySelectorAll("pre")].map((element) =>
        element.getAttribute("aria-label"),
      ),
    });
    const tool = (toolCallId: string, paths: string[]) => ({
      toolCallId,
      kind: ToolKind.EDIT,
      diffs: paths.map(diff),
    });
    act(() => {
      byoa.event(id, {
        case: "toolCall",
        value: tool("inside", ["/work/a", "/work/b"]),
      });
      byoa.event(id, {
        case: "toolCall",
        value: tool("outside", ["/work/a", "/workshop/b.ts"]),
      });
      byoa.event(id, {
        case: "permissionRequest",
        value: {
          permissionRequestId: "1",
          toolCall: tool("ask", ["/work/a", "/work/b"]),
        },
      });
    });
    const [inside, outside] = container.querySelectorAll(".byoa-tool");
    expect(shown(inside)).toEqual({ paths: ["a", "b"], labels: ["a", "b"] });
    expect(shown(outside)).toEqual({
      paths: ["a", "/workshop/b.ts"],
      labels: ["a", "/workshop/b.ts"],
    });
    expect(shown(screen.getByRole("group"))).toEqual({
      paths: ["a", "b"],
      labels: ["a", "b"],
    });
  });

  test("stops a run", async () => {
    const byoa = new FakeByoa();
    const { id } = await startRun(byoa);
    act(() =>
      byoa.event(id, {
        case: "toolCall",
        value: {
          toolCallId: "t",
          title: "x",
          status: ToolCallStatus.IN_PROGRESS,
        },
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    await waitFor(() => expect(status()).toBe("You stopped this run"));
    expect(lastRequest(byoa, "cancel").request.value).toMatchObject({
      targetId: id,
    });
    screen.getByText("Failed");
  });

  test("cancels the run of an unmounted component", async () => {
    const byoa = new FakeByoa();
    const { id, rerender } = await startRun(byoa);
    rerender(
      <StrictMode>
        <ByoaProvider transport={byoa} platform={Platform.MacOS} />
      </StrictMode>,
    );
    await waitFor(() =>
      expect(lastRequest(byoa, "cancel").request.value).toMatchObject({
        targetId: id,
      }),
    );
  });

  test("explains how a run ended", async () => {
    for (const [end, title, detail] of [
      [
        (byoa: FakeByoa, id: string) =>
          byoa.answer(id, {
            case: "run",
            value: { outcome: RunOutcome.REJECTED },
          }),
        "Codex stopped after you rejected an action",
        undefined,
      ],
      [
        (byoa: FakeByoa, id: string) =>
          byoa.fail(
            id,
            ErrorCode.USAGE_LIMIT_REACHED,
            new Date(Date.now() + 60_000),
          ),
        "Your Codex plan has no usage left",
        /You can run it again after/,
      ],
      [
        (byoa: FakeByoa, id: string) => byoa.fail(id, ErrorCode.LOGIN_REQUIRED),
        "The run failed",
        /Log in to Codex/,
      ],
      [
        (byoa: FakeByoa) => byoa.end(TransportCloseReason.UnexpectedExit),
        "The run failed",
        /BYOA stopped before the run ended/,
      ],
    ] as const) {
      const byoa = new FakeByoa();
      const { id } = await startRun(byoa);
      act(() => end(byoa, id));
      await waitFor(() => expect(status()).toBe(title));
      if (detail) screen.getByText(detail);
      cleanup();
    }
  });

  test("opens the connection again for a new run", async () => {
    const byoa = new FakeByoa();
    await startRun(byoa);
    act(() => byoa.end(TransportCloseReason.UnexpectedExit));
    await waitFor(() => expect(status()).toBe("The run failed"));
    const before = byoa.requests.length;
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    await waitFor(() =>
      expect(
        byoa.requests.slice(before).map(({ request }) => request.case),
      ).toEqual(["hello", "startRun"]),
    );
  });

  test("cancels a run that did not reach byoa yet", async () => {
    const byoa = new FakeByoa();
    await startRun(byoa);
    act(() => byoa.end(TransportCloseReason.UnexpectedExit));
    await waitFor(() => expect(status()).toBe("The run failed"));
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
    await waitFor(() => expect(status()).toBe("You stopped this run"));
  });
});

describe("application-managed runs", () => {
  test("accepts one answer at a time without opening a connection", async () => {
    const pending = Promise.withResolvers<void>();
    const submit = rs.fn((_id: string) => pending.promise);
    render(
      <Run.PermissionOptions
        options={[
          { id: "once", label: "Once", kind: PermissionOptionKind.ALLOW_ONCE },
          { id: "deny", label: "Deny", kind: PermissionOptionKind.REJECT_ONCE },
        ]}
        onAnswer={submit}
      />,
    );
    const once = screen.getByRole("button", { name: "Once" });
    const deny = screen.getByRole("button", { name: "Deny" });
    fireEvent.click(once);
    expect(once.getAttribute("aria-busy")).toBe("true");
    expect(deny.hasAttribute("disabled")).toBe(true);
    fireEvent.click(deny);
    expect(submit.mock.calls).toEqual([["once"]]);
    await act(async () => pending.resolve());
    expect(deny.hasAttribute("disabled")).toBe(false);
    await act(async () => {
      fireEvent.click(deny);
    });
    expect(submit.mock.calls).toEqual([["once"], ["deny"]]);
  });

  test("keeps options disabled by an externally pending answer", () => {
    const submit = rs.fn(() => Promise.resolve());
    const options = [
      { id: "once", label: "Once", kind: PermissionOptionKind.ALLOW_ONCE },
      { id: "deny", label: "Deny", kind: PermissionOptionKind.REJECT_ONCE },
    ];
    const view = render(
      <Run.PermissionOptions
        options={options}
        onAnswer={submit}
        pendingOptionId="once"
      />,
    );
    const once = screen.getByRole("button", { name: "Once" });
    const deny = screen.getByRole("button", { name: "Deny" });
    expect(once.hasAttribute("disabled")).toBe(true);
    expect(once.getAttribute("aria-busy")).toBe("true");
    expect(deny.hasAttribute("disabled")).toBe(true);
    fireEvent.click(once);
    fireEvent.click(deny);
    expect(submit).not.toHaveBeenCalled();

    view.rerender(
      <Run.PermissionOptions options={options} onAnswer={submit} />,
    );
    expect(once.hasAttribute("disabled")).toBe(false);
    expect(once.getAttribute("aria-busy")).toBeNull();
    expect(deny.hasAttribute("disabled")).toBe(false);
  });

  test("stops a waiting run and hides the control after completion", () => {
    const cancel = rs.fn();
    const control = (status: RunStatus) => (
      <Run.CancelButton status={status} onCancel={cancel}>
        Stop
      </Run.CancelButton>
    );
    const view = render(control(RunStatus.WaitingForPermission));
    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(cancel).toHaveBeenCalledTimes(1);
    view.rerender(control(RunStatus.Completed));
    expect(screen.queryByRole("button")).toBeNull();
  });

  test("replaces the element of the run output", () => {
    const run: RunResult = {
      ...idleRun,
      status: RunStatus.Completed,
      items: [{ type: RunItemType.Message, id: "1", text: "Hello" }],
      request: undefined,
      start: () => {},
      cancel: () => {},
      answer: () => {},
    };
    const renderItem = (item: RunResult["items"][number]) => <p>{item.type}</p>;
    const show = (output: ReactNode) => {
      const { container } = render(<Run.Root run={run}>{output}</Run.Root>);
      const element = container.firstElementChild?.firstElementChild;
      const result = [
        element?.tagName,
        element?.getAttribute("class"),
        element?.getAttribute("data-state"),
        element?.textContent,
      ];
      cleanup();
      return result;
    };
    const state = RunStatus.Completed;

    expect(
      show(<Run.Output className="mine">{renderItem}</Run.Output>),
    ).toEqual(["DIV", "mine", state, RunItemType.Message]);
    expect(
      show(
        <Run.Output className="mine" render={<section className="theirs" />}>
          {renderItem}
        </Run.Output>,
      ),
    ).toEqual(["SECTION", "mine theirs", state, RunItemType.Message]);
    const renderOutput = rs.fn((props: Record<string, unknown>) => (
      <article {...props} />
    ));
    expect(
      show(<Run.Output render={renderOutput}>{renderItem}</Run.Output>),
    ).toEqual(["ARTICLE", null, state, RunItemType.Message]);
    expect(renderOutput.mock.calls[0]?.[0]).toMatchObject({
      "data-state": state,
      children: expect.any(Array),
    });
  });
});

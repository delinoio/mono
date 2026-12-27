// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type ServiceImpl,
} from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  Action,
  Kind,
  Mode,
  Status,
  WorkflowService,
  WorkflowSchema,
  type Workflow,
  type InterveneRequest,
  type SaveMemoryRequest,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { afterEach, expect, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { App } from "./App.tsx";
import { readConfig } from "./config.ts";
import { Workflows } from "./Workflows.tsx";
import { MemoryPanel } from "./Memory.tsx";
import { Timeline } from "./Runs.tsx";
import { I18nProvider } from "./i18n.ts";
import messages from "../i18n/messages/en.json";

const clients = new Set<QueryClient>();
afterEach(() => {
  cleanup();
  for (const client of clients) client.clear();
  clients.clear();
});

function mount(
  ui: ReactNode,
  service: Partial<ServiceImpl<typeof WorkflowService>> = {},
) {
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, service),
  );
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  clients.add(client);
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>{ui}</QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
}

test("requires Logto and refuses to send user tokens to a non-origin or insecure remote host", () => {
  mount(<App config={readConfig({})} />);
  expect(screen.getByRole("alert").textContent).toBe(messages.config);
  expect(screen.getByRole("combobox").children.length).toBe(8);
  for (const input of [
    "https://user@test.io",
    "https://api.io/path/..",
    "https://api.io#hash",
    "http://test.io",
  ]) {
    expect(() => readConfig({ PUBLIC_API_ORIGIN: input })).toThrow();
  }
  expect(
    readConfig({ PUBLIC_API_ORIGIN: "http://127.0.0.1:8095" }).apiOrigin,
  ).toBe("http://127.0.0.1:8095");
});

function enter(name: string, value: string) {
  fireEvent.change(screen.getByLabelText(name), { target: { value } });
}

test("Console pins the organization when listing profiles and saving a workflow", async () => {
  const organizations: string[] = [];
  let saved: Workflow | undefined;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: saved ? [saved] : [] }),
    listRunnerProfiles: ({ organizationId }) => {
      organizations.push(organizationId);
      return { profiles: [{ runnerProfileId: "linux", name: "Linux dev" }] };
    },
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      saved = create(WorkflowSchema, {
        ...workflow,
        workflowId: "workflow",
        revision: 1,
      });
      return { workflow: saved };
    },
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByText("Linux dev");
  expect(screen.queryByLabelText("Organization")).toBeNull();
  expect(organizations).toEqual(["studio"]);
  enter("Workflow name", "Release check");
  enter("Goal", "Check the branch");
  enter("Linux runner profile", "linux");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText(messages.noRuns);
  expect(saved?.organizationId).toBe("studio");
});

test("authors a scheduled goal with a chosen Linux profile, preserving drafts when switching modes", async () => {
  let saved: Workflow | undefined;
  mount(<Workflows />, {
    listWorkflows: () => ({ workflows: saved ? [saved] : [] }),
    listRunnerProfiles: ({ organizationId }) =>
      organizationId
        ? { profiles: [{ runnerProfileId: "linux", name: "Linux dev" }] }
        : { organizations: [{ organizationId: "org", name: "Org" }] },
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      saved = create(WorkflowSchema, {
        ...workflow,
        workflowId: "workflow",
        revision: 1,
      });
      return { workflow: saved };
    },
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByText("New workflow");
  enter("Workflow name", "Release check");
  enter("Goal", "Check the upstream branch");
  enter("Constraints", "No changes");
  enter("Authoring mode", String(Mode.TYPESCRIPT));
  expect(
    (screen.getByRole("textbox", { name: "TypeScript" }) as HTMLTextAreaElement)
      .value,
  ).toContain("await command");
  enter("Authoring mode", String(Mode.GOAL));
  await screen.findByText("Org");
  enter("Organization", "org");
  await screen.findByText("Linux dev");
  enter("Linux runner profile", "linux");
  enter(messages.interval, "1800");
  enter(messages.eventName, "release");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText(messages.noRuns);
  expect(saved).toMatchObject({
    name: "Release check",
    mode: Mode.GOAL,
    organizationId: "org",
    runnerProfileId: "linux",
    source: "Check the upstream branch",
    constraints: "No changes",
    intervalSeconds: 1800,
    eventName: "release",
    allowDelegation: false,
  });
});

test("reuses a delivery ID when retrying a lost start response", async () => {
  const ids: string[] = [];
  mount(<Workflows />, {
    listWorkflows: () => ({
      workflows: [{ workflowId: "one", name: "Check", eventName: "release" }],
    }),
    listRuns: () => ({ runs: [] }),
    startRun: ({ requestId, eventName }) => {
      ids.push(requestId);
      expect(eventName).toBe("release");
      if (ids.length === 1)
        throw new ConnectError("response lost", Code.Unavailable);
      return { run: { runId: "resumed" } };
    },
    getRun: () => ({
      run: { runId: "resumed", status: Status.SUCCEEDED, outputJson: '"Done"' },
    }),
  });
  await screen.findByText(messages.noRuns);
  enter(messages.triggers, "event");
  fireEvent.click(screen.getByRole("button", { name: messages.start }));
  await screen.findByText(/response lost/);
  fireEvent.click(screen.getByRole("button", { name: messages.start }));
  await screen.findByText("Done");
  expect(ids[0]).toMatch(
    /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
  );
  expect(ids).toEqual([ids[0], ids[0]]);
});

test("retries only the paused instance of a repeated step, retaining its attempts and grouping siblings", async () => {
  let request: InterveneRequest | undefined;
  mount(<Timeline runId="run" organizationId="org" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.PAUSED,
        steps: [
          {
            stepId: "manager",
            kind: Kind.MANAGER,
            name: "Plan",
            status: Status.SUCCEEDED,
          },
          {
            stepId: "first",
            name: "Check",
            kind: Kind.AGENT,
            status: Status.SUCCEEDED,
            parentId: "manager",
            groupId: "batch",
            attempts: [{ attemptId: "a", sessionId: "session" }],
          },
          {
            stepId: "second",
            name: "Check",
            kind: Kind.COMMAND,
            status: Status.PAUSED,
            parentId: "manager",
            groupId: "batch",
            attempts: [
              {
                attemptId: "b",
                error: "Failed",
                startedAt: timestampFromMs(1000),
                endedAt: timestampFromMs(1500),
              },
              {
                attemptId: "c",
                deviceId: "host",
                outputJson:
                  '{"exitCode":1,"stdout":"started","stderr":"error"}',
              },
            ],
          },
        ],
      },
    }),
    intervene: (r) => {
      request = r;
      return {};
    },
  });
  await screen.findByText(/Parallel group/);
  expect(screen.getAllByText("Check")).toHaveLength(2);
  expect(screen.getByText("host")).toBeTruthy();
  expect(screen.getByText(/500 ms/)).toBeTruthy();
  expect(screen.getByText(/started/).textContent).toContain("stderr");
  expect(screen.getByText(/Open conversation/).getAttribute("href")).toBe(
    "https://sandcrew.delino.io/orgs/org/sessions/session",
  );
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  await waitFor(() =>
    expect(request).toMatchObject({
      action: Action.RETRY,
      runId: "run",
      stepId: "second",
    }),
  );
});

test("shows the entire proposed batch before approval and sends JSON only to the requested event", async () => {
  const actions: InterveneRequest[] = [];
  mount(<Timeline runId="run" organizationId="org" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "a",
            kind: Kind.APPROVAL,
            status: Status.WAITING,
            payloadJson: '{"prompt":"Proceed?","steps":[{"command":["test"]}]}',
          },
          {
            stepId: "b",
            kind: Kind.EVENT,
            status: Status.WAITING,
            payloadJson: '{"event":"build"}',
          },
        ],
      },
    }),
    intervene: (r) => {
      actions.push(r);
      return {};
    },
  });
  const payload = await screen.findByText(/Proceed/);
  expect(payload.textContent).toContain("command");
  fireEvent.click(screen.getByRole("button", { name: messages.approve }));
  await waitFor(() =>
    expect(actions[0]).toMatchObject({ action: Action.APPROVE, stepId: "a" }),
  );
  enter(messages.input, "invalid");
  const send = screen.getByRole("button", { name: messages.send });
  expect(send.hasAttribute("disabled")).toBe(true);
  enter(messages.input, '{"ok":true}');
  await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
  fireEvent.click(send);
  await waitFor(() =>
    expect(actions[1]).toMatchObject({
      action: Action.EVENT,
      stepId: "b",
      valueJson: '{"ok":true}',
    }),
  );
});

test("searching earlier memory never changes the base revision of an edit", async () => {
  let saved: SaveMemoryRequest | undefined;
  mount(<MemoryPanel workflowId="workflow" />, {
    listMemory: ({ query }) => ({
      memories: query
        ? [{ revision: 1, markdown: "Yesterday" }]
        : [{ revision: 2, markdown: "Today" }],
    }),
    saveMemory: (r) => {
      saved = r;
      return {};
    },
  });
  await screen.findByDisplayValue("Today");
  enter("Markdown", "Tomorrow");
  enter(messages.search, "Yesterday");
  fireEvent.click(screen.getByRole("button", { name: messages.search }));
  await screen.findByText("Yesterday");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() =>
    expect(saved).toMatchObject({
      workflowId: "workflow",
      markdown: "Tomorrow",
      revision: 2,
    }),
  );
});

test("an owner can supply an agent result without inventing a session or repeating the work", async () => {
  let request: InterveneRequest | undefined;
  mount(<Timeline runId="run" organizationId="new" />, {
    getRun: () => ({
      run: {
        runId: "run",
        organizationId: "pinned",
        status: Status.PAUSED,
        steps: [
          {
            stepId: "review",
            kind: Kind.AGENT,
            name: "Review",
            status: Status.PAUSED,
            attempts: [
              { attemptId: "first", sessionId: "session" },
              { attemptId: "manual", manual: true },
            ],
          },
        ],
      },
    }),
    intervene: (r) => {
      request = r;
      return {};
    },
  });
  const result = await screen.findByRole("button", { name: messages.resolve });
  expect(screen.getByText(/Open conversation/).getAttribute("href")).toContain(
    "/orgs/pinned/",
  );
  expect(screen.getByText(/Attempt 2 Manual/)).toBeTruthy();
  const textarea = screen.getByLabelText(/Result \(JSON/);
  fireEvent.change(textarea, {
    target: { value: '{"sessionId":"other","text":"reviewed"}' },
  });
  expect(result.hasAttribute("disabled")).toBe(true);
  const valueJson = '{"sessionId":"","text":"reviewed"}';
  fireEvent.change(textarea, { target: { value: valueJson } });
  fireEvent.click(result);
  await waitFor(() =>
    expect(request).toMatchObject({
      action: Action.RESOLVE,
      stepId: "review",
      valueJson,
    }),
  );
});

test("loads another page of runs and selects a historical result", async () => {
  mount(<Workflows />, {
    listWorkflows: () => ({
      workflows: [{ workflowId: "one", name: "Check" }],
    }),
    listRuns: ({ pageToken }) =>
      pageToken === "older"
        ? { runs: [{ runId: "older", status: Status.SUCCEEDED }] }
        : {
            runs: [{ runId: "latest", status: Status.SUCCEEDED }],
            nextPageToken: "older",
          },
    getRun: ({ runId }) => ({
      run: {
        runId,
        status: Status.SUCCEEDED,
        outputJson: JSON.stringify("result of " + runId),
      },
    }),
  });
  await screen.findByText("result of latest");
  fireEvent.click(screen.getByRole("button", { name: messages.more }));
  fireEvent.click(await screen.findByText("older"));
  await screen.findByText("result of older");
});

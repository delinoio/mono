// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type ServiceImpl,
} from "@connectrpc/connect";
import {
  createConnectQueryKey,
  TransportProvider,
} from "@connectrpc/connect-query";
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
  type StartRunRequest,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  onlineManager,
  QueryClient,
  QueryClientProvider,
} from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { AppShellNavProvider, AppTopBar } from "delino-ui/app-shell";
import SandFlow from "./embed.tsx";
import { Workflows } from "./Workflows.tsx";
import { MemoryPanel } from "./Memory.tsx";
import { formatJson, Runs, Timeline } from "./Runs.tsx";
import { I18nProvider, useI18n } from "./i18n.ts";
import messages from "../i18n/messages/en.json";
import registry from "../i18n/locales.json";

const originalMatchMedia = window.matchMedia;
const originalConfirm = window.confirm;
const clients = new Set<QueryClient>();
afterEach(() => {
  cleanup();
  window.matchMedia = originalMatchMedia;
  window.confirm = originalConfirm;
  for (const client of clients) client.clear();
  clients.clear();
});

function stubMatchMedia(matcher: (query: string) => boolean) {
  window.matchMedia = ((query: string) =>
    ({
      matches: matcher(query),
      media: query,
      onchange: null,
      addListener() {},
      removeListener() {},
      addEventListener() {},
      removeEventListener() {},
      dispatchEvent: () => false,
    }) as MediaQueryList) as typeof window.matchMedia;
}

function messagesFor(lang: string) {
  return lang === "en"
    ? messages
    : (JSON.parse(
        readFileSync(
          new URL(`../i18n/messages/${lang}.json`, import.meta.url),
          "utf8",
        ),
      ) as typeof messages);
}

function LanguageSwitch({ to }: { to: string }) {
  const { setLanguage } = useI18n();
  return (
    <button type="button" onClick={() => void setLanguage(to)}>
      Switch language
    </button>
  );
}

function mount(
  ui: ReactNode,
  service: Partial<ServiceImpl<typeof WorkflowService>> = {},
  locale: { lang: string; messages: typeof messages } = {
    lang: "en",
    messages,
  },
) {
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, service),
  );
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  clients.add(client);
  render(
    <I18nProvider initial={locale}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>{ui}</QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
  return client;
}

test("loads profiles for the Console organization through the supplied transport", async () => {
  mount(<SandFlow organizationId="studio" lang="en" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: ({ organizationId }) => ({
      profiles: [
        { runnerProfileId: "linux", name: "Linux for " + organizationId },
      ],
    }),
  });
  await screen.findByText("Linux for studio");
  expect(document.querySelector(".sandflow-root")).not.toBeNull();
  expect(screen.queryByLabelText("Organization")).toBeNull();
  expect(
    screen.getByRole("link", { name: /SandRun/ }).getAttribute("href"),
  ).toBe("/orgs/studio/sandrun");
});

test("shows the new-workflow editor and its profile option for an empty library without choosing New", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "qa-linux-dev" }],
    }),
  });
  await screen.findByRole("heading", { name: messages.newWorkflow });
  const select = (await screen.findByLabelText(
    messages.profile,
  )) as HTMLSelectElement;
  const options = Array.from(select.options).filter(
    (option) => option.textContent === "qa-linux-dev",
  );
  expect(options).toHaveLength(1);
});

function enter(name: string, value: string) {
  fireEvent.change(screen.getByLabelText(name), { target: { value } });
}

function makeBodyFocusable() {
  const previous = document.body.getAttribute("tabindex");
  document.body.tabIndex = -1;
  return () => {
    if (previous === null) document.body.removeAttribute("tabindex");
    else document.body.setAttribute("tabindex", previous);
  };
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
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: saved ? [saved] : [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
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
  await screen.findByText("Linux dev");
  enter("Linux runner profile", "linux");
  enter(messages.interval, "1800");
  enter(messages.eventName, "release");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText(messages.noRuns);
  expect(saved).toMatchObject({
    name: "Release check",
    mode: Mode.GOAL,
    organizationId: "studio",
    runnerProfileId: "linux",
    source: "Check the upstream branch",
    constraints: "No changes",
    intervalSeconds: 1800,
    eventName: "release",
    allowDelegation: false,
  });
});

test.each(registry.locales.map(({ lang }) => lang))(
  "saves the repeat interval as displayed in %s and without grouping",
  async (lang) => {
    const text = messagesFor(lang);
    const saved: number[] = [];
    const workflow = create(WorkflowSchema, {
      workflowId: "wf-interval",
      name: "Nightly audit",
      mode: Mode.GOAL,
      organizationId: "studio",
      source: "Check the branch",
      runnerProfileId: "linux",
      revision: 1,
      intervalSeconds: 3600,
    });
    mount(
      <Workflows organizationId="studio" />,
      {
        listWorkflows: () => ({ workflows: [workflow] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        saveWorkflow: ({ workflow: next }) => {
          if (!next) throw new Error("missing workflow");
          saved.push(next.intervalSeconds);
          return {
            workflow: create(WorkflowSchema, {
              ...next,
              workflowId: "wf-interval",
              revision: next.revision + 1,
            }),
          };
        },
      },
      { lang, messages: text },
    );
    await screen.findByRole("heading", { name: "Nightly audit" });
    fireEvent.click(screen.getByRole("button", { name: text.edit }));
    const displayed = new Intl.NumberFormat(lang).format(60_000);
    const grouped = await screen.findByLabelText(text.interval);
    fireEvent.change(grouped, { target: { value: displayed } });
    expect((grouped as HTMLInputElement).value).toBe(displayed);
    fireEvent.click(screen.getByRole("button", { name: text.save }));
    await waitFor(() => expect(saved).toEqual([60_000]));
    fireEvent.click(await screen.findByRole("button", { name: text.edit }));
    const ungrouped = await screen.findByLabelText(text.interval);
    fireEvent.change(ungrouped, { target: { value: "60000" } });
    fireEvent.click(screen.getByRole("button", { name: text.save }));
    await waitFor(() => expect(saved).toEqual([60_000, 60_000]));
  },
);

test("follows a newer workflow revision after the owner restores the saved interval in localized form", async () => {
  let head = create(WorkflowSchema, {
    workflowId: "one",
    revision: 1,
    name: "Check",
    source: "Check the branch",
    mode: Mode.GOAL,
    organizationId: "studio",
    runnerProfileId: "linux",
    intervalSeconds: 60_000,
  });
  const saves: Workflow[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      saves.push(workflow);
      head = create(WorkflowSchema, {
        ...workflow,
        revision: workflow.revision + 1,
      });
      return { workflow: head };
    },
  });
  await screen.findByRole("heading", { name: "Check" });
  fireEvent.click(screen.getByRole("button", { name: messages.edit }));
  const interval = await screen.findByLabelText(messages.interval);
  const localized = new Intl.NumberFormat("en").format(60_000);
  fireEvent.change(interval, { target: { value: localized } });
  expect((interval as HTMLInputElement).value).toBe(localized);
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(false);

  // Another client stores revision 2 while the restored interval is shown.
  head = create(WorkflowSchema, {
    ...head,
    revision: 2,
    name: "Renamed",
    intervalSeconds: 3600,
  });
  const [client] = clients;
  await act(async () => {
    await client.invalidateQueries();
  });
  await screen.findByRole("heading", { name: "Renamed" });
  expect(screen.queryByText(messages.saveConflict)).toBeNull();
  expect((interval as HTMLInputElement).value).toBe("3600");
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() =>
    expect(saves).toEqual([
      expect.objectContaining({
        name: "Renamed",
        intervalSeconds: 3600,
        revision: 2,
      }),
    ]),
  );
});

test("keeps an accepted localized interval when the language changes", async () => {
  const saved: number[] = [];
  const workflow = create(WorkflowSchema, {
    workflowId: "wf-interval",
    name: "Nightly audit",
    mode: Mode.GOAL,
    organizationId: "studio",
    source: "Check the branch",
    runnerProfileId: "linux",
    revision: 1,
    intervalSeconds: 3600,
  });
  const de = messagesFor("de");
  mount(
    <>
      <Workflows organizationId="studio" />
      <LanguageSwitch to="en" />
    </>,
    {
      listWorkflows: () => ({ workflows: [workflow] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      saveWorkflow: ({ workflow: next }) => {
        if (!next) throw new Error("missing workflow");
        saved.push(next.intervalSeconds);
        return {
          workflow: create(WorkflowSchema, {
            ...next,
            workflowId: "wf-interval",
            revision: next.revision + 1,
          }),
        };
      },
    },
    { lang: "de", messages: de },
  );
  await screen.findByRole("heading", { name: "Nightly audit" });
  fireEvent.click(screen.getByRole("button", { name: de.edit }));
  const field = await screen.findByLabelText(de.interval);
  const grouped = new Intl.NumberFormat("de").format(60_000);
  fireEvent.change(field, { target: { value: grouped } });
  expect((field as HTMLInputElement).value).toBe(grouped);

  fireEvent.click(screen.getByRole("button", { name: "Switch language" }));
  const localized = new Intl.NumberFormat("en").format(60_000);
  await waitFor(() =>
    expect(
      (screen.getByLabelText(messages.interval) as HTMLInputElement).value,
    ).toBe(localized),
  );
  const switched = screen.getByLabelText(messages.interval);
  expect(switched.getAttribute("aria-invalid")).toBeNull();
  expect(screen.queryByText(messages.intervalInvalid)).toBeNull();
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(save.disabled).toBe(false);
  fireEvent.click(save);
  await waitFor(() => expect(saved).toEqual([60_000]));
});

test("keeps an invalid interval draft when the stored interval is off", async () => {
  let head = create(WorkflowSchema, {
    workflowId: "one",
    revision: 1,
    name: "Check",
    source: "Check the branch",
    mode: Mode.GOAL,
    organizationId: "studio",
    runnerProfileId: "linux",
    intervalSeconds: 0,
  });
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: "Check" });
  fireEvent.click(screen.getByRole("button", { name: messages.edit }));
  const field = await screen.findByLabelText(messages.interval);
  fireEvent.change(field, { target: { value: "59" } });
  expect(field.getAttribute("aria-invalid")).toBe("true");
  expect(screen.getByText(messages.intervalInvalid)).toBeTruthy();

  head = create(WorkflowSchema, {
    ...head,
    revision: 2,
    name: "Renamed",
    intervalSeconds: 3600,
  });
  const [client] = clients;
  await act(async () => {
    await client.invalidateQueries();
  });
  await screen.findByRole("heading", { name: "Renamed" });
  expect(screen.getByText(messages.saveConflict)).toBeTruthy();
  expect((field as HTMLInputElement).value).toBe("59");
  expect(field.getAttribute("aria-invalid")).toBe("true");
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);
});

test.each([
  ["de", "60,000"],
  ["de", "60.00"],
  ["es", "60,000"],
  ["pt-BR", "60.00"],
  ["en", "60.000"],
  ["fr", "60,5"],
  ["en", "59"],
  ["en", "31536001"],
] as const)(
  "rejects the ambiguous or out-of-range repeat interval %j in %s",
  async (lang, typed) => {
    const text = messagesFor(lang);
    const saved: number[] = [];
    const workflow = create(WorkflowSchema, {
      workflowId: "wf-interval",
      name: "Nightly audit",
      mode: Mode.GOAL,
      organizationId: "studio",
      source: "Check the branch",
      runnerProfileId: "linux",
      revision: 1,
      intervalSeconds: 3600,
    });
    mount(
      <Workflows organizationId="studio" />,
      {
        listWorkflows: () => ({ workflows: [workflow] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        saveWorkflow: ({ workflow: next }) => {
          saved.push(next?.intervalSeconds ?? -1);
          throw new Error("invalid interval reached SaveWorkflow");
        },
      },
      { lang, messages: text },
    );
    await screen.findByRole("heading", { name: "Nightly audit" });
    fireEvent.click(screen.getByRole("button", { name: text.edit }));
    const field = await screen.findByLabelText(text.interval);
    fireEvent.change(field, { target: { value: typed } });
    expect(field.getAttribute("aria-invalid")).toBe("true");
    expect(field.getAttribute("aria-describedby")).toBeTruthy();
    expect(screen.getByText(text.intervalInvalid)).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: text.save }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    fireEvent.submit(field.closest("form")!);
    expect(saved).toEqual([]);
  },
);

test.each([true, false])(
  "keeps a goal delegation choice of %s across mode switches and never saves it for TypeScript",
  async (allowDelegation) => {
    const saved: boolean[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      saveWorkflow: ({ workflow }) => {
        saved.push(Boolean(workflow?.allowDelegation));
        throw new ConnectError("not saved", Code.Unavailable);
      },
    });
    await screen.findByText("Linux dev");
    const delegate = () =>
      screen.getByRole("checkbox", {
        name: messages.delegate,
      }) as HTMLInputElement;
    if (allowDelegation) fireEvent.click(delegate());
    enter(messages.mode, String(Mode.TYPESCRIPT));
    enter(messages.mode, String(Mode.GOAL));
    expect(delegate().checked).toBe(allowDelegation);

    enter(messages.mode, String(Mode.TYPESCRIPT));
    enter(messages.name, "Release check");
    enter(messages.profile, "linux");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await screen.findByText(/not saved/);
    expect(saved).toEqual([false]);
    enter(messages.mode, String(Mode.GOAL));
    expect(delegate().checked).toBe(allowDelegation);
  },
);

test.each([
  ["const draft = 1;", false],
  ["export default function workflow() {}", false],
  ["const x = 1;\nexport default async function workflow() {}", false],
  ["\uFEFFexport default async () => 1", false],
  ["export\uFEFFdefault async () => 1", false],
  ["export default\uFEFFasync () => 1", false],
  ["export default asyncπ()", false],
  ["export default async\u0301()", false],
  ["export default async\u0661()", false],
  ["export default async\u203F()", false],
  ["export default async\u200C()", false],
  ["export default async () => 1", true],
  ["\u0085export\u0085default\u0085async() => 1", true],
  ["export default async function workflow() {}", true],
  ["// Release check\n/* notes */\n  export default async () => {};", true],
])(
  "flags a TypeScript module %j without an async default export before saving",
  async (source, runnable) => {
    const saved: string[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      saveWorkflow: ({ workflow }) => {
        saved.push(workflow?.source ?? "");
        throw new ConnectError("not saved", Code.Unavailable);
      },
    });
    await screen.findByText("Linux dev");
    enter(messages.mode, String(Mode.TYPESCRIPT));
    enter(messages.name, "Release check");
    enter(messages.profile, "linux");
    fireEvent.change(screen.getByRole("textbox", { name: "TypeScript" }), {
      target: { value: source },
    });
    const save = screen.getByRole("button", {
      name: messages.save,
    }) as HTMLButtonElement;
    if (runnable) {
      expect(screen.queryByText(messages.entryMissing)).toBeNull();
      fireEvent.click(save);
      await screen.findByText(/not saved/);
      expect(saved).toEqual([source]);
    } else {
      const message = screen.getByText(messages.entryMissing);
      expect(
        screen
          .getByRole("textbox", { name: "TypeScript" })
          .getAttribute("aria-describedby"),
      ).toBe(message.id);
      expect(save.disabled).toBe(true);
      fireEvent.submit(save.closest("form") as HTMLFormElement);
      expect(saved).toEqual([]);
    }
  },
);

test.each(["", "   "])(
  "keeps the missing async default export explanation when the TypeScript source becomes %j",
  async (blank) => {
    const saves: string[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [savedWorkflow("one", "Check")] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      saveWorkflow: ({ workflow }) => {
        saves.push(workflow?.source ?? "");
        throw new ConnectError("not saved", Code.Unavailable);
      },
    });
    await screen.findByRole("heading", { name: "Check" });
    fireEvent.click(screen.getByRole("button", { name: messages.edit }));
    await screen.findByText("Linux dev");
    enter(messages.mode, String(Mode.TYPESCRIPT));
    const source = screen.getByRole("textbox", { name: "TypeScript" });
    fireEvent.change(source, { target: { value: "const draft = 1;" } });
    expect(screen.getByText(messages.entryMissing)).toBeTruthy();

    fireEvent.change(source, { target: { value: blank } });
    const message = screen.getByText(messages.entryMissing);
    expect(source.getAttribute("aria-invalid")).toBe("true");
    expect(source.getAttribute("aria-describedby")).toBe(message.id);
    expect(document.getElementById(message.id)?.textContent).toBe(
      messages.entryMissing,
    );
    const save = screen.getByRole("button", {
      name: messages.save,
    }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    fireEvent.submit(save.closest("form") as HTMLFormElement);
    await act(async () => {});
    expect(saves).toEqual([]);
  },
);

test("shows a first-operation-safe options example and explains parent on a later call", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
  });
  await screen.findByText("New workflow");
  enter(messages.mode, String(Mode.TYPESCRIPT));
  const source = (
    screen.getByRole("textbox", { name: "TypeScript" }) as HTMLTextAreaElement
  ).value;
  expect(source).toContain("await command('List files', ['ls', '-la'])");
  fireEvent.click(screen.getByText(messages.sdk));
  const details = screen.getByText(messages.sdk).closest("details");
  const example = details?.querySelector("pre")?.textContent ?? "";
  const lines = example.split("\n");
  expect(lines).toContain("options = { retries: 1, group: 'parallel' }");
  expect(example).toContain(
    "parent refers to the one-based ordinal of an earlier operation.",
  );
  const calls = lines.filter((line) => line.includes("await "));
  expect(calls).toHaveLength(2);
  expect(calls[0]).not.toContain("parent");
  expect(calls[1]).toContain("{ parent: 1 }");
});

test.each([
  ["whitespace", " ".repeat(100_000)],
  ["empty block comments", "/**/".repeat(10_000)],
  ["line comments", "// note\n".repeat(10_000)],
])(
  "flags a TypeScript module with long %s and no default export without freezing",
  async (_prefix, filler) => {
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
    });
    await screen.findByText("Linux dev");
    enter(messages.mode, String(Mode.TYPESCRIPT));
    fireEvent.change(screen.getByRole("textbox", { name: "TypeScript" }), {
      target: { value: `${filler}const draft = 1;` },
    });
    expect(screen.getByText(messages.entryMissing)).toBeTruthy();
  },
  5_000,
);

test.each([
  ["한", 66, true],
  ["한", 67, false],
  ["a", 200, true],
  ["a", 201, false],
])(
  "limits a workflow name of %j repeated %i times by UTF-8 bytes",
  async (character, count, fits) => {
    const names: string[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      saveWorkflow: ({ workflow }) => {
        names.push(workflow?.name ?? "");
        throw new ConnectError("not saved", Code.Unavailable);
      },
    });
    await screen.findByText("Linux dev");
    const name = character.repeat(count);
    enter(messages.name, name);
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    const input = screen.getByLabelText(messages.name);
    if (fits) {
      await screen.findByText(/not saved/);
      expect(names).toEqual([name]);
      expect(screen.queryByText(messages.nameTooLong)).toBeNull();
      expect(input.getAttribute("aria-invalid")).toBeNull();
    } else {
      const error = screen.getByText(messages.nameTooLong);
      expect(input.getAttribute("aria-invalid")).toBe("true");
      expect(input.getAttribute("aria-describedby")).toBe(error.id);
      expect((input as HTMLInputElement).value).toBe(name);
      await act(async () => {});
      expect(names).toEqual([]);
    }
  },
);

test.each([
  ["한", 66, true],
  ["한", 67, false],
  ["a", 200, true],
  ["a", 201, false],
])(
  "limits an event name of %j repeated %i times by UTF-8 bytes",
  async (character, count, fits) => {
    const events: string[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      saveWorkflow: ({ workflow }) => {
        events.push(workflow?.eventName ?? "");
        throw new ConnectError("not saved", Code.Unavailable);
      },
    });
    await screen.findByText("Linux dev");
    const eventName = character.repeat(count);
    enter(messages.name, "Release check");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    enter(messages.eventName, eventName);
    const input = screen.getByLabelText(
      messages.eventName,
    ) as HTMLTextAreaElement;
    // The field keeps what the owner typed instead of truncating it.
    expect(input.value).toBe(eventName);
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    if (fits) {
      await screen.findByText(/not saved/);
      expect(events).toEqual([eventName]);
      expect(screen.queryByText(messages.eventNameTooLong)).toBeNull();
      expect(input.getAttribute("aria-invalid")).toBeNull();
    } else {
      const error = screen.getByText(messages.eventNameTooLong);
      expect(input.getAttribute("aria-invalid")).toBe("true");
      expect(input.getAttribute("aria-describedby")).toBe(error.id);
      expect(document.activeElement).toBe(input);
      // The workflow name is valid, so only this field reports a problem.
      expect(screen.queryByText(messages.nameTooLong)).toBeNull();
      await act(async () => {});
      expect(events).toEqual([]);
    }
  },
);

test("trims surrounding spaces from an event name before saving", async () => {
  const events: string[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    saveWorkflow: ({ workflow }) => {
      events.push(workflow?.eventName ?? "");
      throw new ConnectError("not saved", Code.Unavailable);
    },
  });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  enter(messages.eventName, "  release  ");

  const input = screen.getByLabelText(
    messages.eventName,
  ) as HTMLTextAreaElement;
  expect(input.value).toBe("  release  ");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));

  await screen.findByText(/not saved/);
  expect(events).toEqual(["release"]);
  expect(input.value).toBe("  release  ");
});

test("preserves an embedded line break when editing a saved event name", async () => {
  const eventNames: string[] = [];
  const saved = {
    ...savedWorkflow("one", "Before after"),
    eventName: "before\nafter",
  };
  let reject = true;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [saved] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      eventNames.push(workflow.eventName);
      if (reject) {
        reject = false;
        throw new ConnectError("invalid workflow text", Code.InvalidArgument);
      }
      return {
        workflow: create(WorkflowSchema, {
          ...workflow,
          revision: workflow.revision + 1,
        }),
      };
    },
  });
  await screen.findByRole("heading", { name: "Before after" });
  tab(messages.edit);
  const eventName = screen.getByLabelText(
    messages.eventName,
  ) as HTMLTextAreaElement;
  expect(eventName.value).toBe("before\nafter");

  enter(messages.interval, "120");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await screen.findByText(/invalid workflow text/);
  expect(eventNames).toEqual(["before\nafter"]);

  fireEvent.change(eventName, { target: { value: `${eventName.value}x` } });
  expect(eventName.value).toBe("before\nafterx");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() =>
    expect(eventNames).toEqual(["before\nafter", "before\nafterx"]),
  );
});

test.each([
  ["a", 131_072, true],
  ["a", 131_073, false],
  ["é", 65_536, true],
  ["é", 65_537, false],
])(
  "limits a workflow source of %j repeated %i times by UTF-8 bytes",
  async (character, count, fits) => {
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      saveWorkflow: () => {
        throw new Error("oversized source reached SaveWorkflow");
      },
    });
    await screen.findByText("Linux dev");
    const source = character.repeat(count);
    enter(messages.name, "Release check");
    enter(messages.goal, source);
    enter(messages.profile, "linux");

    const input = screen.getByLabelText(messages.goal);
    const save = screen.getByRole("button", { name: messages.save });
    if (fits) {
      expect(screen.queryByText(messages.sourceTooLong)).toBeNull();
      expect(input.getAttribute("aria-invalid")).toBeNull();
      expect((save as HTMLButtonElement).disabled).toBe(false);
    } else {
      const error = screen.getByText(messages.sourceTooLong);
      expect(input.getAttribute("aria-invalid")).toBe("true");
      expect(input.getAttribute("aria-describedby")).toBe(error.id);
      expect((input as HTMLTextAreaElement).value).toBe(source);
      expect((save as HTMLButtonElement).disabled).toBe(true);
    }
  },
);

test.each([
  ["a", 16_384, true],
  ["a", 16_385, false],
  ["한", 5_461, true],
  ["한", 5_462, false],
])(
  "limits workflow constraints of %j repeated %i times by UTF-8 bytes",
  async (character, count, fits) => {
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      saveWorkflow: () => {
        throw new Error("oversized constraints reached SaveWorkflow");
      },
    });
    await screen.findByText("Linux dev");
    const constraints = character.repeat(count);
    enter(messages.name, "Release check");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    enter(messages.constraints, constraints);

    const input = screen.getByLabelText(messages.constraints);
    const save = screen.getByRole("button", { name: messages.save });
    if (fits) {
      expect(screen.queryByText(messages.constraintsTooLong)).toBeNull();
      expect(input.getAttribute("aria-invalid")).toBeNull();
      expect((save as HTMLButtonElement).disabled).toBe(false);
    } else {
      const error = screen.getByText(messages.constraintsTooLong);
      expect(input.getAttribute("aria-invalid")).toBe("true");
      expect(input.getAttribute("aria-describedby")).toBe(error.id);
      expect((input as HTMLTextAreaElement).value).toBe(constraints);
      expect((save as HTMLButtonElement).disabled).toBe(true);
    }
  },
);

test("clears a rejected server error when the event name changes", async () => {
  let saves = 0;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      saves += 1;
      if (!workflow) throw new Error("missing workflow");
      if (workflow.eventName) {
        throw new ConnectError("invalid workflow text", Code.InvalidArgument);
      }
      return {
        workflow: create(WorkflowSchema, {
          ...workflow,
          workflowId: "workflow",
          revision: 1,
        }),
      };
    },
  });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  enter(messages.eventName, "release\u0085");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await screen.findByText(/invalid workflow text/);

  enter(messages.eventName, "");
  expect(screen.queryByText(/invalid workflow text/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() => expect(saves).toBe(2));
  await screen.findByText(messages.noRuns);
});

test("moves focus to the error after a rejected event name save", async () => {
  let finish: (() => void) | undefined;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    saveWorkflow: async () => {
      await new Promise<void>((resolve) => {
        finish = resolve;
      });
      throw new ConnectError("not saved", Code.InvalidArgument);
    },
  });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  enter(messages.eventName, "release ");

  const save = screen.getByRole("button", { name: messages.save });
  save.focus();
  fireEvent.click(save);
  await waitFor(() => expect(finish).toBeDefined());
  await waitFor(() => expect((save as HTMLButtonElement).disabled).toBe(true));
  const previousBodyTabIndex = document.body.getAttribute("tabindex");
  document.body.tabIndex = -1;
  try {
    // Model the browser leaving disabled Save and dropping focus to the body.
    document.body.focus();
    expect(document.activeElement).toBe(document.body);

    await act(async () => finish?.());

    const error = await screen.findByRole("alert");
    expect(error.textContent).toContain("not saved");
    const errorArea = error.closest("div[tabindex='-1']");
    expect(errorArea).not.toBeNull();
    expect(document.activeElement).toBe(errorArea);
  } finally {
    if (previousBodyTabIndex === null)
      document.body.removeAttribute("tabindex");
    else document.body.setAttribute("tabindex", previousBodyTabIndex);
  }
});

test.each(["wide", "compact"])(
  "moves keyboard focus to the active Runs tab after a save hides the editor on %s",
  async (viewport) => {
    if (viewport === "compact")
      stubMatchMedia((query) => query === "(max-width: 900px)");
    let head = savedWorkflow("one", "Task");
    let reject = true;
    const saves: number[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [head] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({
        runs: [{ runId: "run-one", status: Status.SUCCEEDED }],
      }),
      getRun: () => ({
        run: { runId: "run-one", status: Status.SUCCEEDED },
      }),
      saveWorkflow: ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        saves.push(workflow.revision);
        if (reject) {
          reject = false;
          throw new ConnectError("invalid workflow text", Code.InvalidArgument);
        }
        head = create(WorkflowSchema, {
          ...workflow,
          revision: workflow.revision + 1,
        });
        return { workflow: head };
      },
    });
    await screen.findByRole("heading", { name: "Task" });
    tab(messages.edit);
    enter(messages.name, "Release check");
    const submit = () => {
      const save = screen.getByRole("button", {
        name: messages.save,
      }) as HTMLButtonElement;
      save.focus();
      expect(document.activeElement).toBe(save);
      fireEvent.keyDown(save, { key: "Enter" });
      fireEvent.click(save);
    };
    const pressTab = async () => {
      const elements = Array.from(
        document.querySelectorAll<HTMLElement>(
          [
            "a[href]",
            "button",
            "input:not([type='hidden'])",
            "select",
            "textarea",
            "summary",
            "[tabindex]",
          ].join(","),
        ),
      ).filter(
        (element) =>
          element.tabIndex >= 0 &&
          !element.hasAttribute("disabled") &&
          !element.closest("[hidden], [inert], [aria-hidden='true']"),
      );
      const active = document.activeElement;
      const next =
        elements.find(
          (element) =>
            !active ||
            active === document.body ||
            Boolean(
              active.compareDocumentPosition(element) &
              Node.DOCUMENT_POSITION_FOLLOWING,
            ),
        ) ?? document.body;
      await act(async () => next.focus());
      return next;
    };

    // A rejected save keeps the editor visible and focuses its error.
    submit();
    const error = await screen.findByRole("alert");
    expect(error.textContent).toContain("invalid workflow text");
    const errorArea = error.closest("div[tabindex='-1']");
    expect(errorArea).not.toBeNull();
    expect(document.activeElement).toBe(errorArea);
    const rejectedNext = await pressTab();
    expect(rejectedNext.closest("form")).not.toBeNull();
    expect(rejectedNext.closest("[hidden]")).toBeNull();

    // A successful save hides the editor and focuses the active Runs tab.
    submit();
    await screen.findByRole("heading", { name: "Release check" });
    const runsTab = screen.getByRole("button", { name: messages.runs });
    await waitFor(() => expect(document.activeElement).toBe(runsTab));
    expect(runsTab.getAttribute("aria-pressed")).toBe("true");
    expect(runsTab.closest("[hidden]")).toBeNull();
    expect(saves).toEqual([1, 1]);

    // Tab continues in the visible workspace instead of the page body.
    const next = await pressTab();
    expect(next).not.toBe(document.body);
    expect(document.activeElement).not.toBe(document.body);
    expect(next.closest("[hidden]")).toBeNull();
    expect(next.closest(".main")).not.toBeNull();
  },
);

test.each(["wide", "compact"])(
  "brings the saved workflow heading and run controls into view after Save leaves a long editor on %s",
  async (viewport) => {
    if (viewport === "compact")
      stubMatchMedia((query) => query === "(max-width: 900px)");
    let head = create(WorkflowSchema, {
      ...savedWorkflow("one", "Nightly audit"),
      mode: Mode.TYPESCRIPT,
      source: "export default async function workflow() { return 'ok' }",
    });
    const longText = "x".repeat(20_000);
    const run = {
      runId: "run-long",
      status: Status.SUCCEEDED,
      steps: [
        {
          stepId: "step-long",
          kind: Kind.AGENT,
          name: "Long result",
          status: Status.SUCCEEDED,
          resultJson: JSON.stringify({
            sessionId: "session-long",
            text: longText,
          }),
        },
      ],
    };
    const scrolled: {
      target: Element;
      options?: ScrollIntoViewOptions;
    }[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (
      options?: ScrollIntoViewOptions,
    ) {
      scrolled.push({ target: this, options });
    };
    try {
      mount(<Workflows organizationId="studio" />, {
        listWorkflows: () => ({ workflows: [head] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [{ runId: run.runId, status: run.status }] }),
        getRun: () => ({ run }),
        saveWorkflow: ({ workflow }) => {
          if (!workflow) throw new Error("missing workflow");
          head = create(WorkflowSchema, {
            ...workflow,
            workflowId: "one",
            revision: workflow.revision + 1,
          });
          return { workflow: head };
        },
      });
      await screen.findByRole("heading", { name: "Nightly audit" });
      await screen.findByRole("heading", { name: messages.timeline });
      tab(messages.edit);
      await screen.findByText("Linux dev");
      enter(messages.name, "Renamed audit");
      fireEvent.click(screen.getByText(messages.sdk));
      scrolled.length = 0;
      fireEvent.click(screen.getByRole("button", { name: messages.save }));
      const heading = await screen.findByRole("heading", {
        name: "Renamed audit",
      });
      await waitFor(() =>
        expect(scrolled).toContainEqual({
          target: heading,
          options: { block: "nearest" },
        }),
      );
      expect(
        screen.getByRole("button", { name: messages.runs, pressed: true }),
      ).toBeTruthy();
      expect(screen.getByRole("button", { name: messages.start })).toBeTruthy();
      expect(
        screen.getByRole("heading", { name: messages.timeline }),
      ).toBeTruthy();
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  },
);

test("requires a listed profile when the saved profile is no longer available", async () => {
  const saved: string[] = [];
  const workflow = create(WorkflowSchema, {
    ...savedWorkflow("one", "Check"),
    runnerProfileId: "removed",
  });
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [workflow] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow: next }) => {
      saved.push(next?.runnerProfileId ?? "");
      return {
        workflow: create(WorkflowSchema, {
          ...workflow,
          runnerProfileId: next?.runnerProfileId ?? "",
          revision: 2,
        }),
      };
    },
  });
  await screen.findByRole("heading", { name: "Check" });
  fireEvent.click(screen.getByRole("button", { name: messages.edit }));
  const select = (await screen.findByLabelText(
    messages.profile,
  )) as HTMLSelectElement;
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  const message = await screen.findByText(messages.profileUnavailable);
  // The removed ID is not offered as a valid selection.
  expect(select.value).toBe("");
  expect(
    Array.from(select.options).some((option) => option.value === "removed"),
  ).toBe(false);
  expect(select.getAttribute("aria-invalid")).toBe("true");
  expect(select.getAttribute("aria-describedby")).toBe(message.id);
  expect(save.disabled).toBe(true);
  expect(save.getAttribute("aria-describedby")).toBe(message.id);
  fireEvent.submit(save.closest("form") as HTMLFormElement);
  await act(async () => {});
  expect(saved).toEqual([]);

  enter(messages.profile, "linux");
  expect(screen.queryByText(messages.profileUnavailable)).toBeNull();
  expect(save.disabled).toBe(false);
  fireEvent.click(save);
  await waitFor(() => expect(saved).toEqual(["linux"]));
});

test("explains how to create a runner profile when none are listed", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({ profiles: [] }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: messages.newWorkflow });
  const select = (await screen.findByLabelText(
    messages.profile,
  )) as HTMLSelectElement;
  const message = await screen.findByText(messages.profileEmpty);
  expect(message.textContent).toContain("SandRun");
  expect(select.value).toBe("");
  expect(select.options.length).toBe(1);
  expect(select.options[0].textContent).toBe(messages.profileEmptyOption);
  expect(select.getAttribute("aria-describedby")).toBe(message.id);
  expect(screen.queryByText(messages.profileRequired)).toBeNull();
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(save.disabled).toBe(true);
  expect(save.getAttribute("aria-describedby")).toBe(message.id);
});

test.each(["more pages", "failed read"])(
  "keeps the saved profile ID while its absence is unproven (%s)",
  async (reason) => {
    const workflow = create(WorkflowSchema, {
      ...savedWorkflow("one", "Check"),
      runnerProfileId: "later-page",
    });
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [workflow] }),
      listRunnerProfiles: () => {
        if (reason === "failed read")
          throw new ConnectError("profiles offline", Code.Unavailable);
        return {
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
          nextPageToken: "next",
        };
      },
      listRuns: () => ({ runs: [] }),
    });
    await screen.findByRole("heading", { name: "Check" });
    fireEvent.click(screen.getByRole("button", { name: messages.edit }));
    await screen.findByText(
      reason === "failed read" ? /profiles offline/ : "Linux dev",
    );
    const select = screen.getByLabelText(messages.profile) as HTMLSelectElement;
    expect(select.value).toBe("later-page");
    expect(screen.queryByText(messages.profileUnavailable)).toBeNull();
    if (reason === "failed read")
      expect(screen.queryByText(messages.profileEmpty)).toBeNull();
    expect(
      (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
        .disabled,
    ).toBe(false);
  },
);

test("retries the failed runner profile page and shows its entries", async () => {
  let failOlder = true;
  const requests: string[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: ({ pageToken }) => {
      requests.push(pageToken);
      if (pageToken === "older") {
        if (failOlder)
          throw new ConnectError("profiles older offline", Code.Internal);
        return { profiles: [{ runnerProfileId: "gpu", name: "GPU dev" }] };
      }
      return {
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        nextPageToken: "older",
      };
    },
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByText("Linux dev");
  fireEvent.click(screen.getByRole("button", { name: messages.more }));
  expect((await screen.findByRole("alert")).textContent).toContain(
    "profiles older offline",
  );
  expect(screen.queryByText("GPU dev")).toBeNull();
  failOlder = false;
  requests.length = 0;
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  await waitFor(() => expect(requests).toEqual(["older"]));
  await screen.findByText("GPU dev");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("button", { name: messages.more })).toBeNull();
});

test("brings a blank name or a failed save into view", async () => {
  const revealed: Element[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function () {
    revealed.push(this);
  };
  let saves = 0;
  try {
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      saveWorkflow: () => {
        saves += 1;
        throw new ConnectError("not saved", Code.InvalidArgument);
      },
    });
    await screen.findByText("Linux dev");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    const input = screen.getByLabelText(messages.name) as HTMLInputElement;
    const submit = () =>
      fireEvent.click(screen.getByRole("button", { name: messages.save }));

    enter(messages.name, "    ");
    expect(screen.queryByText(messages.nameRequired)).toBeNull();
    submit();
    const error = await screen.findByText(messages.nameRequired);
    expect(input.getAttribute("aria-describedby")).toBe(error.id);
    expect(document.activeElement).toBe(input);
    expect(revealed).toHaveLength(1);
    expect(revealed[0].contains(input)).toBe(true);
    expect(revealed[0].contains(error)).toBe(true);
    expect(saves).toBe(0);

    // A second attempt shows the field again after the user leaves it.
    input.blur();
    submit();
    await waitFor(() => expect(revealed).toHaveLength(2));
    expect(document.activeElement).toBe(input);

    enter(messages.name, "Release check");
    expect(screen.queryByText(messages.nameRequired)).toBeNull();
    for (const attempt of [1, 2]) {
      submit();
      await waitFor(() => expect(revealed).toHaveLength(2 + attempt));
      const alert = screen.getByRole("alert");
      expect(alert.textContent).toContain("not saved");
      expect(revealed.at(-1)?.contains(alert)).toBe(true);
      expect(document.activeElement).toBe(revealed.at(-1));
    }
    expect(saves).toBe(2);
  } finally {
    Element.prototype.scrollIntoView = original;
  }
});

test("rejects a name of only U+0085 NEXT LINE and accepts a normal name", async () => {
  let saves = 0;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    saveWorkflow: ({ workflow }) => {
      saves += 1;
      if (!workflow) throw new Error("missing workflow");
      return {
        workflow: create(WorkflowSchema, {
          ...workflow,
          workflowId: "workflow",
          revision: 1,
        }),
      };
    },
  });
  await screen.findByText("Linux dev");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  const input = screen.getByLabelText(messages.name) as HTMLInputElement;

  enter(messages.name, "\u0085");
  expect(screen.queryByText(messages.nameRequired)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: messages.save }));

  const error = await screen.findByText(messages.nameRequired);
  expect(input.getAttribute("aria-invalid")).toBe("true");
  expect(input.getAttribute("aria-describedby")).toBe(error.id);
  expect(document.activeElement).toBe(input);
  expect(saves).toBe(0);

  enter(messages.name, "Release check");
  expect(screen.queryByText(messages.nameRequired)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() => expect(saves).toBe(1));
});

test.each(["ko", "es", "fr"])(
  "reports an empty workflow name in the selected Console language in %s",
  async (lang) => {
    const text = messagesFor(lang);
    let saves = 0;
    const workflow = create(WorkflowSchema, {
      workflowId: "wf-name",
      name: "Nightly audit",
      mode: Mode.GOAL,
      organizationId: "studio",
      source: "Check the branch",
      runnerProfileId: "linux",
      revision: 1,
    });
    mount(
      <Workflows organizationId="studio" />,
      {
        listWorkflows: () => ({ workflows: [workflow] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        saveWorkflow: () => {
          saves += 1;
          throw new Error("empty workflow name reached SaveWorkflow");
        },
      },
      { lang, messages: text },
    );
    await screen.findByRole("heading", { name: "Nightly audit" });
    fireEvent.click(screen.getByRole("button", { name: text.edit }));
    const input = (await screen.findByLabelText(text.name)) as HTMLInputElement;
    const submit = () =>
      fireEvent.click(screen.getByRole("button", { name: text.save }));

    fireEvent.change(input, { target: { value: "" } });
    // A native required attribute would stop the submission in the browser
    // language before the localized form validation could report the field.
    expect(input.required).toBe(false);
    expect(input.checkValidity()).toBe(true);
    submit();
    const emptyError = await screen.findByText(text.nameRequired);
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(input.getAttribute("aria-describedby")).toBe(emptyError.id);
    expect(document.activeElement).toBe(input);
    expect(saves).toBe(0);

    fireEvent.change(input, { target: { value: "   " } });
    submit();
    await waitFor(() => expect(document.activeElement).toBe(input));
    expect(screen.getAllByText(text.nameRequired)).toEqual([emptyError]);
    expect(input.getAttribute("aria-describedby")).toBe(emptyError.id);
    expect(saves).toBe(0);
  },
);

test("rejects a goal that contains only whitespace and focuses the goal field", async () => {
  let saves = 0;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    saveWorkflow: () => {
      saves += 1;
      throw new Error("whitespace-only goal reached SaveWorkflow");
    },
  });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "    ");
  enter(messages.profile, "linux");

  const input = screen.getByLabelText(messages.goal) as HTMLTextAreaElement;
  fireEvent.click(screen.getByRole("button", { name: messages.save }));

  const error = await screen.findByText(messages.sourceRequired);
  expect(input.getAttribute("aria-invalid")).toBe("true");
  expect(input.getAttribute("aria-describedby")).toBe(error.id);
  expect(document.activeElement).toBe(input);
  expect(saves).toBe(0);
});

test("reopens the editor on the current revision after a save conflict", async () => {
  let head = create(WorkflowSchema, {
    workflowId: "one",
    revision: 1,
    name: "Check",
    source: "Check the branch",
    mode: Mode.GOAL,
    runnerProfileId: "linux",
  });
  const revisions: number[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      revisions.push(workflow.revision);
      if (workflow.revision !== head.revision)
        throw new ConnectError("workflow changed", Code.Aborted);
      head = create(WorkflowSchema, {
        ...workflow,
        revision: workflow.revision + 1,
      });
      return { workflow: head };
    },
  });
  const tab = (name: string) =>
    fireEvent.click(screen.getByRole("button", { name }));
  await screen.findByRole("heading", { name: "Check" });
  tab(messages.edit);
  head = create(WorkflowSchema, { ...head, revision: 2, name: "Renamed" });
  enter(messages.goal, "Stale change");
  tab(messages.save);
  await screen.findByText(/\[aborted\] workflow changed/);
  // The rejected draft stays for copying, and the editor names its loss.
  expect(screen.getByText(messages.saveConflict)).toBeTruthy();
  expect(
    (screen.getByLabelText(messages.goal) as HTMLTextAreaElement).value,
  ).toBe("Stale change");
  tab(messages.runs);
  tab(messages.edit);
  expect((screen.getByLabelText(messages.name) as HTMLInputElement).value).toBe(
    "Renamed",
  );
  enter(messages.goal, "Fresh change");
  tab(messages.save);
  await waitFor(() => expect(revisions).toEqual([1, 2]));
  await waitFor(() => expect(head.source).toBe("Fresh change"));
});

test("keeps the submitted workflow for copying when an unchanged save conflicts", async () => {
  let head = create(WorkflowSchema, {
    workflowId: "one",
    revision: 1,
    name: "First",
    source: "First goal",
    eventName: "old",
    mode: Mode.GOAL,
    organizationId: "studio",
    runnerProfileId: "linux",
  });
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      if (workflow.revision === 1) {
        head = create(WorkflowSchema, {
          ...workflow,
          revision: 2,
          name: "Second",
          source: "Next goal",
          eventName: "new",
        });
        throw new ConnectError("workflow changed", Code.Aborted);
      }
      head = create(WorkflowSchema, {
        ...workflow,
        revision: workflow.revision + 1,
      });
      return { workflow: head };
    },
  });
  await screen.findByRole("heading", { name: "First" });
  tab(messages.edit);
  tab(messages.save);
  await screen.findByText(messages.saveConflict);
  // The rejected submission stays for copying until the owner leaves Edit.
  expect(field(messages.name)).toBe("First");
  expect(field(messages.goal)).toBe("First goal");
  expect(field(messages.eventName)).toBe("old");
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);

  tab(messages.runs);
  await screen.findByRole("heading", { name: "Second" });
  tab(messages.edit);
  expect(screen.queryByText(messages.saveConflict)).toBeNull();
  expect(field(messages.name)).toBe("Second");
  expect(field(messages.goal)).toBe("Next goal");
  expect(field(messages.eventName)).toBe("new");
});

test("shows a save conflict while the runner profile refresh is still pending", async () => {
  const tab = (name: string) =>
    fireEvent.click(screen.getByRole("button", { name }));
  let head = savedWorkflow("one", "Author A");
  let holdProfiles = false;
  let profileReads = 0;
  let releaseProfiles = () => {};
  const profileResponse = new Promise<void>((resolve) => {
    releaseProfiles = resolve;
  });
  const client = mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: async () => {
      profileReads += 1;
      if (holdProfiles) await profileResponse;
      return { profiles: [{ runnerProfileId: "linux", name: "Linux dev" }] };
    },
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      head = create(WorkflowSchema, {
        ...head,
        revision: 2,
        name: "Author B",
        source: "Newer goal",
      });
      holdProfiles = true;
      throw new ConnectError("workflow changed", Code.Aborted);
    },
  });
  await screen.findByRole("heading", { name: "Author A" });
  tab(messages.edit);
  await screen.findByText("Linux dev");
  enter(messages.goal, "Stale draft");
  tab(messages.save);
  await screen.findByRole("heading", { name: "Author B" });
  await waitFor(() => expect(profileReads).toBe(2));

  // The conflict appears as soon as the rejection arrives, while the profile
  // refresh is still pending.
  expect(screen.getByText(/\[aborted\] workflow changed/)).toBeTruthy();
  expect(screen.getByText(messages.saveConflict)).toBeTruthy();
  expect(field(messages.goal)).toBe("Stale draft");
  expect(
    (screen.getByLabelText(messages.goal) as HTMLTextAreaElement).disabled,
  ).toBe(false);
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);

  await act(async () => releaseProfiles());
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(screen.getByText(messages.saveConflict)).toBeTruthy();
  expect(field(messages.goal)).toBe("Stale draft");
  expect(
    (screen.getByLabelText(messages.goal) as HTMLTextAreaElement).disabled,
  ).toBe(false);
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);
});

test("finishes a successful save without waiting for the workflow list refresh", async () => {
  const tab = (name: string) =>
    fireEvent.click(screen.getByRole("button", { name }));
  let head = savedWorkflow("one", "Before");
  let holdWorkflows = false;
  let listReads = 0;
  let releaseList = () => {};
  const listResponse = new Promise<void>((resolve) => {
    releaseList = resolve;
  });
  const client = mount(<Workflows organizationId="studio" />, {
    listWorkflows: async () => {
      listReads += 1;
      if (holdWorkflows) await listResponse;
      return { workflows: [head] };
    },
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      head = create(WorkflowSchema, { ...workflow, revision: 2 });
      holdWorkflows = true;
      return { workflow: head };
    },
  });
  await screen.findByRole("heading", { name: "Before" });
  tab(messages.edit);
  await screen.findByText("Linux dev");
  enter(messages.name, "After");
  tab(messages.save);
  // The saved workflow opens while the history refresh is still pending.
  await screen.findByRole("heading", { name: "After" });
  expect(
    screen
      .getByRole("button", { name: messages.runs })
      .getAttribute("aria-pressed"),
  ).toBe("true");
  await screen.findByText(messages.noRuns);
  await waitFor(() => expect(listReads).toBeGreaterThanOrEqual(2));
  await act(async () => releaseList());
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(screen.getByRole("heading", { name: "After" })).toBeTruthy();
  expect(
    screen
      .getByRole("button", { name: messages.runs })
      .getAttribute("aria-pressed"),
  ).toBe("true");
});

test("keeps the latest loaded revision when the open workflow moves off the first page", async () => {
  const workflows = Array.from({ length: 20 }, (_, index) =>
    savedWorkflow(`w${20 - index}`, `Workflow ${20 - index}`),
  );
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: ({ pageToken }) => ({
      workflows: pageToken ? workflows.slice(20) : workflows.slice(0, 20),
      nextPageToken: !pageToken && workflows.length > 20 ? "older" : "",
    }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    listMemory: () => ({ memories: [] }),
  });
  await screen.findByRole("heading", { name: "Workflow 20" });
  fireEvent.click(screen.getByRole("button", { name: /Workflow 1\b/ }));
  tab(messages.edit);

  workflows[19] = create(WorkflowSchema, {
    ...workflows[19],
    revision: 2,
    name: "Revision two",
    source: "Updated goal",
  });
  fireEvent(window, new Event("visibilitychange"));
  await screen.findByDisplayValue("Updated goal");
  enter(messages.goal, "Unsaved draft");

  workflows[19] = create(WorkflowSchema, {
    ...workflows[19],
    revision: 3,
    name: "Revision three",
    source: "Latest goal",
  });
  fireEvent(window, new Event("visibilitychange"));
  await screen.findByRole("heading", { name: "Revision three" });
  expect(screen.getByText(messages.saveConflict)).toBeTruthy();

  workflows.unshift(savedWorkflow("new", "New workflow"));
  fireEvent(window, new Event("visibilitychange"));
  await screen.findByRole("button", { name: /New workflow/ });
  expect(
    screen.queryByRole("heading", { name: "Revision three" }),
  ).toBeTruthy();
  expect(screen.getByDisplayValue("Unsaved draft")).toBeTruthy();
  tab(messages.memory);
  tab(messages.edit);
  expect(screen.queryByText(messages.saveConflict)).toBeNull();
  expect(screen.getByDisplayValue("Latest goal")).toBeTruthy();
});

test("loads a conflicted workflow revision from the next page after a new workflow moves it there", async () => {
  let stored = Array.from({ length: 20 }, (_, index) =>
    savedWorkflow(`w${index + 1}`, `Workflow ${index + 1}`),
  );
  let target = stored[19];
  let conflicted = false;
  const pageTokens: string[] = [];
  const revisions: number[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: ({ pageToken }) => {
      pageTokens.push(pageToken);
      const start = pageToken === "" ? 0 : 20;
      return {
        workflows: stored.slice(start, start + 20),
        nextPageToken: pageToken === "" && stored.length > 20 ? "older" : "",
      };
    },
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      revisions.push(workflow.revision);
      if (!conflicted) {
        conflicted = true;
        target = create(WorkflowSchema, {
          ...target,
          revision: 2,
          name: "Workflow 20 renamed",
          source: "Updated goal",
        });
        stored = [
          savedWorkflow("newer", "Newer workflow"),
          ...stored.slice(0, 19),
          target,
        ];
        throw new ConnectError("workflow changed", Code.Aborted);
      }
      target = create(WorkflowSchema, {
        ...workflow,
        revision: workflow.revision + 1,
      });
      stored = [...stored.slice(0, 20), target];
      return { workflow: target };
    },
  });
  await screen.findByRole("heading", { name: "Workflow 1" });
  fireEvent.click(screen.getByRole("button", { name: /Workflow 20/ }));
  await screen.findByRole("heading", { name: "Workflow 20" });
  tab(messages.edit);
  enter(messages.goal, "Stale change");
  tab(messages.save);
  await screen.findByText(messages.saveConflict);
  expect(
    (screen.getByLabelText(messages.goal) as HTMLTextAreaElement).value,
  ).toBe("Stale change");
  // Leaving Edit discards the rejected draft and opens the refreshed revision
  // that the newer workflow moved to the second page.
  tab(messages.runs);
  tab(messages.edit);
  expect((screen.getByLabelText(messages.name) as HTMLInputElement).value).toBe(
    "Workflow 20 renamed",
  );
  expect(pageTokens).toEqual(["", "", "older"]);
  enter(messages.goal, "Fresh change");
  tab(messages.save);
  await waitFor(() => expect(revisions).toEqual([1, 2]));
  await waitFor(() => expect(target.source).toBe("Fresh change"));
});

test.each([
  ["failed", false],
  ["successful", true],
])(
  "keeps the confirmed workflow revision when reopening its row after a %s list refresh",
  async (_label, refreshed) => {
    let head = create(WorkflowSchema, {
      workflowId: "one",
      revision: 1,
      name: "Task 1",
      source: "Check the branch",
      mode: Mode.GOAL,
      organizationId: "studio",
      runnerProfileId: "linux",
    });
    let offline = false;
    let listReads = 0;
    const saves: number[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => {
        listReads += 1;
        if (offline)
          throw new ConnectError("list unavailable", Code.Unavailable);
        return { workflows: [head] };
      },
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      saveWorkflow: ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        saves.push(workflow.revision);
        head = create(WorkflowSchema, {
          ...workflow,
          revision: workflow.revision + 1,
        });
        offline = !refreshed;
        return { workflow: head };
      },
    });
    await screen.findByRole("heading", { name: "Task 1" });
    tab(messages.edit);
    enter(messages.name, "Edited");
    tab(messages.save);
    await screen.findByRole("heading", { name: "Edited" });
    await waitFor(() => expect(listReads).toBeGreaterThanOrEqual(2));
    if (!refreshed) await screen.findByText(/list unavailable/);

    fireEvent.click(screen.getByTitle("one"));
    await screen.findByRole("heading", { name: "Edited" });
    tab(messages.edit);
    expect(
      (screen.getByLabelText(messages.name) as HTMLInputElement).value,
    ).toBe("Edited");
    enter(messages.name, "Edited again");
    tab(messages.save);
    await waitFor(() => expect(saves).toEqual([1, 2]));
    expect(head.name).toBe("Edited again");
    expect(head.revision).toBe(3);
  },
);

test.each([
  ["wide", false],
  ["compact", true],
])(
  "keeps conflict recovery in Edit after a failed refresh (%s)",
  async (_label, compact) => {
    if (compact) stubMatchMedia((query) => query === "(max-width: 900px)");
    let head = create(WorkflowSchema, {
      workflowId: "one",
      revision: 1,
      name: "First",
      source: "First goal",
      mode: Mode.GOAL,
      organizationId: "studio",
      runnerProfileId: "linux",
    });
    let offline = false;
    const saves: number[] = [];
    mount(
      <AppShellNavProvider>
        <AppTopBar />
        <Workflows organizationId="studio" />
      </AppShellNavProvider>,
      {
        listWorkflows: () => {
          if (offline)
            throw new ConnectError("list unavailable", Code.Unavailable);
          return { workflows: [head] };
        },
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        saveWorkflow: ({ workflow }) => {
          if (!workflow) throw new Error("missing workflow");
          saves.push(workflow.revision);
          if (workflow.revision === 1) {
            head = create(WorkflowSchema, {
              ...head,
              revision: 2,
              name: "Author B",
              source: "Updated goal",
            });
            offline = true;
            throw new ConnectError("workflow changed", Code.Aborted);
          }
          head = create(WorkflowSchema, {
            ...workflow,
            revision: workflow.revision + 1,
          });
          return { workflow: head };
        },
      },
    );
    await screen.findByRole("heading", { name: "First" });
    fireEvent.click(screen.getByRole("button", { name: messages.edit }));
    enter(messages.goal, "Stale change");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await screen.findByText(messages.saveConflict);
    await screen.findByText(messages.workflowConflictNotRefreshed);
    expect(
      (
        screen.getByRole("button", {
          name: messages.save,
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);

    // Follow the conflict instructions to leave Edit for Runs and then return.
    fireEvent.click(screen.getByRole("button", { name: messages.runs }));
    await screen.findByText(messages.noRuns);
    fireEvent.click(screen.getByRole("button", { name: messages.edit }));
    expect(
      screen.getByText(messages.workflowConflictNotRefreshed),
    ).toBeTruthy();
    const save = screen.getByRole("button", {
      name: messages.save,
    }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    expect(
      screen.getAllByRole("button", { name: messages.retry }),
    ).toHaveLength(1);
    fireEvent.submit(save.closest("form") as HTMLFormElement);
    await act(async () => {});
    expect(saves).toEqual([1]);

    offline = false;
    fireEvent.click(screen.getByRole("button", { name: messages.retry }));
    await screen.findByDisplayValue("Updated goal");
    expect(
      screen.queryByText(messages.workflowConflictNotRefreshed),
    ).toBeNull();
    expect(
      (screen.getByLabelText(messages.name) as HTMLInputElement).value,
    ).toBe("Author B");
    const recovered = screen.getByRole("button", {
      name: messages.save,
    }) as HTMLButtonElement;
    expect(recovered.disabled).toBe(false);
    fireEvent.click(recovered);
    await waitFor(() => expect(saves).toEqual([1, 2]));
    await waitFor(() => expect(head.revision).toBe(3));
  },
);

test("keeps failed conflict recovery separate for each workflow", async () => {
  let first = savedWorkflow("one", "First");
  let second = savedWorkflow("two", "Second");
  let offline = false;
  const saves: string[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => {
      if (offline) throw new ConnectError("list unavailable", Code.Unavailable);
      return { workflows: [first, second] };
    },
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      saves.push(workflow.workflowId);
      offline = true;
      throw new ConnectError("workflow changed", Code.Aborted);
    },
  });
  await screen.findByRole("heading", { name: "First" });
  for (const id of ["one", "two"]) {
    fireEvent.click(screen.getByTitle(id));
    tab(messages.edit);
    tab(messages.save);
    await screen.findByText(messages.saveConflict);
    tab(messages.runs);
    await screen.findByText(/list unavailable/);
  }

  const reopenConflict = async (id: string) => {
    fireEvent.click(screen.getByTitle(id));
    tab(messages.edit);
    expect(
      screen.getByText(messages.workflowConflictNotRefreshed),
    ).toBeTruthy();
    const save = screen.getByRole("button", {
      name: messages.save,
    }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    fireEvent.submit(save.closest("form") as HTMLFormElement);
    await act(async () => {});
    expect(saves).toEqual(["one", "two"]);
  };
  await reopenConflict("one");

  // A successful read only recovers workflows with a newer revision.
  offline = false;
  first = create(WorkflowSchema, { ...first, revision: 2, name: "First v2" });
  tab(messages.retry);
  await screen.findByDisplayValue("First v2");
  expect(screen.queryByText(messages.workflowConflictNotRefreshed)).toBeNull();
  await reopenConflict("two");
  second = create(WorkflowSchema, {
    ...second,
    revision: 2,
    name: "Second v2",
  });
  tab(messages.retry);
  await screen.findByDisplayValue("Second v2");
  expect(screen.queryByText(messages.workflowConflictNotRefreshed)).toBeNull();
});

test("blocks a stale save while conflict recovery is still pending", async () => {
  let head = create(WorkflowSchema, {
    workflowId: "one",
    revision: 1,
    name: "First",
    source: "First goal",
    mode: Mode.GOAL,
    organizationId: "studio",
    runnerProfileId: "linux",
  });
  let offline = false;
  let failRefresh: (() => void) | undefined;
  const saves: number[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => {
      if (offline)
        return new Promise((_, reject) => {
          failRefresh = () =>
            reject(new ConnectError("list unavailable", Code.Unavailable));
        });
      return { workflows: [head] };
    },
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      saves.push(workflow.revision);
      head = create(WorkflowSchema, {
        ...head,
        revision: 2,
        name: "Author B",
        source: "Updated goal",
      });
      offline = true;
      throw new ConnectError("workflow changed", Code.Aborted);
    },
  });
  await screen.findByRole("heading", { name: "First" });
  fireEvent.click(screen.getByRole("button", { name: messages.edit }));
  enter(messages.goal, "Stale change");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() => expect(failRefresh).toBeDefined());

  // Leave Edit for Runs and return while the recovery read is pending.
  fireEvent.click(screen.getByRole("button", { name: messages.runs }));
  await screen.findByText(messages.noRuns);
  fireEvent.click(screen.getByRole("button", { name: messages.edit }));
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(save.disabled).toBe(true);
  fireEvent.submit(save.closest("form") as HTMLFormElement);
  await act(async () => {});
  expect(saves).toEqual([1]);

  failRefresh?.();
  await screen.findByText(messages.workflowConflictNotRefreshed);
  expect(
    (
      screen.getByRole("button", {
        name: messages.save,
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);
});

test("flags a draft that a newer revision made stale before another save", async () => {
  let head = create(WorkflowSchema, {
    workflowId: "one",
    revision: 1,
    name: "Check",
    source: "Check the branch",
    mode: Mode.GOAL,
    runnerProfileId: "linux",
  });
  let saves = 0;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: () => {
      saves += 1;
      throw new ConnectError("workflow changed", Code.Aborted);
    },
  });
  const tab = (name: string) =>
    fireEvent.click(screen.getByRole("button", { name }));
  await screen.findByRole("heading", { name: "Check" });
  tab(messages.edit);
  enter(messages.goal, "Unsaved change");
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(save.disabled).toBe(false);
  expect(screen.queryByText(messages.saveConflict)).toBeNull();

  // Another session stores revision 2 while the draft is unsaved.
  head = create(WorkflowSchema, { ...head, revision: 2, name: "Renamed" });
  const [client] = clients;
  await act(async () => {
    await client.invalidateQueries();
  });
  await screen.findByRole("heading", { name: "Renamed" });
  expect(screen.getByText(messages.saveConflict)).toBeTruthy();
  expect(save.disabled).toBe(true);
  fireEvent.submit(save.closest("form") as HTMLFormElement);
  await act(async () => {});
  expect(saves).toBe(0);
  // The draft stays for copying until the owner leaves Edit.
  expect(
    (screen.getByLabelText(messages.goal) as HTMLTextAreaElement).value,
  ).toBe("Unsaved change");

  tab(messages.runs);
  tab(messages.edit);
  expect(screen.queryByText(messages.saveConflict)).toBeNull();
  expect((screen.getByLabelText(messages.name) as HTMLInputElement).value).toBe(
    "Renamed",
  );
  expect(
    (screen.getByLabelText(messages.goal) as HTMLTextAreaElement).value,
  ).toBe("Check the branch");
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(false);
});

test.each([Code.Unknown, Code.Unavailable, Code.Internal])(
  "warns before a second create after a save that failed with code %s",
  async (code) => {
    const stored: Workflow[] = [];
    let sent = 0;
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [...stored] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      saveWorkflow: ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        sent += 1;
        const created = create(WorkflowSchema, {
          ...workflow,
          workflowId: "workflow-" + sent,
          revision: 1,
        });
        stored.unshift(created);
        // The server stored the first workflow, but its response was lost.
        if (sent === 1) throw new ConnectError("response lost", code);
        return { workflow: created };
      },
    });
    await screen.findByText("Linux dev");
    enter(messages.name, "Release check");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    const save = () =>
      act(async () => {
        fireEvent.click(screen.getByRole("button", { name: messages.save }));
      });
    await save();
    await screen.findByText(messages.saveUncertain);
    // The stored workflow appears, and the editor keeps the warning.
    await screen.findByRole("button", { name: /Release check/ });
    expect(
      (screen.getByLabelText(messages.name) as HTMLInputElement).value,
    ).toBe("Release check");

    await save();
    const dialog = screen.getByRole("alertdialog", { name: messages.saveCopy });
    expect(dialog.textContent).toContain(messages.saveCopyConfirm);
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: messages.close }),
      );
    });
    expect(sent).toBe(1);

    await save();
    await act(async () => {
      fireEvent.click(
        within(screen.getByRole("alertdialog")).getByRole("button", {
          name: messages.saveAnyway,
        }),
      );
    });
    await screen.findByText(messages.noRuns);
    expect(sent).toBe(2);
  },
);

test("blocks a duplicate save when a refresh removes the selected profile", async () => {
  const sent: string[] = [];
  let profiles = [{ runnerProfileId: "linux", name: "Linux dev" }];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({ profiles }),
    saveWorkflow: ({ workflow }) => {
      sent.push(workflow?.runnerProfileId ?? "");
      throw new ConnectError("response lost", Code.Internal);
    },
  });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  fireEvent.click(save);
  await screen.findByText(messages.saveUncertain);
  fireEvent.click(save);
  const dialog = await screen.findByRole("alertdialog");
  const confirm = within(dialog).getByRole("button", {
    name: messages.saveAnyway,
  }) as HTMLButtonElement;
  expect(confirm.disabled).toBe(false);

  profiles = [{ runnerProfileId: "other", name: "Other Linux" }];
  fireEvent(window, new Event("visibilitychange"));
  await screen.findByText(messages.profileUnavailable);
  expect(save.disabled).toBe(true);
  await act(async () => {
    fireEvent.click(confirm);
  });
  expect(sent).toEqual(["linux"]);
  expect(confirm.disabled).toBe(true);

  fireEvent.click(within(dialog).getByRole("button", { name: messages.close }));
  enter(messages.profile, "other");
  fireEvent.click(save);
  const retry = await screen.findByRole("alertdialog");
  fireEvent.click(
    within(retry).getByRole("button", { name: messages.saveAnyway }),
  );
  await waitFor(() => expect(sent).toEqual(["linux", "other"]));
});

test.each([undefined, Code.Internal])(
  "warns before a second create when a save response omits the workflow or fails with %s",
  async (code) => {
    const stored: Workflow[] = [];
    let sent = 0;
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [...stored] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      saveWorkflow: ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        sent += 1;
        const created = create(WorkflowSchema, {
          ...workflow,
          workflowId: "workflow-" + sent,
          revision: 1,
        });
        stored.unshift(created);
        if (code === undefined) return {};
        // The server stored the first workflow, but its response was lost.
        if (sent === 1) throw new ConnectError("response lost", code);
        return { workflow: created };
      },
    });
    await screen.findByText("Linux dev");
    enter(messages.name, "Release check");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    const save = () =>
      act(async () => {
        fireEvent.click(screen.getByRole("button", { name: messages.save }));
      });
    await save();
    await screen.findByText(messages.saveUncertain);
    // The stored workflow appears, and the editor keeps the warning.
    await screen.findByRole("button", { name: /Release check/ });
    expect(
      (screen.getByLabelText(messages.name) as HTMLInputElement).value,
    ).toBe("Release check");

    await save();
    const dialog = screen.getByRole("alertdialog", { name: messages.saveCopy });
    expect(dialog.textContent).toContain(messages.saveCopyConfirm);
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: messages.close }),
      );
    });
    expect(sent).toBe(1);

    await save();
    await act(async () => {
      fireEvent.click(
        within(screen.getByRole("alertdialog")).getByRole("button", {
          name: messages.saveAnyway,
        }),
      );
    });
    await waitFor(() => expect(sent).toBe(2));
  },
);

test.each([Code.Internal, undefined])(
  "keeps the unknown-result warning after leaving and returning to New (%s)",
  async (code) => {
    const stored: Workflow[] = [savedWorkflow("existing", "Existing check")];
    let sent = 0;
    let release: (() => void) | undefined;
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [...stored] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      saveWorkflow: async ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        sent += 1;
        const created = create(WorkflowSchema, {
          ...workflow,
          workflowId: "workflow-" + sent,
          revision: 1,
        });
        if (sent === 1) {
          // Workaround: the console tsconfig lib is ES2023, which lacks
          // Promise.withResolvers. Remove this wrapper when the lib target
          // includes ES2024.
          await new Promise<void>((resolve) => (release = resolve));
          stored.unshift(created);
          if (code === undefined) return {};
          throw new ConnectError("response lost", code);
        }
        stored.unshift(created);
        return { workflow: created };
      },
    });
    await screen.findByRole("heading", { name: "Existing check" });
    fireEvent.click(screen.getByRole("button", { name: `+ ${messages.new}` }));
    await screen.findByRole("heading", { name: messages.newWorkflow });
    await screen.findByText("Linux dev");
    const fillDraft = () => {
      enter(messages.name, "Release check");
      enter(messages.goal, "Check the branch");
      enter(messages.profile, "linux");
    };
    fillDraft();
    const save = () =>
      act(async () => {
        fireEvent.click(screen.getByRole("button", { name: messages.save }));
      });
    await save();
    await waitFor(() => expect(release).toBeDefined());

    fireEvent.click(screen.getByRole("button", { name: /Existing check/ }));
    await screen.findByRole("heading", { name: "Existing check" });
    fireEvent.click(screen.getByRole("button", { name: `+ ${messages.new}` }));
    await screen.findByRole("heading", { name: messages.newWorkflow });
    fillDraft();
    // The replacement editor holds the draft but cannot send another create
    // while the first request is unresolved.
    expect(
      (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);

    await act(async () => release?.());
    await screen.findByText(messages.saveUncertain);
    await screen.findByRole("button", { name: /Release check/ });

    await save();
    const dialog = screen.getByRole("alertdialog", { name: messages.saveCopy });
    expect(dialog.textContent).toContain(messages.saveCopyConfirm);
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: messages.close }),
      );
    });
    expect(sent).toBe(1);

    await save();
    await act(async () => {
      fireEvent.click(
        within(screen.getByRole("alertdialog")).getByRole("button", {
          name: messages.saveAnyway,
        }),
      );
    });
    await waitFor(() => expect(sent).toBe(2));
    await screen.findByRole("heading", { name: "Release check" });
  },
);

test("sends a rejected create again without a confirmation", async () => {
  let sent = 0;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    saveWorkflow: () => {
      sent += 1;
      throw new ConnectError("invalid workflow text", Code.InvalidArgument);
    },
  });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  for (const attempt of [1, 2]) {
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await waitFor(() => expect(sent).toBe(attempt));
    await screen.findByText(/invalid workflow text/);
  }
  expect(screen.queryByText(messages.saveUncertain)).toBeNull();
  expect(screen.queryByRole("alertdialog")).toBeNull();
});

const tab = (name: string) =>
  fireEvent.click(screen.getByRole("button", { name }));
const field = (name: string) =>
  (screen.getByLabelText(name) as HTMLInputElement).value;
const savedWorkflow = (workflowId: string, name: string) =>
  create(WorkflowSchema, {
    workflowId,
    name,
    revision: 1,
    source: name + " goal",
    mode: Mode.GOAL,
    organizationId: "studio",
    runnerProfileId: "linux",
    eventName: "release",
  });

test("follows a newer workflow revision after the owner restores the original goal", async () => {
  let head = savedWorkflow("one", "Original");
  let memory = { workflowId: "one", revision: 1, markdown: "Notes" };
  const saves: Workflow[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    listMemory: () => ({ memories: [memory] }),
    saveMemory: ({ markdown }) => {
      memory = { ...memory, revision: 2, markdown };
      return { memory };
    },
    saveWorkflow: ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      saves.push(workflow);
      if (workflow.revision !== head.revision)
        throw new ConnectError("workflow changed", Code.Aborted);
      head = create(WorkflowSchema, { ...workflow, revision: 3 });
      return { workflow: head };
    },
  });
  await screen.findByRole("heading", { name: "Original" });
  tab(messages.edit);
  const originalGoal = field(messages.goal);
  enter(messages.goal, originalGoal + "!");
  enter(messages.goal, originalGoal);

  // Another tab saves a new workflow revision. Saving memory refreshes the list.
  head = create(WorkflowSchema, {
    ...head,
    name: "Renamed",
    source: "Updated goal",
    revision: 2,
  });
  tab(messages.memory);
  await screen.findByDisplayValue("Notes");
  enter("Markdown", "Updated notes");
  tab(messages.save);
  await screen.findByRole("heading", { name: "Renamed" });
  tab(messages.edit);
  expect(field(messages.name)).toBe("Renamed");
  expect(field(messages.goal)).toBe("Updated goal");

  enter(messages.goal, "Next goal");
  tab(messages.save);
  await screen.findByRole("button", { name: messages.runs, pressed: true });
  expect(saves).toEqual([
    expect.objectContaining({
      name: "Renamed",
      source: "Next goal",
      revision: 2,
    }),
  ]);
});

test("keeps the drafts of one workflow across views and never gives them to another", async () => {
  let memory = { revision: 1, markdown: "Notes" };
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [
        savedWorkflow("one", "First"),
        savedWorkflow("two", "Second"),
      ],
    }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    listMemory: () => ({ memories: [memory] }),
  });
  await screen.findByRole("heading", { name: "First" });
  enter(messages.triggers, "event");
  enter(messages.runInput, '{"draft":true}');
  tab(messages.edit);
  enter(messages.goal, "Unsaved goal");
  tab(messages.memory);
  await screen.findByDisplayValue("Notes");
  enter("Markdown", "Unsaved notes");
  tab(messages.runs);
  expect(field(messages.triggers)).toBe("event");
  expect(field(messages.runInput)).toBe('{"draft":true}');
  tab(messages.edit);
  expect(field(messages.goal)).toBe("Unsaved goal");
  tab(messages.memory);
  expect(field("Markdown")).toBe("Unsaved notes");

  fireEvent.click(screen.getByRole("button", { name: /^Second/ }));
  await screen.findByRole("heading", { name: "Second" });
  expect(field(messages.triggers)).toBe("manual");
  expect(field(messages.runInput)).toBe("{}");
  tab(messages.edit);
  expect(field(messages.goal)).toBe("Second goal");
  memory = { revision: 2, markdown: "Other notes" };
  tab(messages.memory);
  await screen.findByDisplayValue("Other notes");
});

test("explains that TypeScript workflows do not receive workflow memory", async () => {
  const workflow = {
    ...savedWorkflow("typescript", "TypeScript workflow"),
    mode: Mode.TYPESCRIPT,
    source: "export default async function run() {}",
  };
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [workflow] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    listMemory: () => ({ memories: [] }),
  });

  await screen.findByRole("heading", { name: "TypeScript workflow" });
  tab(messages.memory);
  expect(await screen.findByText(messages.typescriptMemoryHint)).toBeTruthy();
});

test.each([messages.edit, messages.memory])(
  "keeps a rejected save available to retry after leaving %s while it is pending",
  async (editor) => {
    const label = editor === messages.edit ? messages.name : "Markdown";
    const submitted = "Submitted draft";
    const attempts: string[] = [];
    let release: (() => void) | undefined;
    async function save(value: string) {
      attempts.push(value);
      if (attempts.length === 1) {
        await new Promise<void>((resolve) => (release = resolve));
        throw new ConnectError("Save unavailable", Code.Unavailable);
      }
    }
    let head = savedWorkflow("one", "Original");
    let notes: { revision: number; markdown: string }[] = [];
    const client = mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [head] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      listMemory: () => ({ memories: notes }),
      saveWorkflow: async ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        await save(workflow.name);
        head = create(WorkflowSchema, { ...workflow, revision: 2 });
        return { workflow: head };
      },
      saveMemory: async ({ markdown }) => {
        await save(markdown);
        const memory = { workflowId: "one", revision: 1, markdown };
        notes = [memory];
        return { memory };
      },
    });
    await screen.findByRole("heading", { name: "Original" });
    tab(editor);
    if (editor === messages.edit) await screen.findByText("Linux dev");
    await screen.findByLabelText(label);
    enter(label, submitted);
    tab(messages.save);
    await waitFor(() => expect(release).toBeDefined());
    tab(messages.runs);
    await act(async () => release?.());
    await waitFor(() => expect(client.isMutating()).toBe(0));

    tab(editor);
    expect(field(label)).toBe(submitted);
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Save unavailable",
    );
    tab(messages.save);
    await waitFor(() => expect(attempts).toEqual([submitted, submitted]));
    await waitFor(() => expect(client.isMutating()).toBe(0));
    expect(screen.queryByRole("alert")).toBeNull();
  },
);

test("keeps the selected historical run when switching views", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
    listRuns: ({ pageToken }) =>
      pageToken === "older"
        ? { runs: [{ runId: "older", status: Status.SUCCEEDED }] }
        : {
            runs: [{ runId: "newest", status: Status.SUCCEEDED }],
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
  await screen.findByText('"result of newest"');
  fireEvent.click(screen.getByRole("button", { name: messages.more }));
  fireEvent.click(await screen.findByText("older"));
  await screen.findByText('"result of older"');

  tab(messages.edit);
  tab(messages.runs);
  expect(await screen.findByText('"result of older"')).toBeTruthy();
});

test("reads the memory again when the owner returns to an unchanged view", async () => {
  let memory = { revision: 1, markdown: "Before the run" };
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
    listRuns: () => ({ runs: [] }),
    listMemory: () => ({ memories: [memory] }),
  });
  await screen.findByRole("heading", { name: "First" });
  tab(messages.memory);
  await screen.findByDisplayValue("Before the run");
  tab(messages.runs);
  memory = { revision: 2, markdown: "After the run" };
  tab(messages.memory);
  await screen.findByDisplayValue("After the run");
});

test.each([false, true])(
  "saves against the refreshed memory revision when older history is unavailable (loaded older page: %s)",
  async (loadOlder) => {
    const notes = Array.from({ length: 22 }, (_, i) => ({
      revision: 22 - i,
      markdown: `Notes ${22 - i}`,
    }));
    const tokens: string[] = [];
    const saves: SaveMemoryRequest[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
      listRuns: () => ({ runs: [] }),
      listMemory: ({ pageToken }) => {
        tokens.push(pageToken);
        if (pageToken && notes.length === 23)
          throw new ConnectError("Older history unavailable", Code.Unavailable);
        const page = pageToken
          ? notes.filter((note) => note.revision < Number(pageToken))
          : notes;
        return {
          memories: page.slice(0, 20),
          nextPageToken: page.length > 20 ? String(page[19]!.revision) : "",
        };
      },
      saveMemory: (request) => {
        saves.push(request);
        const memory = { revision: 24, markdown: request.markdown };
        notes.unshift(memory);
        return { memory };
      },
    });
    await screen.findByRole("heading", { name: "First" });
    tab(messages.memory);
    await screen.findByDisplayValue("Notes 22");
    if (loadOlder) {
      tab(messages.more);
      await screen.findByText("Notes 1");
    }
    tab(messages.runs);
    notes.unshift({ revision: 23, markdown: "Notes 23" });
    tab(messages.memory);
    if (loadOlder) {
      const error = await screen.findByText(/Older history unavailable/);
      const history = screen.getByRole("heading", { name: messages.history });
      expect(
        history.compareDocumentPosition(error) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
    await screen.findByDisplayValue("Notes 23");
    expect(screen.getByText("Notes 23", { selector: "pre" })).toBeTruthy();
    expect(tokens).toEqual(loadOlder ? ["", "3", "", "4"] : ["", ""]);
    enter("Markdown", "Updated notes");
    tab(messages.save);
    await waitFor(() =>
      expect(saves).toEqual([
        expect.objectContaining({ revision: 23, markdown: "Updated notes" }),
      ]),
    );
  },
);

test("shows the new document while older memory loads and keeps edits through a retry", async () => {
  let latest = 2;
  let failPage = true;
  let release = () => {};
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  mount(<MemoryPanel workflowId="one" mode={Mode.GOAL} />, {
    listMemory: async ({ pageToken }) => {
      if (!pageToken)
        return {
          memories: [{ revision: latest, markdown: `Notes ${latest}` }],
          nextPageToken: String(latest),
        };
      if (pageToken === "3" && failPage) {
        await pending;
        throw new ConnectError("Older history unavailable", Code.Unavailable);
      }
      const revision = Number(pageToken) - 1;
      return { memories: [{ revision, markdown: `Notes ${revision}` }] };
    },
  });
  await screen.findByDisplayValue("Notes 2");
  tab(messages.more);
  await screen.findByText("Notes 1");
  latest = 3;
  try {
    fireEvent(window, new Event("visibilitychange"));
    await screen.findByDisplayValue("Notes 3");
    enter("Markdown", "Draft based on 3");
  } finally {
    release();
  }
  await screen.findByText(/Older history unavailable/);
  failPage = false;
  tab(messages.more);
  await screen.findByText("Notes 2", { selector: "pre" });
  expect(screen.queryByText(/Older history unavailable/)).toBeNull();
  expect(field("Markdown")).toBe("Draft based on 3");
  expect(screen.queryByText(messages.changed)).toBeNull();
});

test("reads the runs again when the owner returns while the first list read is pending", async () => {
  let runs = [{ runId: "run-first", status: Status.SUCCEEDED }];
  let reads = 0;
  let memoryReads = 0;
  let release = () => {};
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
    listMemory: () => {
      memoryReads += 1;
      return { memories: [] };
    },
    getRun: ({ runId }) => ({
      run: {
        runId,
        status: Status.SUCCEEDED,
        outputJson: JSON.stringify("result of " + runId),
      },
    }),
    listRuns: async () => {
      const page = { runs: [...runs] };
      reads += 1;
      if (reads === 1)
        await new Promise<void>((resolve) => {
          release = resolve;
        });
      return page;
    },
  });
  try {
    await screen.findByRole("heading", { name: "First" });
    await waitFor(() => expect(reads).toBe(1));
    tab(messages.memory);
    await waitFor(() => expect(memoryReads).toBe(1));
    runs = [
      { runId: "run-second", status: Status.SUCCEEDED },
      { runId: "run-first", status: Status.SUCCEEDED },
    ];
    tab(messages.runs);
    await waitFor(() => expect(reads).toBe(2));
    const choices = () =>
      document.querySelector("aside.choices") as HTMLElement;
    await waitFor(() =>
      expect(within(choices()).getAllByRole("button")).toHaveLength(2),
    );
    await act(async () => release());
    await waitFor(() =>
      expect(within(choices()).getAllByRole("button")).toHaveLength(2),
    );
  } finally {
    release();
  }
});

test("reads the selected run again when the owner returns while the first run read is pending", async () => {
  let status = Status.WAITING;
  let reads = 0;
  let memoryReads = 0;
  let release = () => {};
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
    listMemory: () => {
      memoryReads += 1;
      return { memories: [] };
    },
    listRuns: () => ({ runs: [{ runId: "run-first", status }] }),
    getRun: async ({ runId }) => {
      const readStatus = status;
      reads += 1;
      if (reads === 1)
        await new Promise<void>((resolve) => {
          release = resolve;
        });
      return {
        run: {
          runId,
          status: readStatus,
          outputJson:
            readStatus === Status.SUCCEEDED
              ? JSON.stringify("result of " + runId)
              : "",
        },
      };
    },
  });
  try {
    await screen.findByRole("heading", { name: "First" });
    await waitFor(() => expect(reads).toBe(1));
    tab(messages.memory);
    await waitFor(() => expect(memoryReads).toBe(1));
    status = Status.SUCCEEDED;
    tab(messages.runs);
    await waitFor(() => expect(reads).toBe(2));
    const timeline = () =>
      screen
        .getByRole("heading", { name: messages.timeline })
        .closest("section") as HTMLElement;
    await waitFor(() =>
      expect(within(timeline()).getByText(messages.succeeded)).toBeTruthy(),
    );
    expect(within(timeline()).queryByText(messages.waiting)).toBeNull();
    await act(async () => release());
    await waitFor(() =>
      expect(within(timeline()).getByText(messages.succeeded)).toBeTruthy(),
    );
    expect(within(timeline()).queryByText(messages.waiting)).toBeNull();
    expect(reads).toBe(2);
  } finally {
    release();
  }
});

test.each(["failed", "successful"])(
  "disables timeline actions while a returning terminal summary outpaces its %s detail read",
  async (detail) => {
    let status = Status.WAITING;
    let failDetail = false;
    let listReads = 0;
    const actions: InterveneRequest[] = [];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listMemory: () => ({ memories: [] }),
      listRuns: () => {
        listReads += 1;
        return { runs: [{ runId: "run", status }] };
      },
      getRun: ({ runId }) => {
        if (failDetail)
          throw new ConnectError("detail unavailable", Code.Unavailable);
        return {
          run: {
            organizationId: "studio",
            runId,
            status,
            steps:
              status === Status.WAITING
                ? [
                    {
                      stepId: "gate",
                      kind: Kind.APPROVAL,
                      name: "Gate",
                      status: Status.WAITING,
                    },
                  ]
                : [],
          },
        };
      },
      intervene: (request) => {
        actions.push(request);
        return {};
      },
    });
    const rejectButton = () =>
      screen.queryByRole("button", {
        name: /^Reject 1 Gate Approval Waiting$/,
      }) as HTMLButtonElement | null;
    await screen.findByText("Gate");
    await waitFor(() => expect(listReads).toBe(1));
    expect(rejectButton()?.disabled).toBe(false);

    tab(messages.edit);
    status = Status.SUCCEEDED;
    failDetail = detail === "failed";
    tab(messages.runs);
    await waitFor(() => expect(listReads).toBeGreaterThanOrEqual(2));
    const choices = document.querySelector("aside.choices") as HTMLElement;
    await waitFor(() =>
      expect(within(choices).getByText(messages.succeeded)).toBeTruthy(),
    );

    if (detail === "failed") {
      await screen.findByText(/detail unavailable/);
      const reject = rejectButton();
      if (reject) {
        await waitFor(() => expect(reject.disabled).toBe(true));
        fireEvent.click(reject);
      }
      const approve = screen.queryByRole("button", {
        name: /^Approve 1 Gate Approval Waiting$/,
      }) as HTMLButtonElement | null;
      if (approve) {
        await waitFor(() => expect(approve.disabled).toBe(true));
        fireEvent.click(approve);
      }
      const cancel = screen.getByRole("button", {
        name: messages.cancel,
      }) as HTMLButtonElement;
      await waitFor(() => expect(cancel.disabled).toBe(true));
      fireEvent.click(cancel);
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(rejectButton()).not.toBeNull();
    } else {
      await waitFor(() => expect(rejectButton()).toBeNull());
      expect(
        screen.queryByRole("button", { name: messages.cancel }),
      ).toBeNull();
    }
    await act(async () => {});
    expect(actions).toHaveLength(0);
  },
);

test("refreshes an active memory search when the owner returns", async () => {
  const revisions = [{ revision: 1, markdown: "alpha before" }];
  const queries: string[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
    listRuns: () => ({ runs: [] }),
    listMemory: ({ query }) => {
      queries.push(query);
      return {
        memories: revisions.filter((item) => item.markdown.includes(query)),
      };
    },
  });
  const search = (value: string) => {
    enter(messages.search, value);
    tab(messages.search);
  };
  await screen.findByRole("heading", { name: "First" });
  tab(messages.memory);
  await screen.findByDisplayValue("alpha before");
  search("alpha");
  await waitFor(() => expect(queries).toContain("alpha"));
  await screen.findByText("alpha before", { selector: "pre" });
  tab(messages.runs);
  revisions.unshift({ revision: 2, markdown: "alpha after" });
  tab(messages.memory);
  await screen.findByText("alpha after", { selector: "pre" });

  // A return never sends a query that the console refused to send.
  const tooLong = "a".repeat(513);
  search(tooLong);
  await screen.findByText(messages.searchTooLong);
  tab(messages.runs);
  revisions.unshift({ revision: 3, markdown: "alpha last" });
  tab(messages.memory);
  await screen.findByDisplayValue("alpha last");
  expect(queries).not.toContain(tooLong);
});

test.each(["early", "late"])(
  "keeps a pending draft (%s refresh)",
  async (when) => {
    const revealed: Element[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function () {
      revealed.push(this);
    };
    let head = savedWorkflow("one", "First");
    let release: (() => void) | undefined;
    try {
      const client = mount(<Workflows organizationId="studio" />, {
        listWorkflows: () => ({ workflows: [head] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        saveWorkflow: async () => {
          await new Promise<void>((resolve) => (release = resolve));
          throw new ConnectError("workflow changed", Code.Aborted);
        },
      });
      await screen.findByRole("heading", { name: "First" });
      tab(messages.edit);
      await screen.findByText("Linux dev");
      head = create(WorkflowSchema, { ...head, revision: 2, name: "Renamed" });
      enter(messages.goal, "Stale change");
      tab(messages.save);
      await waitFor(() => expect(release).toBeDefined());
      if (when === "early") {
        await act(async () => client.invalidateQueries());
        await screen.findByRole("heading", { name: "Renamed" });
        expect(screen.queryByText(messages.saveConflict)).toBeNull();
      }
      tab(messages.runs);
      await act(async () => release?.());
      await waitFor(() => expect(client.isMutating()).toBe(0));
      // A hidden editor cannot bring its message into view.
      expect(revealed).toHaveLength(0);

      // The owner has not seen the message yet, so the draft is still there.
      tab(messages.edit);
      expect(field(messages.goal)).toBe("Stale change");
      const message = await screen.findByText(messages.saveConflict);
      expect(screen.getByText(/\[aborted\] workflow changed/)).toBeTruthy();
      expect(revealed).toHaveLength(1);
      expect(revealed[0].contains(message)).toBe(true);
      expect(document.activeElement).toBe(revealed[0]);

      tab(messages.runs);
      tab(messages.edit);
      expect(field(messages.name)).toBe("Renamed");
      expect(screen.queryByText(messages.saveConflict)).toBeNull();
      expect(revealed).toHaveLength(1);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  },
);

test("saves twice in a row and keeps the view that the owner chose during a save", async () => {
  let head = savedWorkflow("one", "First");
  const revisions: number[] = [];
  let release = () => {};
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [head] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    listMemory: () => ({ memories: [] }),
    saveWorkflow: async ({ workflow }) => {
      if (!workflow) throw new Error("missing workflow");
      revisions.push(workflow.revision);
      if (revisions.length === 2)
        await new Promise<void>((resolve) => (release = resolve));
      head = create(WorkflowSchema, {
        ...workflow,
        revision: workflow.revision + 1,
      });
      return { workflow: head };
    },
  });
  await screen.findByRole("heading", { name: "First" });
  const change = async (goal: string) => {
    tab(messages.edit);
    await screen.findByText("Linux dev");
    enter(messages.goal, goal);
    tab(messages.save);
  };
  const pressed = (name: string) =>
    screen.getByRole("button", { name }).getAttribute("aria-pressed");
  await change("One");
  await waitFor(() => expect(pressed(messages.runs)).toBe("true"));
  await change("Two");
  await waitFor(() => expect(revisions).toEqual([1, 2]));
  tab(messages.memory);
  await act(async () => release());
  await waitFor(() => expect(head.revision).toBe(3));
  expect(pressed(messages.memory)).toBe("true");
  await change("Three");
  await waitFor(() => expect(revisions).toEqual([1, 2, 3]));
  await waitFor(() => expect(pressed(messages.runs)).toBe("true"));
});

test("tells an event delivery apart from a manual start when the event has the manual label", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [
        { workflowId: "one", name: "Check", eventName: messages.manual },
      ],
    }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByText(messages.noRuns);
  const select = screen.getByLabelText(messages.triggers) as HTMLSelectElement;
  expect([...select.options].map((option) => option.textContent)).toEqual([
    messages.manual,
    messages.eventOption.replace("{name}", messages.manual),
  ]);
});

test.each(["ko", "fr"])(
  "keeps repeated internal spaces in the %s event option and start request",
  async (lang) => {
    const catalog = JSON.parse(
      readFileSync(
        new URL(`../i18n/messages/${lang}.json`, import.meta.url),
        "utf8",
      ),
    ) as typeof messages;
    const starts: StartRunRequest[] = [];
    const workflows = [
      {
        workflowId: "east-one",
        name: "Release east",
        eventName: "release east",
      },
      {
        workflowId: "east-double",
        name: "Release east double",
        eventName: "release  east",
      },
      { workflowId: "west", name: "Release west", eventName: "release west" },
    ];
    mount(
      <Workflows organizationId="studio" />,
      {
        listWorkflows: () => ({ workflows }),
        listRuns: () => ({ runs: [] }),
        listRunnerProfiles: () => ({ profiles: [] }),
        startRun: (request) => {
          starts.push(request);
          return {};
        },
      },
      { lang, messages: catalog },
    );
    await screen.findByRole("heading", { name: "Release east" });
    for (const workflow of workflows) {
      fireEvent.click(screen.getByTitle(workflow.workflowId));
      await screen.findByRole("heading", { name: workflow.name });
      const select = screen.getByLabelText(
        catalog.triggers,
      ) as HTMLSelectElement;
      fireEvent.change(select, { target: { value: "event" } });
      const selected = select.options[select.selectedIndex];
      expect(selected.textContent?.replaceAll("\u00a0", " ")).toBe(
        catalog.eventOption.replace("{name}", workflow.eventName),
      );
      if (workflow.eventName.includes("  "))
        expect(selected.textContent).toContain("\u00a0\u00a0");
      fireEvent.click(screen.getByRole("button", { name: catalog.start }));
      await waitFor(() =>
        expect(starts.at(-1)?.eventName).toBe(workflow.eventName),
      );
    }
    expect(starts.map((request) => request.eventName)).toEqual(
      workflows.map((workflow) => workflow.eventName),
    );
  },
);

test("says that a runner profile is required until the draft has one", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
  });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  const hint = screen.getByText(messages.profileRequired);
  expect(save.disabled).toBe(true);
  expect(save.getAttribute("aria-describedby")).toBe(hint.id);

  enter(messages.profile, "linux");
  expect(screen.queryByText(messages.profileRequired)).toBeNull();
  expect(save.disabled).toBe(false);
  expect(save.getAttribute("aria-describedby")).toBeNull();
});

test("labels each workflow in the list with every configured trigger", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [
        {
          workflowId: "both",
          name: "Both",
          mode: Mode.GOAL,
          intervalSeconds: 3600,
          eventName: "release",
        },
        {
          workflowId: "schedule",
          name: "Schedule only",
          mode: Mode.GOAL,
          intervalSeconds: 3600,
        },
        {
          workflowId: "event",
          name: "Event only",
          mode: Mode.TYPESCRIPT,
          eventName: "release",
        },
        { workflowId: "manual", name: "Neither", mode: Mode.GOAL },
      ],
    }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByText(messages.noRuns);
  const label = (name: string) =>
    screen.getByText(name, { selector: "strong" }).nextElementSibling
      ?.textContent;
  const { goal, schedule, event, manual } = messages;
  expect(label("Both")).toBe(`${goal} · ${schedule} · ${event}`);
  expect(label("Schedule only")).toBe(`${goal} · ${schedule}`);
  expect(label("Event only")).toBe(`TypeScript · ${event}`);
  expect(label("Neither")).toBe(`${goal} · ${manual}`);
});

test("distinguishes same-name workflows in the library by their workflow ID", async () => {
  const workflows = [
    {
      workflowId: "0193a000-0000-7000-8000-000000000001",
      name: "Synthetic Workflow",
      mode: Mode.GOAL,
      intervalSeconds: 3600,
    },
    {
      workflowId: "0193a000-0000-7000-8000-000000000002",
      name: "Synthetic Workflow",
      mode: Mode.GOAL,
      intervalSeconds: 3600,
    },
  ];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: "Synthetic Workflow" });
  const library = screen.getByRole("navigation", {
    name: messages.workflows,
  });
  const buttons = within(library).getAllByRole("button", {
    name: /Synthetic Workflow/,
  });
  expect(buttons).toHaveLength(workflows.length);
  for (const workflow of workflows) {
    const button = within(library).getByRole("button", {
      name: new RegExp(workflow.workflowId),
    });
    expect(button.getAttribute("title")).toBe(workflow.workflowId);
    expect(within(button).getByText(workflow.workflowId)).toBeTruthy();
  }
  expect(new Set(buttons.map((button) => button.textContent)).size).toBe(
    workflows.length,
  );
});

test.each(registry.locales.map((locale) => locale.lang))(
  "keeps the manual and event trigger labels distinct in %s",
  (lang) => {
    const catalog = JSON.parse(
      readFileSync(
        new URL(`../i18n/messages/${lang}.json`, import.meta.url),
        "utf8",
      ),
    ) as typeof messages;
    expect(catalog.eventOption).toContain("{name}");
    expect(catalog.eventOption.replace("{name}", catalog.manual)).not.toBe(
      catalog.manual,
    );
  },
);

test("labels the manual result field with catalog text alone", async () => {
  const korean = JSON.parse(
    readFileSync(new URL("../i18n/messages/ko.json", import.meta.url), "utf8"),
  ) as typeof messages;
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, {
      getRun: () => ({
        run: {
          runId: "run",
          status: Status.PAUSED,
          steps: [
            {
              stepId: "agent",
              name: "Agent",
              kind: Kind.AGENT,
              status: Status.PAUSED,
            },
          ],
        },
      }),
    }),
  );
  const client = new QueryClient();
  clients.add(client);
  render(
    <I18nProvider initial={{ lang: "ko", messages: korean }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>
          <Timeline runId="run" />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
  const summary = await screen.findByText(korean.resolve, {
    selector: "summary",
  });
  // The first node of the label is its text. The textarea follows it.
  expect(
    summary.parentElement?.querySelector("label")?.firstChild?.textContent,
  ).toBe(korean.resolveResult);
});

test("labels an owner-supplied result apart from a manual start in Korean run history", async () => {
  const korean = JSON.parse(
    readFileSync(new URL("../i18n/messages/ko.json", import.meta.url), "utf8"),
  ) as typeof messages;
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, {
      listRuns: () => ({
        runs: [{ runId: "run", status: Status.SUCCEEDED }],
      }),
      getRun: () => ({
        run: {
          runId: "run",
          status: Status.SUCCEEDED,
          steps: [
            {
              stepId: "check",
              name: "Check",
              kind: Kind.COMMAND,
              status: Status.SUCCEEDED,
              attempts: [
                { attemptId: "check-timeout", error: "timed out" },
                { attemptId: "check-supplied", manual: true },
              ],
            },
            {
              stepId: "review",
              name: "Review",
              kind: Kind.AGENT,
              status: Status.SUCCEEDED,
              attempts: [
                { attemptId: "review-timeout", error: "timed out" },
                { attemptId: "review-supplied", manual: true },
              ],
            },
          ],
        },
      }),
    }),
  );
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  clients.add(client);
  render(
    <I18nProvider initial={{ lang: "ko", messages: korean }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>
          <Runs
            workflow={create(WorkflowSchema, {
              workflowId: "workflow",
              name: "Check",
              eventName: "release",
            })}
          />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
  const start = screen.getByLabelText(korean.triggers) as HTMLSelectElement;
  const manualOption = [...start.options].find(
    (option) => option.textContent === korean.manual,
  );
  expect(manualOption).toBeTruthy();
  expect(korean.suppliedResult).not.toBe(manualOption?.textContent);
  for (const name of ["Check", "Review"]) {
    const step = await screen.findByRole("article", {
      name: new RegExp(name),
    });
    fireEvent.click(step.querySelector("summary")!);
    const attempts = [...step.querySelectorAll(".attempt")];
    expect(attempts).toHaveLength(2);
    const label = attempts[1].querySelector("small")?.textContent ?? "";
    expect(label).toContain(korean.suppliedResult);
    expect(label).not.toContain(manualOption?.textContent ?? "");
  }
});

test("reuses a delivery ID when retrying a lost start response", async () => {
  const ids: string[] = [];
  mount(<Workflows organizationId="studio" />, {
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
  await screen.findByText('"Done"');
  expect(ids[0]).toMatch(
    /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
  );
  expect(ids).toEqual([ids[0], ids[0]]);
});

test.each([
  ["wide", ""],
  ["compact", "release"],
])(
  "keeps a confirmed retry when both run reads fail on a %s viewport",
  async (viewport, eventName) => {
    if (viewport === "compact")
      stubMatchMedia((query) => query.includes("max-width: 900px"));
    const requests: StartRunRequest[] = [];
    const run = {
      runId: "original-run-12345678",
      status: Status.SUCCEEDED,
      outputJson: '"Recovered"',
    };
    const nextRun = { runId: "next", status: Status.SUCCEEDED };
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({
        workflows: [{ workflowId: "one", name: "Check", eventName }],
      }),
      listRuns: () => {
        if (requests.length < 2) return { runs: [] };
        if (requests.length === 2)
          throw new ConnectError("list refresh failed");
        return { runs: [nextRun, run] };
      },
      getRun: ({ runId }) => {
        if (runId === run.runId)
          throw new ConnectError("detail refresh failed");
        return { run: { ...nextRun, outputJson: '"Fresh detail"' } };
      },
      startRun: (request) => {
        requests.push(request);
        if (requests.length === 1)
          throw new ConnectError("response lost", Code.Unavailable);
        return { run: requests.length === 2 ? run : nextRun };
      },
    });
    await screen.findByText(messages.noRuns);
    if (eventName) enter(messages.triggers, "event");
    const start = screen.getByRole("button", { name: messages.start });
    fireEvent.click(start);
    await screen.findByText(/response lost/);
    fireEvent.click(start);
    await screen.findByText(/list refresh failed/);
    await screen.findByText(/detail refresh failed/);
    expect(screen.queryByText(/response lost/)).toBeNull();
    expect(requests[0].eventName).toBe(eventName);
    expect(requests[1]).toEqual(requests[0]);
    const timeline = screen.getByRole("region", { name: messages.timeline });
    expect(within(timeline).getByText(run.runId)).toBeTruthy();
    expect(within(timeline).getByText(messages.succeeded)).toBeTruthy();
    expect(within(timeline).getByText(run.outputJson)).toBeTruthy();
    expect(within(timeline).getByRole("alert").textContent).toContain(
      "detail refresh failed",
    );

    fireEvent.click(start);
    await screen.findByText('"Fresh detail"');
    const next = screen.getByRole("region", { name: messages.timeline });
    expect(within(next).getByText("next")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText(run.outputJson)).toBeNull();
    expect(requests).toHaveLength(3);
    expect(requests[2].requestId).not.toBe(requests[0].requestId);
    expect(requests[2]).toEqual({
      ...requests[0],
      requestId: requests[2].requestId,
    });
  },
);

test.each([
  ["wide", false],
  ["compact", true],
])(
  "keeps an unresolved start request ID and pending lock across workflow switches on a %s viewport",
  async (_, compact) => {
    if (compact) stubMatchMedia((query) => query.includes("max-width: 900px"));
    const ids: string[] = [];
    let started = false;
    let hold = false;
    let fail = true;
    let release: (() => void) | undefined;
    const client = mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({
        workflows: [
          savedWorkflow("one", "First"),
          savedWorkflow("two", "Second"),
        ],
      }),
      listRuns: () => ({
        runs: started ? [{ runId: "run", status: Status.SUCCEEDED }] : [],
      }),
      getRun: ({ runId }) => ({
        run: { runId, status: Status.SUCCEEDED, outputJson: '"Done"' },
      }),
      startRun: async ({ requestId }) => {
        ids.push(requestId);
        if (hold) {
          await new Promise<void>((resolve) => {
            release = resolve;
          });
          started = true;
          return { run: { runId: "run", status: Status.SUCCEEDED } };
        }
        if (fail) throw new ConnectError("start failed", Code.Internal);
        started = true;
        return { run: { runId: "run", status: Status.SUCCEEDED } };
      },
    });
    await screen.findByRole("heading", { name: "First" });
    await screen.findByText(messages.noRuns);
    const startButton = () =>
      screen.getByRole("button", {
        name: messages.start,
      }) as HTMLButtonElement;
    const selectWorkflow = async (name: RegExp, heading: string) => {
      fireEvent.click(screen.getByRole("button", { name }));
      await screen.findByRole("heading", { name: heading });
    };
    const settled = async (count: number) => {
      await waitFor(() => expect(ids).toHaveLength(count));
      await waitFor(() => expect(client.isMutating()).toBe(0));
    };

    fireEvent.click(startButton());
    await settled(1);
    await screen.findByText(/start failed/);
    fireEvent.click(startButton());
    await settled(2);
    expect(ids[1]).toBe(ids[0]);

    await selectWorkflow(/^Second/, "Second");
    await selectWorkflow(/^First/, "First");
    fireEvent.click(startButton());
    await settled(3);
    expect(ids[2]).toBe(ids[0]);
    await screen.findByText(/start failed/);

    hold = true;
    fireEvent.click(startButton());
    await waitFor(() => expect(ids).toHaveLength(4));
    await waitFor(() => expect(release).toBeDefined());
    expect(ids[3]).toBe(ids[0]);
    expect(startButton().disabled).toBe(true);

    await selectWorkflow(/^Second/, "Second");
    await selectWorkflow(/^First/, "First");
    await waitFor(() => expect(startButton().disabled).toBe(true));
    expect(
      (screen.getByLabelText(messages.runInput) as HTMLInputElement).disabled,
    ).toBe(true);
    fireEvent.submit(startButton().closest("form")!);
    expect(ids).toHaveLength(4);

    fail = false;
    await act(async () => release?.());
    await screen.findByText('"Done"');
    await waitFor(() => expect(startButton().disabled).toBe(false));
    fireEvent.click(startButton());
    await waitFor(() => expect(ids).toHaveLength(5));
    expect(ids[4]).not.toBe(ids[0]);
  },
);

test.each([
  ["held", false],
  ["completed", true],
] as const)(
  "uses a confirmed start while the hidden memory refresh is %s",
  async (_, completeMemory) => {
    let started = false;
    let memoryReads = 0;
    let releaseMemory = () => {};
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
      listRuns: () =>
        started
          ? {
              runs: [
                { runId: "new-run", status: Status.SUCCEEDED },
                { runId: "old-run", status: Status.SUCCEEDED },
              ],
            }
          : { runs: [{ runId: "old-run", status: Status.SUCCEEDED }] },
      getRun: ({ runId }) => ({
        run: {
          runId,
          status: Status.SUCCEEDED,
          outputJson: JSON.stringify("result of " + runId),
        },
      }),
      listMemory: async () => {
        memoryReads += 1;
        if (memoryReads === 2 && !completeMemory) {
          await new Promise<void>((resolve) => {
            releaseMemory = resolve;
          });
        }
        return { memories: [{ revision: 1, markdown: "Notes" }] };
      },
      startRun: () => {
        started = true;
        return { run: { runId: "new-run", status: Status.SUCCEEDED } };
      },
    });
    await screen.findByText('"result of old-run"', { selector: "pre" });
    tab(messages.memory);
    await screen.findByDisplayValue("Notes");
    tab(messages.runs);
    const start = screen.getByRole("button", {
      name: messages.start,
    }) as HTMLButtonElement;
    try {
      await act(async () => {
        fireEvent.click(start);
      });
      await screen.findByText('"result of new-run"', { selector: "pre" });
      await waitFor(() => expect(memoryReads).toBe(2));
      expect(start.disabled).toBe(false);
    } finally {
      releaseMemory();
    }
  },
);

test.each(["wide", "compact"])(
  "keeps the selected run and its event draft when a delayed start finishes on a %s viewport",
  async (viewport) => {
    if (viewport === "compact")
      stubMatchMedia((query) => query.includes("max-width: 900px"));
    let runs: { runId: string; status: Status }[] = [
      { runId: "run-first", status: Status.WAITING },
      { runId: "run-second", status: Status.WAITING },
    ];
    let release: (() => void) | undefined;
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({
        workflows: [savedWorkflow("one", "Check")],
      }),
      listRuns: () => ({ runs }),
      getRun: ({ runId }) => ({
        run: {
          runId,
          status: Status.WAITING,
          steps: [
            {
              stepId: "wait",
              kind: Kind.EVENT,
              status: Status.WAITING,
              payloadJson: '{"event":"build"}',
            },
          ],
        },
      }),
      startRun: async () => {
        await new Promise<void>((resolve) => {
          release = resolve;
        });
        return { run: { runId: "run-third", status: Status.RUNNING } };
      },
    });
    await screen.findByText("run-first", { selector: "code" });
    fireEvent.click(screen.getByRole("button", { name: messages.start }));
    await waitFor(() => expect(release).toBeDefined());
    const picker = () =>
      screen.getByLabelText(messages.runs) as HTMLSelectElement;
    const choices = () =>
      document.querySelector("aside.choices") as HTMLElement;
    if (viewport === "compact")
      fireEvent.change(picker(), { target: { value: "run-second" } });
    else fireEvent.click(within(choices()).getByText("n-second"));
    await screen.findByText("run-second", { selector: "code" });
    const timeline = () =>
      screen
        .getByRole("heading", { name: messages.timeline })
        .closest("section") as HTMLElement;
    const draft = '{"ok":true}';
    fireEvent.change(within(timeline()).getByLabelText(messages.eventInput), {
      target: { value: draft },
    });
    runs = [
      { runId: "run-third", status: Status.RUNNING },
      { runId: "run-first", status: Status.WAITING },
      { runId: "run-second", status: Status.WAITING },
    ];
    await act(async () => release?.());
    await waitFor(() =>
      expect(
        viewport === "compact"
          ? picker().options.length
          : within(choices()).getAllByRole("button").length,
      ).toBe(3),
    );
    if (viewport === "compact") expect(picker().value).toBe("run-second");
    else
      expect(
        within(choices())
          .getByText("n-second")
          .closest("button")
          ?.getAttribute("aria-current"),
      ).toBe("true");
    expect(
      within(timeline()).getByText("run-second", { selector: "code" }),
    ).toBeTruthy();
    expect(
      (
        within(timeline()).getByLabelText(
          messages.eventInput,
        ) as HTMLInputElement
      ).value,
    ).toBe(draft);
    if (viewport === "compact")
      fireEvent.change(picker(), { target: { value: "run-second" } });
    else fireEvent.click(within(choices()).getByText("n-second"));
    expect(
      (
        within(timeline()).getByLabelText(
          messages.eventInput,
        ) as HTMLInputElement
      ).value,
    ).toBe(draft);
  },
);

test("keeps a session ID as text when the run lacks its organization", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "Check")] }),
    listRuns: () => ({ runs: [{ runId: "run", status: Status.PAUSED }] }),
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.PAUSED,
        steps: [
          {
            stepId: "review",
            kind: Kind.AGENT,
            status: Status.PAUSED,
            attempts: [{ attemptId: "attempt", sessionId: "session" }],
          },
        ],
      },
    }),
  });
  expect((await screen.findByText("session")).tagName).toBe("CODE");
  expect(screen.queryByText(/Open conversation/)).toBeNull();
});

test("updates an open attempt duration while unchanged polls keep the run waiting", async () => {
  rs.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
  try {
    const startedAt = 1_700_000_000_000;
    rs.setSystemTime(startedAt + 449);
    let calls = 0;
    mount(<Timeline runId="run" />, {
      getRun: () => {
        calls += 1;
        return {
          run: {
            organizationId: "org",
            runId: "run",
            status: Status.WAITING,
            steps: [
              {
                stepId: "approval",
                name: "Release",
                kind: Kind.APPROVAL,
                status: Status.WAITING,
                attempts: [
                  {
                    attemptId: "attempt",
                    startedAt: timestampFromMs(startedAt),
                  },
                ],
              },
            ],
          },
        };
      },
    });
    await screen.findByText("Release");
    expect(calls).toBe(1);
    expect(document.querySelector(".attempt small")?.textContent).toContain(
      "449 ms",
    );

    await act(async () => {
      rs.advanceTimersByTime(2500);
    });
    await waitFor(() => expect(calls).toBe(2));
    await act(async () => {
      rs.advanceTimersByTime(2500);
    });
    await waitFor(() => expect(calls).toBe(3));
    expect(document.querySelector(".attempt small")?.textContent).toContain(
      "5,449 ms",
    );

    cleanup();
    expect(rs.getTimerCount()).toBe(0);
  } finally {
    cleanup();
    rs.useRealTimers();
  }
});

test("distinguishes step times in the repeated hour at daylight saving rollback", async () => {
  const previousTimeZone = process.env.TZ;
  const wakeEdt = timestampFromMs(Date.parse("2026-11-01T05:35:00Z"));
  const wakeEst = timestampFromMs(Date.parse("2026-11-01T06:35:00Z"));
  const attemptEdt = timestampFromMs(Date.parse("2026-11-01T05:50:00Z"));
  const attemptEst = timestampFromMs(Date.parse("2026-11-01T06:05:00Z"));
  const renderScenario = () =>
    mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
      listRuns: () => ({
        runs: [{ runId: "run", status: Status.WAITING }],
      }),
      getRun: () => ({
        run: {
          organizationId: "studio",
          runId: "run",
          status: Status.WAITING,
          steps: [
            {
              stepId: "first",
              name: "First",
              kind: Kind.SLEEP,
              status: Status.WAITING,
              wakeAt: wakeEdt,
              attempts: [{ attemptId: "attempt-edt", startedAt: attemptEdt }],
            },
            {
              stepId: "second",
              name: "Second",
              kind: Kind.SLEEP,
              status: Status.WAITING,
              wakeAt: wakeEst,
              attempts: [{ attemptId: "attempt-est", startedAt: attemptEst }],
            },
          ],
        },
      }),
    });
  const stepTimes = (article: HTMLElement) => ({
    wake: article.querySelector("small time")?.textContent ?? "",
    attempt: article.querySelector(".attempt time")?.textContent ?? "",
  });
  try {
    process.env.TZ = "America/New_York";
    renderScenario();
    const first = await screen.findByRole("article", { name: /First/ });
    const second = await screen.findByRole("article", { name: /Second/ });
    const firstTimes = stepTimes(first);
    const secondTimes = stepTimes(second);
    // 05:50 UTC is 1:50 AM EDT and 06:05 UTC is 1:05 AM EST.
    expect(firstTimes.attempt).toContain("1:50:00 AM");
    expect(firstTimes.attempt).toContain("EDT");
    expect(secondTimes.attempt).toContain("1:05:00 AM");
    expect(secondTimes.attempt).toContain("EST");
    // 05:35 UTC and 06:35 UTC both show 1:35 AM locally.
    expect(firstTimes.wake).toContain("1:35:00 AM");
    expect(firstTimes.wake).toContain("EDT");
    expect(secondTimes.wake).toContain("1:35:00 AM");
    expect(secondTimes.wake).toContain("EST");
    expect(firstTimes.wake).not.toBe(secondTimes.wake);

    cleanup();
    process.env.TZ = "UTC";
    renderScenario();
    const utcFirst = await screen.findByRole("article", { name: /First/ });
    const utcSecond = await screen.findByRole("article", { name: /Second/ });
    const utcFirstTimes = stepTimes(utcFirst);
    const utcSecondTimes = stepTimes(utcSecond);
    expect(utcFirstTimes.attempt).toContain("5:50:00 AM");
    expect(utcSecondTimes.attempt).toContain("6:05:00 AM");
    expect(utcFirstTimes.wake).toContain("5:35:00 AM");
    expect(utcSecondTimes.wake).toContain("6:35:00 AM");
    expect(utcFirstTimes.wake).not.toBe(utcSecondTimes.wake);
  } finally {
    cleanup();
    if (previousTimeZone === undefined) delete process.env.TZ;
    else process.env.TZ = previousTimeZone;
  }
});

test("retries only the paused instance of a repeated step, retaining its attempts and grouping siblings", async () => {
  let request: InterveneRequest | undefined;
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        organizationId: "org",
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
  expect(
    screen
      .getByRole("link", { name: /^Open conversation/ })
      .getAttribute("href"),
  ).toBe("/orgs/org/sandcrew/sessions/session");
  fireEvent.click(
    screen.getByRole("button", { name: /^Retry 3 Check Command Paused$/ }),
  );
  await waitFor(() =>
    expect(request).toMatchObject({
      action: Action.RETRY,
      runId: "run",
      stepId: "second",
    }),
  );
});

test("names repeated approval controls and step articles for their step", async () => {
  const actions: InterveneRequest[] = [];
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "review",
            kind: Kind.APPROVAL,
            name: "Review plan",
            status: Status.WAITING,
            payloadJson: '{"prompt":"Ship the release?"}',
          },
          {
            stepId: "deploy",
            kind: Kind.APPROVAL,
            name: "Deploy build",
            status: Status.WAITING,
            payloadJson: '{"prompt":"Publish to production?"}',
          },
        ],
      },
    }),
    intervene: (r) => {
      actions.push(r);
      return {};
    },
  });
  const review = await screen.findByRole("article", {
    name: /^1 Review plan Approval Waiting$/,
  });
  const deploy = screen.getByRole("article", {
    name: /^2 Deploy build Approval Waiting$/,
  });
  const approveDeploy = within(deploy).getByRole("button", {
    name: /^Approve 2 Deploy build Approval Waiting$/,
  });
  const description = approveDeploy.getAttribute("aria-describedby");
  expect(description).toBeTruthy();
  expect(document.getElementById(description!)?.textContent).toContain(
    "Publish to production?",
  );
  expect(screen.queryAllByRole("button", { name: /^Approve$/ })).toHaveLength(
    0,
  );
  expect(screen.queryAllByRole("button", { name: /^Reject$/ })).toHaveLength(0);
  fireEvent.click(approveDeploy);
  await waitFor(() =>
    expect(actions[0]).toMatchObject({
      action: Action.APPROVE,
      stepId: "deploy",
    }),
  );
  fireEvent.click(
    within(review).getByRole("button", {
      name: /^Reject 1 Review plan Approval Waiting$/,
    }),
  );
  await waitFor(() =>
    expect(actions[1]).toMatchObject({
      action: Action.REJECT,
      stepId: "review",
    }),
  );
});

test("names the run input and repeated event inputs for their control and step", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [savedWorkflow("one", "Check")],
    }),
    listRuns: () => ({
      runs: [{ runId: "run", status: Status.WAITING }],
    }),
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "first",
            kind: Kind.EVENT,
            name: "Wait",
            status: Status.WAITING,
            payloadJson: '{"event":"release"}',
          },
          {
            stepId: "second",
            kind: Kind.EVENT,
            name: "Wait",
            status: Status.WAITING,
            payloadJson: '{"event":"release"}',
          },
        ],
      },
    }),
  });
  const runInput = await screen.findByRole("textbox", {
    name: messages.runInput,
  });
  const first = await screen.findByRole("textbox", {
    name: `${messages.eventInput} 1 Wait Event Waiting`,
  });
  const second = screen.getByRole("textbox", {
    name: `${messages.eventInput} 2 Wait Event Waiting`,
  });
  expect(new Set([runInput, first, second]).size).toBe(3);
  expect(screen.getAllByRole("textbox")).toHaveLength(3);
});

test("names historical conversation links by step and attempt", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        organizationId: "pinned",
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "agent",
            kind: Kind.AGENT,
            name: "Inspect",
            status: Status.SUCCEEDED,
            attempts: [
              { attemptId: "first", sessionId: "synthetic-session-031" },
              { attemptId: "second", sessionId: "synthetic-session-032" },
            ],
          },
          {
            stepId: "approval",
            kind: Kind.APPROVAL,
            name: "Approve release",
            status: Status.WAITING,
          },
          {
            stepId: "event",
            kind: Kind.EVENT,
            name: "Release event",
            status: Status.WAITING,
          },
        ],
      },
    }),
  });
  const agent = await screen.findByRole("article", {
    name: /^1 Inspect Agent Succeeded$/,
  });
  fireEvent.click(agent.querySelector("summary")!);
  expect(screen.getAllByRole("link")).toHaveLength(2);
  const first = screen.getByRole("link", {
    name: /^Open conversation 1 Inspect Agent Succeeded Attempt 1$/,
  });
  const second = screen.getByRole("link", {
    name: /^Open conversation 1 Inspect Agent Succeeded Attempt 2$/,
  });
  expect(first.getAttribute("href")).toBe(
    "/orgs/pinned/sandcrew/sessions/synthetic-session-031",
  );
  expect(second.getAttribute("href")).toBe(
    "/orgs/pinned/sandcrew/sessions/synthetic-session-032",
  );
  expect(
    within(agent)
      .getAllByRole("link")
      .map((link) => link.getAttribute("href")),
  ).toEqual([
    "/orgs/pinned/sandcrew/sessions/synthetic-session-031",
    "/orgs/pinned/sandcrew/sessions/synthetic-session-032",
  ]);
});

test("checks a queued approval against its original run after switching workflows", async () => {
  const requests: InterveneRequest[] = [];
  const reads: string[] = [];
  let payloadJson = '"first"';
  const client = mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [
        savedWorkflow("one", "First"),
        savedWorkflow("two", "Second"),
      ],
    }),
    listRuns: ({ workflowId }) => ({
      runs: [{ runId: workflowId, status: Status.WAITING }],
    }),
    getRun: ({ runId }) => {
      reads.push(runId);
      return {
        run: {
          runId,
          status: Status.WAITING,
          steps: [
            {
              stepId: "gate",
              kind: Kind.APPROVAL,
              status: Status.WAITING,
              payloadJson,
            },
          ],
        },
      };
    },
    intervene: (request) => {
      requests.push(request);
      return {};
    },
  });
  const approve = await screen.findByRole("button", { name: /^Approve/ });
  try {
    fireEvent(window, new Event("offline"));
    fireEvent.click(approve);
    await screen.findByText(messages.requestQueued);
    fireEvent.click(screen.getByRole("button", { name: /^Second/ }));
    await screen.findByRole("heading", { name: "Second" });
    expect(screen.queryByText(messages.requestQueued)).toBeNull();
    reads.length = 0;
    payloadJson = '"replacement"';
  } finally {
    fireEvent(window, new Event("online"));
  }
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect(reads).toContain("one");
  expect(requests).toHaveLength(0);
});

test("keeps a pending decision locked after switching to another run and back", async () => {
  const actions: InterveneRequest[] = [];
  let release: (() => void) | undefined;
  const waitingRun = (runId: string) => ({
    organizationId: "org",
    runId,
    status: Status.WAITING,
    steps: [
      {
        stepId: "gate",
        kind: Kind.APPROVAL,
        name: `Gate ${runId}`,
        status: Status.WAITING,
      },
    ],
  });
  const client = mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
    listRuns: () => ({
      runs: [
        { runId: "first", status: Status.WAITING },
        { runId: "second", status: Status.WAITING },
      ],
    }),
    getRun: ({ runId }) => ({ run: waitingRun(runId) }),
    intervene: async (request) => {
      actions.push(request);
      await new Promise<void>((resolve) => {
        release = resolve;
      });
      return {};
    },
  });
  await screen.findByText("Gate first");
  fireEvent.click(
    screen.getByRole("button", {
      name: /^Approve 1 Gate first Approval Waiting$/,
    }),
  );
  await waitFor(() => expect(actions).toHaveLength(1));
  expect(actions[0]).toMatchObject({
    runId: "first",
    action: Action.APPROVE,
    stepId: "gate",
  });

  const choices = document.querySelector(".choices") as HTMLElement;
  fireEvent.click(within(choices).getByRole("button", { name: /second/ }));
  await screen.findByText("Gate second");
  fireEvent.click(within(choices).getByRole("button", { name: /first/ }));
  await screen.findByText("Gate first");

  const reject = screen.getByRole("button", {
    name: /^Reject 1 Gate first Approval Waiting$/,
  }) as HTMLButtonElement;
  expect(reject.disabled).toBe(true);
  fireEvent.click(reject);
  await act(async () => {});
  expect(actions).toHaveLength(1);

  release?.();
  await waitFor(() => expect(client.isMutating()).toBe(0));
  await waitFor(() =>
    expect(
      (
        screen.getByRole("button", {
          name: /^Reject 1 Gate first Approval Waiting$/,
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(false),
  );
});

test("keeps pending cancellation locked after switching to another run and back", async () => {
  const actions: InterveneRequest[] = [];
  let release: (() => void) | undefined;
  const waitingRun = (runId: string) => ({
    organizationId: "org",
    runId,
    status: Status.WAITING,
    steps: [
      {
        stepId: "gate",
        kind: Kind.APPROVAL,
        name: `Gate ${runId}`,
        status: Status.WAITING,
      },
    ],
  });
  const client = mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
    listRuns: () => ({
      runs: [
        { runId: "first", status: Status.WAITING },
        { runId: "second", status: Status.WAITING },
      ],
    }),
    getRun: ({ runId }) => ({ run: waitingRun(runId) }),
    intervene: async (request) => {
      actions.push(request);
      await new Promise<void>((resolve) => {
        release = resolve;
      });
      return {};
    },
  });
  await screen.findByText("Gate first");
  fireEvent.click(
    screen.getByRole("button", {
      name: /^Approve 1 Gate first Approval Waiting$/,
    }),
  );
  await waitFor(() => expect(actions).toHaveLength(1));

  const choices = document.querySelector(".choices") as HTMLElement;
  fireEvent.click(within(choices).getByRole("button", { name: /second/ }));
  await screen.findByText("Gate second");
  fireEvent.click(within(choices).getByRole("button", { name: /first/ }));
  await screen.findByText("Gate first");

  const cancel = screen.getByRole("button", {
    name: messages.cancel,
  }) as HTMLButtonElement;
  expect(cancel.disabled).toBe(true);
  fireEvent.click(cancel);
  await act(async () => {});
  expect(screen.queryByRole("alertdialog")).toBeNull();
  expect(actions).toHaveLength(1);

  release?.();
  await waitFor(() => expect(client.isMutating()).toBe(0));
  await waitFor(() =>
    expect(
      (
        screen.getByRole("button", {
          name: messages.cancel,
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(false),
  );
  fireEvent.click(screen.getByRole("button", { name: messages.cancel }));
  const dialog = await screen.findByRole("alertdialog", {
    name: messages.cancel,
  });
  expect(
    (
      within(dialog).getByRole("button", {
        name: messages.cancel,
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(false);
  fireEvent.click(within(dialog).getByRole("button", { name: messages.close }));
});

test("restores focus after Escape and a rejected cancellation of a waiting run", async () => {
  const actions: InterveneRequest[] = [];
  let rejectCancel: ((error: unknown) => void) | undefined;
  mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
    listRuns: () => ({ runs: [{ runId: "run", status: Status.WAITING }] }),
    getRun: () => ({
      run: {
        organizationId: "org",
        runId: "run",
        status: Status.WAITING,
      },
    }),
    intervene: async (request) => {
      actions.push(request);
      await new Promise<void>((_, reject) => {
        rejectCancel = reject;
      });
      return {};
    },
  });
  const trigger = await screen.findByRole("button", { name: messages.cancel });
  trigger.focus();
  fireEvent.click(trigger);

  const dialog = await screen.findByRole("alertdialog", {
    name: messages.cancel,
  });
  const close = within(dialog).getByRole("button", { name: messages.close });
  await waitFor(() => expect(document.activeElement).toBe(close));
  await act(async () => {
    fireEvent.keyDown(close, { key: "Escape" });
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(trigger));

  trigger.focus();
  fireEvent.click(trigger);
  const reopened = await screen.findByRole("alertdialog", {
    name: messages.cancel,
  });
  await waitFor(() =>
    expect(document.activeElement).toBe(
      within(reopened).getByRole("button", { name: messages.close }),
    ),
  );
  const confirm = within(reopened).getByRole("button", {
    name: messages.cancel,
  }) as HTMLButtonElement;
  confirm.focus();
  expect(document.activeElement).toBe(confirm);
  await act(async () => {
    fireEvent.keyDown(confirm, { key: "Enter" });
    fireEvent.click(confirm);
  });
  await waitFor(() => expect(actions).toHaveLength(1));
  await waitFor(() => expect(trigger.hasAttribute("disabled")).toBe(true));

  await act(async () => {
    rejectCancel?.(new ConnectError("cancel failed", Code.Internal));
  });
  const error = await screen.findByRole("alert");
  expect(error.textContent).toContain("cancel failed");
  const errorArea = error.closest("div[tabindex='-1']");
  expect(errorArea).not.toBeNull();
  expect(document.activeElement).toBe(errorArea);
  await waitFor(() => expect(trigger.hasAttribute("disabled")).toBe(false));
});

test("moves focus to the updated timeline when the cancel prompt becomes obsolete", async () => {
  let completed = false;
  const client = mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
    listRuns: () => ({
      runs: [
        {
          runId: "run",
          status: completed ? Status.SUCCEEDED : Status.WAITING,
        },
      ],
    }),
    getRun: () => ({
      run: {
        organizationId: "org",
        runId: "run",
        status: completed ? Status.SUCCEEDED : Status.WAITING,
      },
    }),
  });
  const trigger = await screen.findByRole("button", { name: messages.cancel });
  trigger.focus();
  fireEvent.click(trigger);
  const dialog = await screen.findByRole("alertdialog", {
    name: messages.cancel,
  });
  await waitFor(() =>
    expect(document.activeElement).toBe(
      within(dialog).getByRole("button", { name: messages.close }),
    ),
  );

  completed = true;
  await act(async () => {
    await client.invalidateQueries();
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(screen.queryByRole("button", { name: messages.cancel })).toBeNull();
  const timeline = screen.getByRole("region", { name: messages.timeline });
  await waitFor(() => expect(document.activeElement).toBe(timeline));
});

test("names retry controls for each repeated paused step", async () => {
  const actions: InterveneRequest[] = [];
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.PAUSED,
        steps: [
          {
            stepId: "first",
            kind: Kind.COMMAND,
            name: "Check",
            status: Status.PAUSED,
          },
          {
            stepId: "second",
            kind: Kind.COMMAND,
            name: "Check",
            status: Status.PAUSED,
          },
        ],
      },
    }),
    intervene: (r) => {
      actions.push(r);
      return {};
    },
  });
  const first = await screen.findByRole("article", {
    name: /^1 Check Command Paused$/,
  });
  const second = screen.getByRole("article", {
    name: /^2 Check Command Paused$/,
  });
  expect(
    within(first).getByRole("button", {
      name: /^Retry 1 Check Command Paused$/,
    }),
  ).toBeTruthy();
  fireEvent.click(
    within(second).getByRole("button", {
      name: /^Retry 2 Check Command Paused$/,
    }),
  );
  await waitFor(() =>
    expect(actions[0]).toMatchObject({
      action: Action.RETRY,
      stepId: "second",
    }),
  );
});

test("keeps interleaved operations of one parallel group in a single section", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.RUNNING,
        steps: [
          {
            stepId: "manager",
            kind: Kind.MANAGER,
            name: "Plan",
            status: Status.SUCCEEDED,
          },
          {
            stepId: "first-a",
            name: "First A",
            kind: Kind.COMMAND,
            status: Status.SUCCEEDED,
            parentId: "manager",
            groupId: "manager/first",
          },
          {
            stepId: "second",
            name: "Second",
            kind: Kind.COMMAND,
            status: Status.SUCCEEDED,
            parentId: "manager",
            groupId: "manager/second",
          },
          {
            stepId: "first-b",
            name: "First B",
            kind: Kind.COMMAND,
            status: Status.SUCCEEDED,
            parentId: "manager",
            groupId: "manager/first",
          },
        ],
      },
    }),
  });
  const summaries = await screen.findAllByText(/^Parallel group/);
  expect(summaries).toHaveLength(2);
  const first = summaries[0].closest("details");
  const second = summaries[1].closest("details");
  expect(first).not.toBeNull();
  expect(second).not.toBeNull();
  expect(within(first!).getByText("First A")).toBeTruthy();
  expect(within(first!).getByText("First B")).toBeTruthy();
  expect(within(first!).queryByText("Second")).toBeNull();
  expect(within(second!).getByText("Second")).toBeTruthy();
});

test("announces a repeated failure once across the run, steps and attempts", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.PAUSED,
        error: "runner quota exceeded",
        steps: [
          {
            stepId: "first",
            name: "First",
            kind: Kind.COMMAND,
            status: Status.PAUSED,
            error: "runner quota exceeded",
            attempts: [
              { attemptId: "first-1", error: "runner quota exceeded" },
            ],
          },
          {
            stepId: "second",
            name: "Second",
            kind: Kind.COMMAND,
            status: Status.PAUSED,
            error: "runner quota exceeded",
            attempts: [
              { attemptId: "second-1", error: "runner quota exceeded" },
            ],
          },
        ],
      },
    }),
  });
  await screen.findByText("First");
  const alerts = screen.getAllByRole("alert");
  expect(alerts).toHaveLength(1);
  expect(alerts[0].textContent).toBe("runner quota exceeded");
  const failures = screen.getAllByText("runner quota exceeded");
  expect(failures).toHaveLength(5);
  expect(
    failures.filter((failure) => failure.getAttribute("role") === "alert"),
  ).toHaveLength(1);
});

test("announces a timed out command once and keeps its resolved history out of alerts", async () => {
  rs.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
  try {
    const reason = "command timed out";
    const resolution = '{"exitCode":0,"stdout":"verified","stderr":""}';
    let reads = 0;
    mount(<Timeline runId="run" />, {
      getRun: () => {
        reads += 1;
        if (reads === 1)
          return {
            run: {
              organizationId: "studio",
              runId: "run",
              status: Status.RUNNING,
              steps: [
                {
                  stepId: "build",
                  kind: Kind.COMMAND,
                  name: "Build",
                  status: Status.RUNNING,
                  attempts: [{ attemptId: "build-1" }],
                },
              ],
            },
          };
        if (reads === 2)
          return {
            run: {
              organizationId: "studio",
              runId: "run",
              status: Status.PAUSED,
              error: reason,
              steps: [
                {
                  stepId: "build",
                  kind: Kind.COMMAND,
                  name: "Build",
                  status: Status.PAUSED,
                  error: reason,
                  attempts: [{ attemptId: "build-1", error: reason }],
                },
              ],
            },
          };
        return {
          run: {
            organizationId: "studio",
            runId: "run",
            status: Status.RUNNING,
            steps: [
              {
                stepId: "build",
                kind: Kind.COMMAND,
                name: "Build",
                status: Status.SUCCEEDED,
                resultJson: resolution,
                attempts: [
                  { attemptId: "build-1", error: reason },
                  {
                    attemptId: "build-2",
                    manual: true,
                    outputJson: resolution,
                  },
                ],
              },
            ],
          },
        };
      },
    });
    await screen.findByRole("article", {
      name: /^1 Build Command Running$/,
    });
    expect(reads).toBe(1);

    await act(async () => {
      rs.advanceTimersByTime(2500);
    });
    await waitFor(() => expect(reads).toBe(2));
    await screen.findByRole("article", { name: /^1 Build Command Paused$/ });
    const alerts = screen.getAllByRole("alert");
    expect(alerts).toHaveLength(1);
    expect(alerts[0].textContent).toBe(reason);
    const copies = screen.getAllByText(reason);
    expect(copies).toHaveLength(3);
    expect(
      copies.filter((copy) => copy.getAttribute("role") === "alert"),
    ).toHaveLength(1);

    await act(async () => {
      rs.advanceTimersByTime(2500);
    });
    await waitFor(() => expect(reads).toBe(3));
    const article = await screen.findByRole("article", {
      name: /^1 Build Command Succeeded$/,
    });
    const details = article.querySelector("details");
    expect(details?.open).toBe(false);
    fireEvent.click(article.querySelector("summary")!);
    expect(details?.open).toBe(true);
    expect(screen.queryAllByRole("alert")).toHaveLength(0);
    const history = within(article).getByText(reason);
    expect(history.getAttribute("role")).not.toBe("alert");
  } finally {
    cleanup();
    rs.useRealTimers();
  }
});

test("shows the entire proposed batch before approval and sends JSON only to the requested event", async () => {
  const actions: InterveneRequest[] = [];
  mount(<Timeline runId="run" />, {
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
  fireEvent.click(
    screen.getByRole("button", { name: /^Approve 1 Approval Waiting$/ }),
  );
  await waitFor(() =>
    expect(actions[0]).toMatchObject({ action: Action.APPROVE, stepId: "a" }),
  );
  enter(messages.eventInput, "invalid");
  const send = screen.getByRole("button", { name: messages.send });
  expect(send.hasAttribute("disabled")).toBe(true);
  enter(messages.eventInput, '{"ok":true}');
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

test("returns focus to the failed step action and keeps its error alert", async () => {
  let finish: (() => void) | undefined;
  const steps = [
    ...Array.from({ length: 18 }, (_, index) => ({
      stepId: `step-${index + 1}`,
      name: `Step ${index + 1}`,
      kind: Kind.COMMAND,
      status: Status.SUCCEEDED,
    })),
    {
      stepId: "event",
      name: "Wait for event",
      kind: Kind.EVENT,
      status: Status.WAITING,
      payloadJson: '{"event":"build"}',
    },
  ];
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.WAITING,
        steps,
      },
    }),
    intervene: async () => {
      await new Promise<void>((resolve) => {
        finish = resolve;
      });
      throw new ConnectError("event delivery failed", Code.Internal);
    },
  });
  const article = await screen.findByRole("article", {
    name: /^19 Wait for event Event Waiting$/,
  });
  enter(messages.eventInput, '{"ok":true}');
  const send = within(article).getByRole("button", {
    name: messages.send,
  }) as HTMLButtonElement;
  await waitFor(() => expect(send.disabled).toBe(false));
  const scrolled: { target: Element; options?: ScrollIntoViewOptions }[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (
    options?: ScrollIntoViewOptions,
  ) {
    scrolled.push({ target: this, options });
  };
  const restoreBody = makeBodyFocusable();
  try {
    send.focus();
    fireEvent.click(send);
    await waitFor(() => expect(finish).toBeDefined());
    await waitFor(() => expect(send.disabled).toBe(true));
    // Model the browser leaving disabled Send event and dropping focus to the body.
    document.body.focus();
    expect(document.activeElement).toBe(document.body);

    await act(async () => finish?.());

    const error = await screen.findByRole("alert");
    expect(error.textContent).toContain("event delivery failed");
    await waitFor(() => expect(send.disabled).toBe(false));
    await waitFor(() => expect(document.activeElement).toBe(send));
    expect(scrolled).toContainEqual({
      target: send,
      options: { block: "nearest" },
    });
  } finally {
    Element.prototype.scrollIntoView = original;
    restoreBody();
  }
});

test("returns focus to the approval control after a failed intervention", async () => {
  let rejectRequest: ((error: unknown) => void) | undefined;
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        organizationId: "org",
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "gate",
            kind: Kind.APPROVAL,
            name: "Gate",
            status: Status.WAITING,
          },
          {
            stepId: "deploy",
            kind: Kind.APPROVAL,
            name: "Deploy",
            status: Status.WAITING,
          },
        ],
      },
    }),
    intervene: async (request) => {
      expect(request).toMatchObject({
        action: Action.APPROVE,
        stepId: "gate",
      });
      await new Promise<void>((_, reject) => {
        rejectRequest = reject;
      });
      return {};
    },
  });
  const approve = (await screen.findByRole("button", {
    name: /^Approve 1 Gate Approval Waiting$/,
  })) as HTMLButtonElement;
  const reject = screen.getByRole("button", {
    name: /^Reject 1 Gate Approval Waiting$/,
  });
  const restoreBody = makeBodyFocusable();
  try {
    approve.focus();
    fireEvent.keyDown(approve, { key: "Enter" });
    fireEvent.click(approve);
    await waitFor(() => expect(approve.disabled).toBe(true));
    await waitFor(() => expect(rejectRequest).toBeDefined());
    // Model the browser leaving disabled Approve and dropping focus to the body.
    document.body.focus();
    expect(document.activeElement).toBe(document.body);

    await act(async () => {
      rejectRequest?.(new ConnectError("approval failed", Code.Internal));
    });

    const error = await screen.findByRole("alert");
    expect(error.textContent).toContain("approval failed");
    await waitFor(() => expect(approve.disabled).toBe(false));
    await waitFor(() => expect(document.activeElement).toBe(approve));
    expect(document.activeElement).not.toBe(reject);
    expect(document.activeElement).not.toBe(document.body);
  } finally {
    restoreBody();
  }
});

test.each([
  ["approval", Action.APPROVE, messages.approve],
  ["rejection", Action.REJECT, messages.reject],
] as const)(
  "returns focus to the completed step summary after a successful %s",
  async (_, action, label) => {
    let finished: (() => void) | undefined;
    let accepted = false;
    const currentRun = () => ({
      organizationId: "org",
      runId: "run",
      status: Status.WAITING,
      steps: [
        {
          stepId: "gate",
          kind: Kind.APPROVAL,
          name: "Gate",
          status: accepted ? Status.SUCCEEDED : Status.WAITING,
        },
        {
          stepId: "deploy",
          kind: Kind.APPROVAL,
          name: "Deploy",
          status: Status.WAITING,
        },
      ],
    });
    mount(<Timeline runId="run" />, {
      getRun: () => ({ run: currentRun() }),
      intervene: async (request) => {
        expect(request).toMatchObject({ action, stepId: "gate" });
        await new Promise<void>((resolve) => {
          finished = resolve;
        });
        accepted = true;
        return { run: currentRun() };
      },
    });
    const article = await screen.findByRole("article", {
      name: /^1 Gate Approval Waiting$/,
    });
    const summary = article.querySelector("summary");
    expect(summary).not.toBeNull();
    const trigger = within(article).getByRole("button", {
      name: new RegExp(`^${label} 1 Gate Approval Waiting$`),
    }) as HTMLButtonElement;
    const restoreBody = makeBodyFocusable();
    try {
      trigger.focus();
      fireEvent.keyDown(trigger, { key: "Enter" });
      fireEvent.click(trigger);
      await waitFor(() => expect(trigger.disabled).toBe(true));
      await waitFor(() => expect(finished).toBeDefined());
      document.body.focus();
      expect(document.activeElement).toBe(document.body);

      await act(async () => finished?.());

      await waitFor(() =>
        expect(within(article).queryByRole("button")).toBeNull(),
      );
      await waitFor(() => expect(document.activeElement).toBe(summary));
    } finally {
      restoreBody();
    }
  },
);

test("returns focus to the completed step summary after a successful event delivery", async () => {
  let finished: (() => void) | undefined;
  let delivered = false;
  const currentRun = () => ({
    organizationId: "org",
    runId: "run",
    status: Status.WAITING,
    steps: [
      {
        stepId: "wait",
        kind: Kind.EVENT,
        name: "Wait",
        status: delivered ? Status.SUCCEEDED : Status.WAITING,
        payloadJson: delivered ? undefined : '{"event":"release"}',
      },
      {
        stepId: "deploy",
        kind: Kind.APPROVAL,
        name: "Deploy",
        status: Status.WAITING,
      },
    ],
  });
  mount(<Timeline runId="run" />, {
    getRun: () => ({ run: currentRun() }),
    intervene: async (request) => {
      expect(request).toMatchObject({
        action: Action.EVENT,
        stepId: "wait",
        valueJson: '{"ok":true}',
      });
      await new Promise<void>((resolve) => {
        finished = resolve;
      });
      delivered = true;
      return { run: currentRun() };
    },
  });
  const article = await screen.findByRole("article", {
    name: /^1 Wait Event Waiting$/,
  });
  const summary = article.querySelector("summary");
  expect(summary).not.toBeNull();
  fireEvent.change(within(article).getByLabelText(messages.eventInput), {
    target: { value: '{"ok":true}' },
  });
  const send = within(article).getByRole("button", {
    name: messages.send,
  }) as HTMLButtonElement;
  await waitFor(() => expect(send.disabled).toBe(false));
  const restoreBody = makeBodyFocusable();
  try {
    send.focus();
    fireEvent.keyDown(send, { key: "Enter" });
    fireEvent.click(send);
    await waitFor(() => expect(send.disabled).toBe(true));
    await waitFor(() => expect(finished).toBeDefined());
    document.body.focus();
    expect(document.activeElement).toBe(document.body);

    await act(async () => finished?.());

    await waitFor(() =>
      expect(
        within(article).queryByRole("button", { name: messages.send }),
      ).toBeNull(),
    );
    await waitFor(() => expect(document.activeElement).toBe(summary));
  } finally {
    restoreBody();
  }
});

test("returns focus to the completed step summary after a successful retry", async () => {
  let finished: (() => void) | undefined;
  let restarted = false;
  const currentRun = () => ({
    organizationId: "org",
    runId: "run",
    status: restarted ? Status.RUNNING : Status.PAUSED,
    steps: [
      {
        stepId: "first",
        kind: Kind.COMMAND,
        name: "Check",
        status: restarted ? Status.RUNNING : Status.PAUSED,
      },
      {
        stepId: "second",
        kind: Kind.COMMAND,
        name: "Second",
        status: Status.PAUSED,
      },
    ],
  });
  mount(<Timeline runId="run" />, {
    getRun: () => ({ run: currentRun() }),
    intervene: async (request) => {
      expect(request).toMatchObject({ action: Action.RETRY, stepId: "first" });
      await new Promise<void>((resolve) => {
        finished = resolve;
      });
      restarted = true;
      return { run: currentRun() };
    },
  });
  const article = await screen.findByRole("article", {
    name: /^1 Check Command Paused$/,
  });
  const summary = article.querySelector("summary");
  expect(summary).not.toBeNull();
  const retry = within(article).getByRole("button", {
    name: /^Retry 1 Check Command Paused$/,
  }) as HTMLButtonElement;
  const restoreBody = makeBodyFocusable();
  try {
    retry.focus();
    fireEvent.keyDown(retry, { key: "Enter" });
    fireEvent.click(retry);
    await waitFor(() => expect(retry.disabled).toBe(true));
    await waitFor(() => expect(finished).toBeDefined());
    document.body.focus();
    expect(document.activeElement).toBe(document.body);

    await act(async () => finished?.());

    await waitFor(() =>
      expect(
        within(article).queryByRole("button", { name: /^Retry/ }),
      ).toBeNull(),
    );
    await waitFor(() => expect(document.activeElement).toBe(summary));
  } finally {
    restoreBody();
  }
});

test("focuses the visible step summary when a failed action's step details are collapsed", async () => {
  let rejectRequest: ((error: unknown) => void) | undefined;
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        organizationId: "org",
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "gate",
            kind: Kind.APPROVAL,
            name: "Gate",
            status: Status.WAITING,
          },
          {
            stepId: "deploy",
            kind: Kind.APPROVAL,
            name: "Deploy",
            status: Status.WAITING,
          },
        ],
      },
    }),
    intervene: async (request) => {
      expect(request).toMatchObject({
        action: Action.APPROVE,
        stepId: "gate",
      });
      await new Promise<void>((_, reject) => {
        rejectRequest = reject;
      });
      return {};
    },
  });
  const article = await screen.findByRole("article", {
    name: /^1 Gate Approval Waiting$/,
  });
  const summary = article.querySelector("summary");
  const details = article.querySelector("details");
  expect(summary).not.toBeNull();
  expect(details).not.toBeNull();
  const approve = screen.getByRole("button", {
    name: /^Approve 1 Gate Approval Waiting$/,
  }) as HTMLButtonElement;
  const restoreBody = makeBodyFocusable();
  try {
    approve.focus();
    fireEvent.click(approve);
    await waitFor(() => expect(approve.disabled).toBe(true));
    await waitFor(() => expect(rejectRequest).toBeDefined());
    // Model the browser leaving disabled Approve and dropping focus to the body.
    document.body.focus();
    fireEvent.click(summary!);
    expect(details?.open).toBe(false);

    await act(async () => {
      rejectRequest?.(new ConnectError("approval failed", Code.Internal));
    });

    const error = await screen.findByRole("alert");
    expect(error.textContent).toContain("approval failed");
    await waitFor(() => expect(approve.disabled).toBe(false));
    await waitFor(() => expect(document.activeElement).toBe(summary));
    expect(document.activeElement).not.toBe(approve);
    expect(document.activeElement).not.toBe(document.body);
  } finally {
    restoreBody();
  }
});

test("focuses the visible step summary when a failed manual result disclosure is collapsed", async () => {
  let rejectRequest: ((error: unknown) => void) | undefined;
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        organizationId: "org",
        runId: "run",
        status: Status.PAUSED,
        steps: [
          {
            stepId: "check",
            kind: Kind.COMMAND,
            name: "Check",
            status: Status.PAUSED,
          },
        ],
      },
    }),
    intervene: async (request) => {
      expect(request).toMatchObject({
        action: Action.RESOLVE,
        stepId: "check",
      });
      await new Promise<void>((_, reject) => {
        rejectRequest = reject;
      });
      return {};
    },
  });
  const article = await screen.findByRole("article", {
    name: /^1 Check Command Paused$/,
  });
  const summary = article.querySelector("summary");
  expect(summary).not.toBeNull();
  const resolveSummary = within(article).getByText(messages.resolve, {
    selector: "summary",
  });
  fireEvent.click(resolveSummary);
  const resolveDetails = resolveSummary.closest("details");
  expect(resolveDetails?.open).toBe(true);
  const resolve = within(article).getByRole("button", {
    name: messages.resolve,
  }) as HTMLButtonElement;
  const restoreBody = makeBodyFocusable();
  try {
    resolve.focus();
    fireEvent.click(resolve);
    await waitFor(() => expect(resolve.disabled).toBe(true));
    await waitFor(() => expect(rejectRequest).toBeDefined());
    document.body.focus();
    fireEvent.click(resolveSummary);
    expect(resolveDetails?.open).toBe(false);

    await act(async () => {
      rejectRequest?.(new ConnectError("result failed", Code.Internal));
    });

    const error = await screen.findByRole("alert");
    expect(error.textContent).toContain("result failed");
    await waitFor(() => expect(resolve.disabled).toBe(false));
    await waitFor(() => expect(document.activeElement).toBe(summary));
    expect(document.activeElement).not.toBe(resolve);
    expect(document.activeElement).not.toBe(document.body);
  } finally {
    restoreBody();
  }
});

test("focuses the action error when a failed step's summary is also hidden", async () => {
  let rejectRequest: ((error: unknown) => void) | undefined;
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        organizationId: "org",
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "plan",
            kind: Kind.COMMAND,
            name: "Plan",
            status: Status.SUCCEEDED,
          },
          {
            stepId: "gate",
            parentId: "plan",
            kind: Kind.APPROVAL,
            name: "Gate",
            status: Status.WAITING,
          },
        ],
      },
    }),
    intervene: async (request) => {
      expect(request).toMatchObject({
        action: Action.APPROVE,
        stepId: "gate",
      });
      await new Promise<void>((_, reject) => {
        rejectRequest = reject;
      });
      return {};
    },
  });
  const approve = (await screen.findByRole("button", {
    name: /^Approve 2 Gate Approval Waiting$/,
  })) as HTMLButtonElement;
  const childrenSummary = screen.getByText(`${messages.children} · 1`, {
    selector: "summary",
  });
  const childrenDetails = childrenSummary.closest("details");
  expect(childrenDetails).not.toBeNull();
  const restoreBody = makeBodyFocusable();
  try {
    approve.focus();
    fireEvent.click(approve);
    await waitFor(() => expect(approve.disabled).toBe(true));
    await waitFor(() => expect(rejectRequest).toBeDefined());
    document.body.focus();
    fireEvent.click(childrenSummary);
    expect(childrenDetails?.open).toBe(false);

    await act(async () => {
      rejectRequest?.(new ConnectError("approval failed", Code.Internal));
    });

    const error = await screen.findByRole("alert");
    expect(error.textContent).toContain("approval failed");
    const errorArea = error.closest("div[tabindex='-1']");
    expect(errorArea).not.toBeNull();
    await waitFor(() => expect(approve.disabled).toBe(false));
    await waitFor(() => expect(document.activeElement).toBe(errorArea));
    expect(document.activeElement).not.toBe(approve);
    expect(document.activeElement).not.toBe(document.body);
  } finally {
    restoreBody();
  }
});

test("moves focus to the surviving step summary when a poll closes the focused event step", async () => {
  rs.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
  try {
    let reads = 0;
    let actions = 0;
    let delivered = false;
    const run = () => ({
      organizationId: "org",
      runId: "run",
      status: delivered ? Status.SUCCEEDED : Status.WAITING,
      steps: [
        {
          stepId: "wait",
          kind: Kind.EVENT,
          name: "Wait",
          status: delivered ? Status.SUCCEEDED : Status.WAITING,
          payloadJson: delivered ? undefined : '{"event":"release"}',
        },
        {
          stepId: "deploy",
          kind: Kind.APPROVAL,
          name: "Deploy",
          status: delivered ? Status.SUCCEEDED : Status.WAITING,
        },
      ],
    });
    mount(<Timeline runId="run" />, {
      getRun: () => {
        reads += 1;
        return { run: run() };
      },
      intervene: async () => {
        actions += 1;
        return {};
      },
    });
    const article = await screen.findByRole("article", {
      name: /^1 Wait Event Waiting$/,
    });
    const summary = article.querySelector("summary") as HTMLElement;
    expect(summary).not.toBeNull();
    const input = within(article).getByLabelText(messages.eventInput);
    const restoreBody = makeBodyFocusable();
    try {
      input.focus();
      expect(document.activeElement).toBe(input);
      fireEvent.change(input, { target: { value: '{"ok":true}' } });
      expect(reads).toBe(1);

      delivered = true;
      await act(async () => {
        rs.advanceTimersByTime(2500);
      });
      await waitFor(() => expect(reads).toBe(2));
      await waitFor(() =>
        expect(
          within(article).queryByLabelText(messages.eventInput),
        ).toBeNull(),
      );
      expect(actions).toBe(0);
      expect(document.activeElement).toBe(summary);

      const focusable = Array.from(
        document.querySelectorAll<HTMLElement>(
          [
            "a[href]",
            "button",
            "input:not([type='hidden'])",
            "select",
            "textarea",
            "summary",
            "[tabindex]",
          ].join(","),
        ),
      ).filter(
        (element) =>
          // happy-dom reports no default tabIndex for summary.
          (element.tagName === "SUMMARY" || element.tabIndex >= 0) &&
          !element.hasAttribute("disabled") &&
          !element.closest("[hidden], [inert], [aria-hidden='true']"),
      );
      const index = focusable.indexOf(summary);
      expect(index).toBeGreaterThanOrEqual(0);
      const next = focusable[index + 1] ?? document.body;
      await act(async () => next.focus());
      expect(next).not.toBe(summary);
      expect(next).not.toBe(document.body);
      expect(document.activeElement).toBe(next);
      expect(next.closest("article")).toBe(
        screen.getByRole("article", { name: /^2 Deploy Approval Succeeded$/ }),
      );
    } finally {
      restoreBody();
    }
  } finally {
    cleanup();
    rs.useRealTimers();
  }
});

test("locks the submitted event input until its pending delivery completes", async () => {
  const actions: InterveneRequest[] = [];
  let delivered = false;
  let release: (() => void) | undefined;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [savedWorkflow("one", "Check")],
    }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({
      runs: [
        { runId: "run", status: delivered ? Status.SUCCEEDED : Status.WAITING },
      ],
    }),
    getRun: () => ({
      run: {
        runId: "run",
        status: delivered ? Status.SUCCEEDED : Status.WAITING,
        outputJson: delivered ? '{"received":1}' : undefined,
        steps: [
          {
            stepId: "wait",
            kind: Kind.EVENT,
            name: "Wait",
            status: delivered ? Status.SUCCEEDED : Status.WAITING,
            payloadJson: delivered ? undefined : '{"event":"release"}',
            resultJson: delivered ? "1" : undefined,
          },
        ],
      },
    }),
    intervene: async (request) => {
      actions.push(request);
      await held;
      delivered = true;
      return {};
    },
  });
  await screen.findByRole("heading", { name: "Check" });
  tab(messages.runs);
  const step = await screen.findByRole("article", { name: /Wait/ });
  const input = within(step).getByLabelText(
    messages.eventInput,
  ) as HTMLInputElement;
  fireEvent.change(input, { target: { value: "1" } });
  fireEvent.click(within(step).getByRole("button", { name: messages.send }));
  await waitFor(() => expect(actions).toHaveLength(1));
  expect(actions[0]).toMatchObject({
    action: Action.EVENT,
    stepId: "wait",
    valueJson: "1",
  });
  expect(input.readOnly).toBe(true);
  // A later edit must not replace the submitted payload or disappear with the
  // completed event form.
  fireEvent.change(input, { target: { value: "2" } });
  expect(input.value).toBe("1");
  await act(async () => release?.());
  await waitFor(() =>
    expect(within(step).queryByLabelText(messages.eventInput)).toBeNull(),
  );
  expect(await screen.findByText(/"received"/)).toBeTruthy();
  expect(actions).toHaveLength(1);
  expect(actions[0].valueJson).toBe("1");
});

test("searching earlier memory never changes the base revision of an edit", async () => {
  let saved: SaveMemoryRequest | undefined;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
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
  mount(<Timeline runId="run" />, {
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
  expect(
    screen
      .getByRole("link", { name: /^Open conversation/ })
      .getAttribute("href"),
  ).toContain("/orgs/pinned/");
  expect(screen.getByText("Attempt 2").closest("small")?.textContent).toContain(
    messages.suppliedResult,
  );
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

test("rejects an agent result whose text is only server whitespace", async () => {
  let request: InterveneRequest | undefined;
  mount(<Timeline runId="run" />, {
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
          },
        ],
      },
    }),
    intervene: (r) => {
      request = r;
      return {};
    },
  });
  fireEvent.click(
    await screen.findByText(messages.resolve, { selector: "summary" }),
  );
  const button = screen.getByRole("button", { name: messages.resolve });
  const textarea = screen.getByLabelText(/Result \(JSON/);
  for (const text of ["", " ", "\u0085"]) {
    fireEvent.change(textarea, {
      target: { value: JSON.stringify({ sessionId: "", text }) },
    });
    expect(button.hasAttribute("disabled")).toBe(true);
    expect(
      screen.getByText(messages.resolveAgentText).getAttribute("role"),
    ).toBe("status");
    expect(request).toBeUndefined();
  }
  const valueJson = '{"sessionId":"","text":"hello"}';
  fireEvent.change(textarea, { target: { value: valueJson } });
  expect(screen.queryByText(messages.resolveAgentText)).toBeNull();
  expect(button.hasAttribute("disabled")).toBe(false);
  fireEvent.click(button);
  await waitFor(() =>
    expect(request).toMatchObject({
      action: Action.RESOLVE,
      stepId: "review",
      valueJson,
    }),
  );
});

test("explains the required zero exit code for a manual command result", async () => {
  let request: InterveneRequest | undefined;
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        organizationId: "pinned",
        status: Status.PAUSED,
        steps: [
          {
            stepId: "build",
            kind: Kind.COMMAND,
            name: "Build",
            status: Status.PAUSED,
          },
        ],
      },
    }),
    intervene: (r) => {
      request = r;
      return {};
    },
  });
  const button = await screen.findByRole("button", { name: messages.resolve });
  const textarea = screen.getByLabelText(
    /Result \(JSON/,
  ) as HTMLTextAreaElement;
  expect(textarea.getAttribute("aria-invalid")).toBeNull();
  fireEvent.change(textarea, {
    target: { value: '{"exitCode":2,"stdout":"","stderr":""}' },
  });
  const error = screen.getByText(
    messages.resolveCommandExitCode.replace("{exitCode}", "2"),
  );
  expect(error.getAttribute("role")).toBe("status");
  expect(textarea.getAttribute("aria-invalid")).toBe("true");
  expect(textarea.getAttribute("aria-describedby")).toBe(error.id);
  expect(button.hasAttribute("disabled")).toBe(true);
  expect(request).toBeUndefined();
  fireEvent.change(textarea, {
    target: { value: '{"exitCode":0,"stdout":"built","stderr":""}' },
  });
  expect(textarea.getAttribute("aria-invalid")).toBeNull();
  expect(textarea.getAttribute("aria-describedby")).toBeNull();
  expect(screen.queryByText(error.textContent ?? "")).toBeNull();
  expect(button.hasAttribute("disabled")).toBe(false);
  fireEvent.click(button);
  await waitFor(() =>
    expect(request).toMatchObject({
      action: Action.RESOLVE,
      stepId: "build",
      valueJson: '{"exitCode":0,"stdout":"built","stderr":""}',
    }),
  );
});

test("rejects nonzero command exit codes that JSON.parse rounds to zero", async () => {
  let request: InterveneRequest | undefined;
  mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
    listRuns: () => ({ runs: [{ runId: "run", status: Status.PAUSED }] }),
    getRun: () => ({
      run: {
        runId: "run",
        organizationId: "studio",
        status: Status.PAUSED,
        steps: [
          {
            stepId: "build",
            kind: Kind.COMMAND,
            name: "Build",
            status: Status.PAUSED,
          },
        ],
      },
    }),
    intervene: (r) => {
      request = r;
      return {};
    },
  });
  fireEvent.click(
    await screen.findByText(messages.resolve, { selector: "summary" }),
  );
  const button = screen.getByRole("button", { name: messages.resolve });
  const textarea = screen.getByLabelText(
    /Result \(JSON/,
  ) as HTMLTextAreaElement;
  for (const exitCode of ["1e-400", "-2e-500", "1e-2"]) {
    fireEvent.change(textarea, {
      target: {
        value: `{"exitCode":${exitCode},"stdout":"out","stderr":"err"}`,
      },
    });
    const error = screen.getByText(
      messages.resolveCommandExitCode.replace("{exitCode}", exitCode),
    );
    expect(textarea.getAttribute("aria-invalid")).toBe("true");
    expect(button.hasAttribute("disabled")).toBe(true);
    expect(error.getAttribute("role")).toBe("status");
    expect(request).toBeUndefined();
  }
  fireEvent.change(textarea, {
    target: { value: '{"exitCode":0,"stdout":"out","stderr":"err"}' },
  });
  expect(textarea.getAttribute("aria-invalid")).toBeNull();
  expect(button.hasAttribute("disabled")).toBe(false);
  fireEvent.click(button);
  await waitFor(() =>
    expect(request).toMatchObject({
      runId: "run",
      action: Action.RESOLVE,
      stepId: "build",
      valueJson: '{"exitCode":0,"stdout":"out","stderr":"err"}',
    }),
  );
});

test.each(["changed", "unchanged", "unavailable"] as const)(
  "checks a queued result against the %s attempt before delivery",
  async (outcome) => {
    const requests: InterveneRequest[] = [];
    const events: string[] = [];
    let reconnecting = false;
    mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
      listRuns: () => ({ runs: [{ runId: "run", status: Status.PAUSED }] }),
      getRun: ({ runId }) => {
        events.push("read");
        const attempts = [{ attemptId: "first", error: "exit 1" }];
        if (reconnecting && outcome === "unavailable")
          throw new ConnectError("Cannot refresh run", Code.Unavailable);
        if (reconnecting && outcome === "changed")
          attempts.push({ attemptId: "second", error: "exit 2" });
        return {
          run: {
            runId,
            status: Status.PAUSED,
            steps: [
              {
                stepId: "build",
                kind: Kind.COMMAND,
                status: Status.PAUSED,
                attempts,
              },
            ],
          },
        };
      },
      intervene: (request) => {
        events.push("write");
        requests.push(request);
        return {};
      },
    });
    fireEvent.click(
      await screen.findByText(messages.resolve, { selector: "summary" }),
    );
    const field = screen.getByLabelText(/Result \(JSON/) as HTMLTextAreaElement;
    const draft = '{"exitCode":0,"stdout":"verified","stderr":""}';
    fireEvent.change(field, { target: { value: draft } });
    const submit = screen.getByRole("button", {
      name: messages.resolve,
    }) as HTMLButtonElement;
    events.length = 0;
    try {
      fireEvent(window, new Event("offline"));
      fireEvent.click(submit);
      await waitFor(() => expect(submit.disabled).toBe(true));
      expect(requests).toHaveLength(0);
      expect(
        screen.getByText(messages.requestQueued).getAttribute("role"),
      ).toBe("status");
      reconnecting = true;
    } finally {
      fireEvent(window, new Event("online"));
    }
    await waitFor(() => expect(events[0]).toBe("read"));
    await waitFor(() =>
      expect(screen.queryByText(messages.requestQueued)).toBeNull(),
    );
    if (outcome === "unavailable") {
      await screen.findAllByText(/Cannot refresh run/);
      expect(requests).toHaveLength(0);
      expect(submit.disabled).toBe(true);
      return;
    }
    if (outcome === "changed") {
      const review = await screen.findByRole("checkbox", {
        name: messages.resolveReviewAttempt.replace("{attempt}", "2"),
      });
      await waitFor(() => expect(field.disabled).toBe(false));
      expect(field.value).toBe(draft);
      expect(
        screen.getByText(messages.decisionChanged).getAttribute("role"),
      ).toBe("alert");
      expect(submit.disabled).toBe(true);
      expect(requests).toHaveLength(0);
      fireEvent.click(review);
      fireEvent.click(submit);
    }
    await waitFor(() => expect(requests).toHaveLength(1));
    expect(requests[0]).toMatchObject({
      runId: "run",
      stepId: "build",
      action: Action.RESOLVE,
      valueJson: draft,
    });
  },
);

test("keeps a manual result draft for copying and requires review of a newer attempt", async () => {
  rs.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
  try {
    let attempts = [
      { attemptId: "first", deviceId: "device-a", error: "exit 1" },
    ];
    let reads = 0;
    const requests: InterveneRequest[] = [];
    mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
      listRuns: () => ({
        runs: [{ runId: "run", status: Status.PAUSED }],
      }),
      getRun: () => {
        reads += 1;
        return {
          run: {
            organizationId: "studio",
            runId: "run",
            status: Status.PAUSED,
            steps: [
              {
                stepId: "build",
                kind: Kind.COMMAND,
                name: "Build",
                status: Status.PAUSED,
                attempts,
              },
            ],
          },
        };
      },
      intervene: (request) => {
        requests.push(request);
        return {};
      },
    });
    fireEvent.click(
      await screen.findByText(messages.resolve, { selector: "summary" }),
    );
    const textarea = (await screen.findByLabelText(
      /Result \(JSON/,
    )) as HTMLTextAreaElement;
    const draft = '{"exitCode":0,"stdout":"verified A","stderr":""}';
    fireEvent.change(textarea, { target: { value: draft } });
    const submit = screen.getByRole("button", {
      name: messages.resolve,
    }) as HTMLButtonElement;
    expect(submit.disabled).toBe(false);

    // A poll with the same attempt keeps the draft ready to submit.
    await act(async () => {
      rs.advanceTimersByTime(2500);
    });
    await waitFor(() => expect(reads).toBe(2));
    expect(textarea.value).toBe(draft);
    expect(submit.disabled).toBe(false);
    expect(
      screen.queryByRole("checkbox", {
        name: messages.resolveReviewAttempt.replace("{attempt}", "2"),
      }),
    ).toBeNull();

    // Another failed attempt on a different device requires review.
    attempts = [
      ...attempts,
      { attemptId: "second", deviceId: "device-b", error: "exit 1" },
    ];
    await act(async () => {
      rs.advanceTimersByTime(2500);
    });
    await waitFor(() => expect(reads).toBe(3));
    await screen.findByText("device-b");
    expect(document.querySelectorAll(".attempt")).toHaveLength(2);
    expect(textarea.value).toBe(draft);
    const reviewNotice = screen.getByText(
      messages.resolveNewAttempt.replace("{attempt}", "2"),
    );
    expect(reviewNotice.getAttribute("role")).toBe("alert");
    expect(submit.disabled).toBe(true);
    fireEvent.click(submit);
    expect(requests).toHaveLength(0);
    const review = screen.getByRole("checkbox", {
      name: messages.resolveReviewAttempt.replace("{attempt}", "2"),
    }) as HTMLInputElement;
    expect(review.checked).toBe(false);
    fireEvent.click(review);
    expect(review.checked).toBe(true);
    expect(
      screen.queryByText(messages.resolveNewAttempt.replace("{attempt}", "2")),
    ).toBeNull();
    const reviewedSubmit = screen.getByRole("button", {
      name: messages.resolve,
    }) as HTMLButtonElement;
    expect(reviewedSubmit.disabled).toBe(false);
    await act(async () => {
      fireEvent.click(reviewedSubmit);
    });
    expect(requests).toHaveLength(1);
    expect(requests[0]).toMatchObject({
      runId: "run",
      action: Action.RESOLVE,
      stepId: "build",
      valueJson: draft,
    });
  } finally {
    cleanup();
    rs.useRealTimers();
  }
});

test("reports a failed run history read without saying there are no runs", async () => {
  let offline = true;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [{ workflowId: "one", name: "Check" }],
    }),
    listRuns: () => {
      if (offline) throw new ConnectError("runs offline", Code.Unavailable);
      return { runs: [] };
    },
  });
  await screen.findByRole("heading", { name: "Check" });
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("runs offline");
  expect(screen.queryByText(messages.noRuns)).toBeNull();
  expect(screen.queryByRole("status")).toBeNull();
  offline = false;
  tab(messages.edit);
  tab(messages.runs);
  await screen.findByText(messages.noRuns);
  expect(screen.queryByRole("alert")).toBeNull();
});

test("loads another page of runs and selects a historical result", async () => {
  mount(<Workflows organizationId="studio" />, {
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
  await screen.findByText('"result of latest"');
  fireEvent.click(screen.getByRole("button", { name: messages.more }));
  fireEvent.click(await screen.findByText("older"));
  await screen.findByText('"result of older"');
});

function splitTopLevelCommas(text: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < text.length; i += 1) {
    const ch = text[i];
    if (ch === "(") depth += 1;
    else if (ch === ")") depth -= 1;
    else if (ch === "," && depth === 0) {
      parts.push(text.slice(start, i).trim());
      start = i + 1;
    }
  }
  const tail = text.slice(start).trim();
  if (tail) parts.push(tail);
  return parts;
}

test("scopes all SandFlow CSS under .sandflow-root and scrolls code horizontally", () => {
  const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");
  const withoutComments = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const withoutAtRules = withoutComments.replace(/@[^{]+\{/g, "{");
  const selectors = [...withoutAtRules.matchAll(/([^{}]+)\{/g)]
    .map((match) => match[1].trim())
    .filter(Boolean)
    .flatMap(splitTopLevelCommas)
    .filter(Boolean);
  expect(selectors.length).toBeGreaterThan(20);
  for (const selector of selectors) {
    expect(selector, `unscoped selector: ${selector}`).toMatch(
      /^\.sandflow-root\b/,
    );
  }
  expect(css).not.toContain(".dui-topbar");
  expect(css).toContain(".sandflow-root a:where(:not(.dui-button))");
  expect(css).toContain("@media (max-width: 900px)");
  expect(css).not.toContain("flex-direction: row");
  expect(css).toMatch(
    /\.sandflow-root pre\s*\{[^}]*overflow-x:\s*auto;[^}]*white-space:\s*pre;[^}]*overflow-wrap:\s*normal;/s,
  );
  expect(css).toMatch(
    /\.sandflow-root \.code\s*\{[^}]*white-space:\s*pre;[^}]*overflow-x:\s*auto;[^}]*overflow-wrap:\s*normal;/s,
  );

  // Long names stay inside their own buttons in a height-capped list.
  expect(css).toMatch(
    /\.sandflow-root \.choices > \*\s*\{[^}]*flex-shrink:\s*0;/s,
  );
  expect(css).toMatch(
    /\.sandflow-root \.choices button\s*\{[^}]*overflow-wrap:\s*anywhere;/s,
  );
});

test("returns focus to the compact run picker and announces the run count after the last page", async () => {
  stubMatchMedia((query) => query.includes("max-width: 900px"));
  const firstPage = Array.from({ length: 20 }, (_, i) => ({
    runId: `run-first-0000000${String(i + 1).padStart(2, "0")}`,
    status: Status.SUCCEEDED,
    createdAt: timestampFromMs(1_700_000_000_000 + i * 1000),
  }));
  const finalPage = Array.from({ length: 3 }, (_, i) => ({
    runId: `run-last-0000000${String(i + 21).padStart(2, "0")}`,
    status: Status.SUCCEEDED,
    createdAt: timestampFromMs(1_700_000_020_000 + i * 1000),
  }));
  let release: (() => void) | undefined;
  // Workaround: the console tsconfig lib is ES2023, which lacks
  // Promise.withResolvers. Remove this wrapper when the lib target
  // includes ES2024.
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "Check")] }),
    listRuns: async ({ pageToken }) => {
      if (pageToken === "older") {
        await held;
        return { runs: finalPage };
      }
      return { runs: firstPage, nextPageToken: "older" };
    },
    getRun: ({ runId }) => ({
      run: {
        runId,
        status: Status.SUCCEEDED,
        outputJson: JSON.stringify("result of " + runId),
      },
    }),
  });
  await screen.findByText('"result of run-first-000000001"');
  const picker = screen.getByLabelText(messages.runs) as HTMLSelectElement;
  expect(picker.options).toHaveLength(20);
  const more = screen.getByRole("button", { name: messages.more });
  more.focus();
  expect(document.activeElement).toBe(more);
  fireEvent.keyDown(more, { key: "Enter" });
  fireEvent.click(more);
  await waitFor(() => expect(more.getAttribute("aria-busy")).toBe("true"));
  await waitFor(() => expect(release).toBeDefined());
  expect(document.activeElement).toBe(more);
  expect(more.getAttribute("aria-disabled")).toBe("true");
  expect(picker.getAttribute("aria-busy")).toBe("true");
  expect(screen.getByRole("status").textContent).toBe(messages.loadingMoreRuns);

  await act(async () => release?.());
  await waitFor(() => expect(picker.options).toHaveLength(23));
  expect(screen.queryByRole("button", { name: messages.more })).toBeNull();
  await waitFor(() => expect(document.activeElement).toBe(picker));
  const status = screen.getByRole("status");
  expect(status.textContent).toBe(
    messages["runsAvailable.other"].replace("{count}", "23"),
  );
  expect(picker.getAttribute("aria-busy")).toBeNull();
  expect(picker.getAttribute("aria-describedby")).toBe(status.id);
});

test("uses AppSidebar and replaces the run sidebar with a Run selector on compact viewports", async () => {
  stubMatchMedia((query) => query.includes("max-width: 900px"));
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [{ workflowId: "one", name: "Check" }],
    }),
    listRuns: ({ pageToken }) =>
      pageToken === "older"
        ? {
            runs: [
              {
                runId: "run-older-1234",
                status: Status.PAUSED,
                createdAt: timestampFromMs(1_700_000_000_000),
              },
            ],
          }
        : {
            runs: [
              {
                runId: "run-latest-5678",
                status: Status.SUCCEEDED,
                createdAt: timestampFromMs(1_700_000_600_000),
              },
            ],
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

  await screen.findByText('"result of run-latest-5678"');
  expect(
    document.querySelector(".sandflow-root .dui-app-shell.workspace"),
  ).not.toBeNull();
  expect(document.querySelector("nav.dui-sidebar.library")).not.toBeNull();
  expect(document.querySelector(".history aside.choices")).toBeNull();

  const mainHeader = document.querySelector(".main-header");
  expect(mainHeader).not.toBeNull();
  expect(
    within(mainHeader as HTMLElement).getByRole("button", {
      name: `+ ${messages.new}`,
    }),
  ).toBeTruthy();

  const picker = screen.getByLabelText(messages.runs) as HTMLSelectElement;
  expect(picker.tagName).toBe("SELECT");
  expect(picker.options[0]?.textContent).toContain(messages.succeeded);
  expect(picker.options[0]?.textContent).toContain("est-5678");

  fireEvent.click(screen.getByRole("button", { name: messages.more }));
  await waitFor(() => expect(picker.options).toHaveLength(2));
  fireEvent.change(picker, { target: { value: "run-older-1234" } });
  await screen.findByText('"result of run-older-1234"');
});

test.each([
  ["wide", false],
  ["compact", true],
])(
  "keeps run choices with the same creation time and ID suffix distinct on a %s viewport",
  async (_, compact) => {
    if (compact) stubMatchMedia((query) => query === "(max-width: 900px)");
    const createdAt = timestampFromMs(1_700_000_000_000);
    const runIds = [
      "11111111-1111-7111-8111-abcdef12",
      "22222222-2222-7222-8222-abcdef12",
    ];
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({
        workflows: [{ workflowId: "one", name: "Check" }],
      }),
      listRuns: () => ({
        runs: runIds.map((runId) => ({
          runId,
          status: Status.WAITING,
          createdAt,
        })),
      }),
      getRun: ({ runId }) => ({
        run: {
          runId,
          status: Status.WAITING,
          createdAt,
          outputJson: JSON.stringify("history of " + runId),
        },
      }),
    });
    await screen.findByText(runIds[0]);

    const labels: (string | null)[] = [];
    if (compact) {
      const picker = screen.getByLabelText(messages.runs) as HTMLSelectElement;
      for (const option of picker.options) {
        labels.push(option.textContent);
        expect(option.title).toBe(option.value);
      }
    } else {
      const choices = Array.from(
        document.querySelectorAll<HTMLButtonElement>(
          ".history aside.choices button",
        ),
      );
      expect(choices).toHaveLength(2);
      for (const choice of choices) {
        labels.push(choice.textContent);
      }
      runIds.forEach((runId, index) =>
        expect(choices[index].title).toBe(runId),
      );
    }
    expect(new Set(labels).size).toBe(2);

    async function selectAndCancel(runId: string | undefined) {
      if (!runId) throw new Error("missing run");
      if (compact) {
        fireEvent.change(screen.getByLabelText(messages.runs), {
          target: { value: runId },
        });
      } else {
        const choice = document.querySelector(
          `.history aside.choices button[title="${runId}"]`,
        );
        if (!choice) throw new Error("missing choice for " + runId);
        fireEvent.click(choice);
      }
      await screen.findByText('"history of ' + runId + '"');
      fireEvent.click(
        await screen.findByRole("button", { name: messages.cancel }),
      );
      const dialog = screen.getByRole("alertdialog", {
        name: messages.cancel,
      });
      expect(dialog.textContent).toContain(messages.cancelConfirm);
      expect(dialog.textContent).toContain(runId);
      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("button", { name: messages.close }),
        );
      });
    }

    await selectAndCancel(runIds[1]);
    await selectAndCancel(runIds[0]);
  },
);

test("keeps run selection focus across the compact breakpoint only when the selector had focus", async () => {
  let compact = false;
  const listeners = new Set<EventListener>();
  window.matchMedia = ((query: string) =>
    ({
      get matches() {
        return query === "(max-width: 900px)" ? compact : false;
      },
      media: query,
      onchange: null,
      addListener() {},
      removeListener() {},
      addEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        listeners.add(listener as EventListener);
      },
      removeEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        listeners.delete(listener as EventListener);
      },
      dispatchEvent: () => false,
    }) as MediaQueryList) as typeof window.matchMedia;
  const createdAt = timestampFromMs(1_700_000_000_000);
  const runIds = [
    "0193a000-0000-7000-8000-000000000090",
    "0193a000-0000-7000-8000-000000000091",
  ] as const;
  mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
    listRuns: () => ({
      runs: runIds.map((runId) => ({
        runId,
        status: Status.SUCCEEDED,
        createdAt,
      })),
      nextPageToken: "older",
    }),
    getRun: ({ runId }) => ({
      run: {
        organizationId: "studio",
        runId,
        status: Status.SUCCEEDED,
        createdAt,
        outputJson: JSON.stringify("details of " + runId),
      },
    }),
  });
  await screen.findByText('"details of ' + runIds[0] + '"');
  const rows = Array.from(
    document.querySelectorAll<HTMLButtonElement>(
      ".history aside.choices button[title]",
    ),
  );
  expect(rows).toHaveLength(2);
  const secondRow = rows[1];
  secondRow.focus();
  expect(document.activeElement).toBe(secondRow);
  await act(async () => {
    // A click event is what Enter on a native button produces.
    fireEvent.keyDown(secondRow, { key: "Enter" });
    fireEvent.click(secondRow);
  });
  await screen.findByText('"details of ' + runIds[1] + '"');
  expect(document.activeElement).toBe(secondRow);

  function resize(next: boolean) {
    compact = next;
    act(() => {
      for (const listener of listeners) listener(new Event("change"));
    });
  }

  // Model browser Tab order because jsdom does not move focus on Tab.
  function pressTab() {
    const elements = Array.from(
      document.querySelectorAll<HTMLElement>(
        [
          "a[href]",
          "button",
          "input:not([type='hidden'])",
          "select",
          "textarea",
          "summary",
          "[tabindex]",
        ].join(","),
      ),
    ).filter(
      (element) =>
        element.tabIndex >= 0 &&
        !element.hasAttribute("disabled") &&
        !element.closest("[hidden], [inert], [aria-hidden='true']"),
    );
    const active = document.activeElement;
    const next =
      elements.find(
        (element) =>
          !active ||
          active === document.body ||
          Boolean(
            active.compareDocumentPosition(element) &
            Node.DOCUMENT_POSITION_FOLLOWING,
          ),
      ) ?? document.body;
    next.focus();
    return next;
  }

  resize(true);
  const picker = screen.getByLabelText(messages.runs) as HTMLSelectElement;
  expect(picker.tagName).toBe("SELECT");
  expect(picker.value).toBe(runIds[1]);
  expect(document.activeElement).toBe(picker);
  expect(document.querySelector(".history aside.choices")).toBeNull();
  const afterPicker = pressTab();
  expect(afterPicker).not.toBe(document.body);
  expect(afterPicker.textContent).toBe(messages.more);
  expect(document.activeElement).toBe(afterPicker);

  picker.focus();
  resize(false);
  const selectedRow = document.querySelector<HTMLButtonElement>(
    '.history aside.choices button[aria-current="true"]',
  );
  expect(selectedRow?.title).toBe(runIds[1]);
  expect(document.activeElement).toBe(selectedRow);
  const afterRow = pressTab();
  expect(afterRow).not.toBe(document.body);
  expect(afterRow.textContent).toBe(messages.more);

  const input = screen.getByLabelText(messages.runInput);
  input.focus();
  expect(document.activeElement).toBe(input);
  resize(true);
  expect(document.activeElement).toBe(input);
  expect(screen.getByLabelText(messages.runs)).not.toBe(picker);
  resize(false);
  expect(document.activeElement).toBe(input);
  expect(screen.getByLabelText(messages.runInput)).toBe(input);
});

test.each([
  ["ko", 320],
  ["fr", 320],
  ["en", 320],
  ["ko", 520],
  ["fr", 520],
  ["en", 520],
])(
  "keeps the selected run suffix visible before localized status and date in %s at %dpx",
  async (lang, width) => {
    stubMatchMedia((query) => {
      const limit = /^\(max-width: (\d+)px\)$/.exec(query);
      return limit ? width <= Number(limit[1]) : false;
    });
    const catalog = JSON.parse(
      readFileSync(
        new URL(`../i18n/messages/${lang}.json`, import.meta.url),
        "utf8",
      ),
    ) as typeof messages;
    const createdAt = timestampFromMs(1_700_000_000_000);
    const runIds = [
      "0193a000-0000-7000-8000-000000000080",
      "0193a000-0000-7000-8000-000000000081",
    ] as const;
    mount(
      <Runs workflow={savedWorkflow("one", "Check")} />,
      {
        listRuns: () => ({
          runs: runIds.map((runId) => ({
            runId,
            status: Status.PAUSED,
            createdAt,
          })),
        }),
        getRun: ({ runId }) => ({
          run: {
            organizationId: "studio",
            runId,
            status: Status.PAUSED,
            createdAt,
          },
        }),
      },
      { lang, messages: catalog },
    );
    const picker = (await screen.findByLabelText(
      catalog.runs,
    )) as HTMLSelectElement;
    await waitFor(() => expect(picker.options).toHaveLength(2));
    const expectedDate = timestampDate(createdAt).toLocaleString(lang, {
      dateStyle: "short",
      timeStyle: "short",
    });
    for (const runId of [runIds[0], runIds[1], runIds[0]]) {
      fireEvent.change(picker, { target: { value: runId } });
      await screen.findByText(runId, { selector: "code" });
      expect(picker.value).toBe(runId);
      const option = Array.from(picker.options).find(
        (candidate) => candidate.value === runId,
      );
      if (!option) throw new Error("missing selected run option");
      const parts = (option.textContent ?? "").split(" · ");
      expect(parts[0]).toBe(`…${runId.slice(-8)}`);
      expect(parts[1]).toBe(catalog.paused);
      expect(parts[2]).toBe(expectedDate);
      expect(option.title).toBe(runId);
    }
  },
);

test("keeps a draft typed into the empty library when a refresh finds a workflow", async () => {
  let stored: Workflow[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: stored }),
    listRunnerProfiles: () => ({ profiles: [] }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: messages.newWorkflow });
  enter(messages.name, "Typed draft");
  enter(messages.goal, "Check the branch");
  // Another tab creates the first workflow while this draft is unsaved.
  stored = [savedWorkflow("other", "Workflow 1")];
  const [client] = clients;
  await act(async () => {
    await client.invalidateQueries();
  });
  await screen.findByRole("button", { name: /Workflow 1/ });
  expect(
    screen.getByRole("heading", { name: messages.newWorkflow }),
  ).toBeTruthy();
  expect(screen.queryByRole("heading", { name: "Workflow 1" })).toBeNull();
  expect((screen.getByLabelText(messages.name) as HTMLInputElement).value).toBe(
    "Typed draft",
  );
  expect(
    (screen.getByLabelText(messages.goal) as HTMLTextAreaElement).value,
  ).toBe("Check the branch");
});

test("shows the first workflow after a refresh when the empty library has no draft", async () => {
  let stored: Workflow[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: stored }),
    listRunnerProfiles: () => ({ profiles: [] }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: messages.newWorkflow });
  stored = [savedWorkflow("other", "Workflow 1")];
  const [client] = clients;
  await act(async () => {
    await client.invalidateQueries();
  });
  await screen.findByRole("heading", { name: "Workflow 1" });
});

test("starts a clean draft from a saved workflow and asks before replacing an edited new workflow", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("old", "Old check")] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: "Old check" });
  const newButton = () =>
    screen.getByRole("button", {
      name: `+ ${messages.new}`,
    }) as HTMLButtonElement;
  fireEvent.click(newButton());
  await screen.findByRole("heading", { name: messages.newWorkflow });
  expect(screen.queryByRole("alertdialog")).toBeNull();
  expect(field(messages.name)).toBe("");
  expect(field(messages.goal)).toBe("");
  expect(field(messages.profile)).toBe("");
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);
  // New starts another clean draft without a prompt while no edits would be
  // lost.
  fireEvent.click(newButton());
  expect(screen.queryByRole("alertdialog")).toBeNull();
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  fireEvent.click(newButton());
  const dialog = screen.getByRole("alertdialog", {
    name: messages.discardNew,
  });
  expect(dialog.textContent).toContain(messages.discardNewConfirm);
  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.continueEditing }),
  );
  expect(field(messages.name)).toBe("Release check");
  // Opening a workflow ends the draft and New starts a clean one again.
  fireEvent.click(screen.getByRole("button", { name: /Old check/ }));
  await screen.findByRole("heading", { name: "Old check" });
  fireEvent.click(newButton());
  await screen.findByRole("heading", { name: messages.newWorkflow });
  expect(screen.queryByRole("alertdialog")).toBeNull();
  expect(field(messages.name)).toBe("");
  expect(field(messages.goal)).toBe("");
});

test.each(["wide", "compact"])(
  "starts a clean draft after a rejected create when New is chosen on %s",
  async (viewport) => {
    if (viewport === "compact")
      stubMatchMedia((query) => query === "(max-width: 900px)");
    let rejected = 0;
    const ui = <Workflows organizationId="studio" />;
    mount(
      viewport === "compact" ? (
        <AppShellNavProvider>
          <AppTopBar />
          {ui}
        </AppShellNavProvider>
      ) : (
        ui
      ),
      {
        listWorkflows: () => ({ workflows: [] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        saveWorkflow: () => {
          rejected += 1;
          throw new ConnectError("invalid workflow text", Code.InvalidArgument);
        },
      },
    );
    await screen.findByRole("heading", { name: messages.newWorkflow });
    enter(messages.name, "Release check");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await screen.findByText(/invalid workflow text/);
    expect(rejected).toBe(1);

    const chooseNew = async () => {
      if (viewport === "compact") {
        fireEvent.click(
          screen.getByRole("button", { name: "Open navigation menu" }),
        );
        const drawer = await screen.findByRole("dialog", {
          name: messages.workflows,
        });
        fireEvent.click(
          within(drawer).getByRole("button", { name: `+ ${messages.new}` }),
        );
        await waitFor(() =>
          expect(
            screen.queryByRole("dialog", { name: messages.workflows }),
          ).toBeNull(),
        );
      } else {
        fireEvent.click(
          screen.getByRole("button", { name: `+ ${messages.new}` }),
        );
      }
    };

    await chooseNew();
    const dialog = screen.getByRole("alertdialog", {
      name: messages.discardNew,
    });
    expect(dialog.textContent).toContain(messages.discardNewConfirm);
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: messages.continueEditing }),
      );
    });
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(field(messages.name)).toBe("Release check");
    expect(field(messages.goal)).toBe("Check the branch");
    expect(field(messages.profile)).toBe("linux");
    expect(screen.getByText(/invalid workflow text/)).toBeTruthy();

    await chooseNew();
    const confirm = screen.getByRole("alertdialog", {
      name: messages.discardNew,
    });
    await act(async () => {
      fireEvent.click(
        within(confirm).getByRole("button", {
          name: messages.discardNewAction,
        }),
      );
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(field(messages.name)).toBe("");
    expect(field(messages.goal)).toBe("");
    expect(field(messages.profile)).toBe("");
    expect(screen.queryByText(/invalid workflow text/)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(
      (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  },
);

test("keeps the new-workflow draft while a create is pending", async () => {
  let release: (() => void) | undefined;
  let sent = 0;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
    saveWorkflow: async () => {
      sent += 1;
      await new Promise<void>((resolve) => (release = resolve));
      throw new ConnectError("response lost", Code.Internal);
    },
  });
  await screen.findByRole("heading", { name: messages.newWorkflow });
  await screen.findByText("Linux dev");
  enter(messages.name, "Release check");
  enter(messages.goal, "Check the branch");
  enter(messages.profile, "linux");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() => expect(release).toBeDefined());
  expect(sent).toBe(1);
  const newButton = screen.getByRole("button", {
    name: `+ ${messages.new}`,
  }) as HTMLButtonElement;
  expect(newButton.disabled).toBe(true);
  fireEvent.click(newButton);
  expect(screen.queryByRole("alertdialog")).toBeNull();
  expect(field(messages.name)).toBe("Release check");
  expect(field(messages.goal)).toBe("Check the branch");

  await act(async () => release?.());
  await screen.findByText(messages.saveUncertain);
  expect(newButton.disabled).toBe(false);
  expect(field(messages.name)).toBe("Release check");
});

test("confirms before discarding a retained source from the other authoring mode", async () => {
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({
      profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
    }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: messages.newWorkflow });
  const mode = () => screen.getByLabelText(messages.mode) as HTMLSelectElement;
  const newButton = () =>
    screen.getByRole("button", {
      name: `+ ${messages.new}`,
    }) as HTMLButtonElement;
  fireEvent.change(mode(), {
    target: { value: String(Mode.TYPESCRIPT) },
  });
  enter("TypeScript", "export default async function workflow() {}");
  fireEvent.change(mode(), { target: { value: String(Mode.GOAL) } });
  expect(field(messages.goal)).toBe("");
  fireEvent.click(newButton());
  const dialog = screen.getByRole("alertdialog", {
    name: messages.discardNew,
  });
  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.continueEditing }),
  );
  fireEvent.change(mode(), {
    target: { value: String(Mode.TYPESCRIPT) },
  });
  expect(field("TypeScript")).toBe(
    "export default async function workflow() {}",
  );
  fireEvent.change(mode(), { target: { value: String(Mode.GOAL) } });
  fireEvent.click(newButton());
  const confirm = screen.getByRole("alertdialog", {
    name: messages.discardNew,
  });
  await act(async () => {
    fireEvent.click(
      within(confirm).getByRole("button", {
        name: messages.discardNewAction,
      }),
    );
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(mode().value).toBe(String(Mode.GOAL));
  expect(field(messages.goal)).toBe("");
  // The discarded editor is clean, so New replaces it without another prompt.
  fireEvent.click(newButton());
  expect(screen.queryByRole("alertdialog")).toBeNull();
});

test("closes the compact navigation drawer for New and for a workflow", async () => {
  stubMatchMedia((query) => query === "(max-width: 900px)");
  mount(
    // Console supplies the drawer state and its opener around this module.
    <AppShellNavProvider>
      <AppTopBar />
      <Workflows organizationId="studio" />
    </AppShellNavProvider>,
    {
      listWorkflows: () => ({
        workflows: [savedWorkflow("old", "Old check")],
      }),
      listRunnerProfiles: () => ({ profiles: [] }),
      listRuns: () => ({ runs: [] }),
    },
  );
  await screen.findByRole("heading", { name: "Old check" });
  const trigger = screen.getByRole("button", { name: "Open navigation menu" });
  const openDrawer = async () => {
    fireEvent.click(trigger);
    return within(
      await screen.findByRole("dialog", { name: messages.workflows }),
    );
  };
  const closed = async () => {
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
  };

  fireEvent.click(
    (await openDrawer()).getByRole("button", { name: `+ ${messages.new}` }),
  );
  await closed();
  expect(
    screen.getByRole("heading", { name: messages.newWorkflow }),
  ).toBeTruthy();
  enter(messages.name, "Release check");
  expect((screen.getByLabelText(messages.name) as HTMLInputElement).value).toBe(
    "Release check",
  );

  fireEvent.click(
    (await openDrawer()).getByRole("button", { name: /Old check/ }),
  );
  await closed();
  expect(screen.getByRole("heading", { name: "Old check" })).toBeTruthy();
});

test.each([messages.edit, messages.memory])(
  "focuses a rejected workflow save after the compact navigation drawer closes from %s",
  async (view) => {
    stubMatchMedia((query) => query === "(max-width: 900px)");
    let finish: (() => void) | undefined;
    mount(
      <AppShellNavProvider>
        <AppTopBar />
        <Workflows organizationId="studio" />
      </AppShellNavProvider>,
      {
        listWorkflows: () => ({ workflows: [savedWorkflow("one", "Check")] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        listMemory: () => ({
          memories: [{ workflowId: "one", revision: 1, markdown: "Notes" }],
        }),
        saveWorkflow: async () => {
          await new Promise<void>((resolve) => {
            finish = resolve;
          });
          throw new ConnectError("invalid workflow text", Code.InvalidArgument);
        },
      },
    );
    await screen.findByRole("heading", { name: "Check" });
    tab(messages.edit);
    await screen.findByLabelText(messages.name);
    enter(messages.name, "Release check");
    const save = screen.getByRole("button", {
      name: messages.save,
    }) as HTMLButtonElement;
    save.focus();
    fireEvent.click(save);
    await waitFor(() => expect(finish).toBeDefined());
    await waitFor(() => expect(save.disabled).toBe(true));
    if (view === messages.memory) tab(messages.memory);

    const trigger = screen.getByRole("button", {
      name: "Open navigation menu",
    });
    trigger.focus();
    fireEvent.click(trigger);
    const drawer = await screen.findByRole("dialog", {
      name: messages.workflows,
    });
    await waitFor(() =>
      expect(
        screen.getByLabelText(messages.name).closest("[inert]"),
      ).not.toBeNull(),
    );

    await act(async () => finish?.());
    await screen.findByText(/invalid workflow text/);
    const errorArea = screen
      .getByText(/invalid workflow text/)
      .closest("div[tabindex='-1']") as HTMLElement;
    expect(errorArea).not.toBeNull();
    expect(drawer.contains(document.activeElement)).toBe(true);

    await act(async () => {
      fireEvent.keyDown(drawer, { key: "Escape" });
    });
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: messages.workflows }),
      ).toBeNull(),
    );
    if (view === messages.edit) {
      await waitFor(() => expect(document.activeElement).toBe(errorArea));
    } else {
      expect(document.activeElement).not.toBe(errorArea);
      tab(messages.edit);
      await waitFor(() => expect(document.activeElement).toBe(errorArea));
    }
  },
);

test("shows the heading and name field of the new workflow editor from a scrolled compact Memory view", async () => {
  stubMatchMedia((query) => query === "(max-width: 900px)");
  const markdown = Array.from(
    { length: 80 },
    (_, index) => `Line ${index + 1} of the long revision`,
  ).join("\n");
  const scrolled: {
    target: Element;
    options?: ScrollIntoViewOptions;
  }[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (
    options?: ScrollIntoViewOptions,
  ) {
    scrolled.push({ target: this, options });
  };
  try {
    mount(
      <AppShellNavProvider>
        <AppTopBar />
        <Workflows organizationId="studio" />
      </AppShellNavProvider>,
      {
        listWorkflows: () => ({
          workflows: [savedWorkflow("old", "Old check")],
        }),
        listMemory: () => ({ memories: [{ revision: 1, markdown }] }),
        listRunnerProfiles: () => ({ profiles: [] }),
        listRuns: () => ({ runs: [] }),
      },
    );
    await screen.findByRole("heading", { name: "Old check" });
    tab(messages.memory);
    expect(
      ((await screen.findByLabelText("Markdown")) as HTMLTextAreaElement).value,
    ).toBe(markdown);
    fireEvent.click(await screen.findByText(/#1/, { selector: "summary" }));
    // The drawer opens above the scrolled Memory view.
    fireEvent.click(
      screen.getByRole("button", { name: "Open navigation menu" }),
    );
    const drawer = within(
      await screen.findByRole("dialog", { name: messages.workflows }),
    );
    fireEvent.click(drawer.getByRole("button", { name: `+ ${messages.new}` }));
    const heading = await screen.findByRole("heading", {
      name: messages.newWorkflow,
    });
    await waitFor(() =>
      expect(scrolled).toContainEqual({
        target: heading,
        options: { block: "nearest" },
      }),
    );
    expect(screen.getByLabelText(messages.name)).toBeTruthy();
  } finally {
    Element.prototype.scrollIntoView = original;
  }
});

test("brings each opened workflow heading into view after a compact drawer selection", async () => {
  stubMatchMedia((query) => query === "(max-width: 900px)");
  const run = {
    runId: "run-waiting",
    status: Status.WAITING,
    steps: Array.from({ length: 15 }, (_, index) => ({
      stepId: `wait-${index + 1}`,
      name: `Wait ${index + 1}`,
      kind: Kind.EVENT,
      status: Status.WAITING,
      payloadJson: '{"event":"build"}',
    })),
  };
  const scrolled: {
    target: Element;
    options?: ScrollIntoViewOptions;
  }[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (
    options?: ScrollIntoViewOptions,
  ) {
    scrolled.push({ target: this, options });
  };
  try {
    mount(
      <AppShellNavProvider>
        <AppTopBar />
        <Workflows organizationId="studio" />
      </AppShellNavProvider>,
      {
        listWorkflows: () => ({
          workflows: [savedWorkflow("old", "Old check")],
        }),
        listRunnerProfiles: () => ({ profiles: [] }),
        listRuns: () => ({ runs: [{ runId: run.runId, status: run.status }] }),
        getRun: () => ({ run }),
      },
    );
    await screen.findByRole("article", {
      name: /^15 Wait 15 Event Waiting$/,
    });
    const trigger = screen.getByRole("button", {
      name: "Open navigation menu",
    });
    const openDrawer = async () => {
      fireEvent.click(trigger);
      return within(
        await screen.findByRole("dialog", { name: messages.workflows }),
      );
    };
    const closed = async () => {
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    };

    fireEvent.click(
      (await openDrawer()).getByRole("button", { name: `+ ${messages.new}` }),
    );
    await closed();
    const newHeading = await screen.findByRole("heading", {
      name: messages.newWorkflow,
    });
    await waitFor(() =>
      expect(scrolled).toContainEqual({
        target: newHeading,
        options: { block: "nearest" },
      }),
    );
    expect(screen.getByLabelText(messages.name)).toBeTruthy();

    scrolled.length = 0;
    fireEvent.click(
      (await openDrawer()).getByRole("button", { name: /Old check/ }),
    );
    await closed();
    const workflowHeading = await screen.findByRole("heading", {
      name: "Old check",
    });
    await waitFor(() =>
      expect(scrolled).toContainEqual({
        target: workflowHeading,
        options: { block: "nearest" },
      }),
    );
    expect(
      screen.getByRole("button", { name: messages.runs, pressed: true }),
    ).toBeTruthy();
    await screen.findByRole("article", {
      name: /^15 Wait 15 Event Waiting$/,
    });
  } finally {
    Element.prototype.scrollIntoView = original;
  }
});

test("keeps the compact navigation drawer open when loading another page of workflows", async () => {
  stubMatchMedia((query) => query === "(max-width: 900px)");
  const firstPage = Array.from({ length: 20 }, (_, index) =>
    savedWorkflow(`w${index + 1}`, `Workflow ${index + 1}`),
  );
  mount(
    <AppShellNavProvider>
      <AppTopBar />
      <Workflows organizationId="studio" />
    </AppShellNavProvider>,
    {
      listWorkflows: ({ pageToken }) =>
        pageToken === "older"
          ? { workflows: [savedWorkflow("w21", "Next check")] }
          : { workflows: firstPage, nextPageToken: "older" },
      listRunnerProfiles: () => ({ profiles: [] }),
      listRuns: () => ({ runs: [] }),
    },
  );
  await screen.findByRole("heading", { name: "Workflow 1" });
  const trigger = screen.getByRole("button", { name: "Open navigation menu" });
  fireEvent.click(trigger);
  const drawer = await screen.findByRole("dialog", {
    name: messages.workflows,
  });
  fireEvent.click(within(drawer).getByRole("button", { name: messages.more }));
  await within(drawer).findByRole("button", { name: /Next check/ });
  expect(screen.getByRole("dialog", { name: messages.workflows })).toBeTruthy();
  expect(trigger.getAttribute("aria-expanded")).toBe("true");
});

test("retries the failed workflow page and shows its entries", async () => {
  const firstPage = Array.from({ length: 20 }, (_, index) =>
    savedWorkflow(`w${index + 1}`, `Workflow ${index + 1}`),
  );
  let failOlder = true;
  const requests: string[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: ({ pageToken }) => {
      requests.push(pageToken);
      if (pageToken === "older") {
        if (failOlder) throw new ConnectError("older offline", Code.Internal);
        return { workflows: [savedWorkflow("w21", "Next check")] };
      }
      return { workflows: firstPage, nextPageToken: "older" };
    },
    listRunnerProfiles: () => ({ profiles: [] }),
    listRuns: () => ({ runs: [] }),
  });
  await screen.findByRole("heading", { name: "Workflow 1" });
  fireEvent.click(screen.getByRole("button", { name: messages.more }));
  expect((await screen.findByRole("alert")).textContent).toContain(
    "older offline",
  );
  expect(screen.queryByRole("button", { name: /Next check/ })).toBeNull();
  failOlder = false;
  requests.length = 0;
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  await waitFor(() => expect(requests).toEqual(["older"]));
  await screen.findByRole("button", { name: /Next check/ });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("button", { name: messages.more })).toBeNull();
});

test.each(["workflows", "profiles", "runs"] as const)(
  "finishes a pending %s page after saving a workflow refreshes the workspace",
  async (target) => {
    let releaseContinuation!: () => void;
    // Workaround: the console tsconfig lib is ES2023, which lacks
    // Promise.withResolvers.
    const heldContinuation = new Promise<void>((resolve) => {
      releaseContinuation = resolve;
    });
    let releaseSave!: () => void;
    // Workaround: the console tsconfig lib is ES2023, which lacks
    // Promise.withResolvers.
    const heldSave = new Promise<void>((resolve) => {
      releaseSave = resolve;
    });
    let head = savedWorkflow("w1", "Workflow 1");
    const workflowRequests: string[] = [];
    const profileRequests: string[] = [];
    const runRequests: string[] = [];
    const saves: number[] = [];
    const firstWorkflows = () => [
      head,
      ...Array.from({ length: 19 }, (_, index) =>
        savedWorkflow(`w${index + 2}`, `Workflow ${index + 2}`),
      ),
    ];
    const firstProfiles = Array.from({ length: 20 }, (_, index) =>
      index === 0
        ? { runnerProfileId: "linux", name: "Linux dev" }
        : {
            runnerProfileId: `linux-${index + 1}`,
            name: `Linux ${index + 1}`,
          },
    );
    const firstRuns = Array.from({ length: 20 }, (_, index) => ({
      runId: `run-${index + 1}`,
      status: Status.SUCCEEDED,
    }));
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: async ({ pageToken }) => {
        workflowRequests.push(pageToken);
        if (pageToken === "") {
          return {
            workflows: firstWorkflows(),
            nextPageToken: "workflows-more",
          };
        }
        if (pageToken === "workflows-more") {
          await heldContinuation;
          return { workflows: [savedWorkflow("w21", "Workflow 21")] };
        }
        throw new ConnectError(
          "Unexpected workflow page token",
          Code.InvalidArgument,
        );
      },
      listRunnerProfiles: async ({ pageToken }) => {
        profileRequests.push(pageToken);
        if (pageToken === "") {
          return {
            profiles: firstProfiles,
            nextPageToken: "profiles-more",
          };
        }
        if (pageToken === "profiles-more") {
          await heldContinuation;
          return {
            profiles: [{ runnerProfileId: "linux-21", name: "Linux 21" }],
          };
        }
        throw new ConnectError(
          "Unexpected profile page token",
          Code.InvalidArgument,
        );
      },
      listRuns: async ({ pageToken }) => {
        runRequests.push(pageToken);
        if (pageToken === "") {
          return { runs: firstRuns, nextPageToken: "runs-more" };
        }
        if (pageToken === "runs-more") {
          await heldContinuation;
          return { runs: [{ runId: "run-21", status: Status.SUCCEEDED }] };
        }
        throw new ConnectError(
          "Unexpected run page token",
          Code.InvalidArgument,
        );
      },
      getRun: ({ runId }) => ({
        run: {
          organizationId: "studio",
          runId,
          status: Status.SUCCEEDED,
          outputJson: JSON.stringify("result of " + runId),
        },
      }),
      saveWorkflow: async ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        saves.push(workflow.revision);
        if (target === "runs") await heldSave;
        head = create(WorkflowSchema, {
          ...workflow,
          revision: workflow.revision + 1,
        });
        return { workflow: head };
      },
    });
    await screen.findByRole("heading", { name: "Workflow 1" });
    const navigation = screen.getByRole("navigation", {
      name: messages.workflows,
    });
    if (target === "workflows") {
      fireEvent.click(
        within(navigation).getByRole("button", { name: messages.more }),
      );
      await waitFor(() =>
        expect(
          workflowRequests.filter((token) => token === "workflows-more"),
        ).toHaveLength(1),
      );
    }
    tab(messages.edit);
    await screen.findByText("Linux dev");
    if (target === "profiles") {
      const profile = screen.getByLabelText(messages.profile);
      const group = profile.closest("div.stack.compact");
      expect(group).not.toBeNull();
      fireEvent.click(
        within(group as HTMLElement).getByRole("button", {
          name: messages.more,
        }),
      );
      await waitFor(() =>
        expect(
          profileRequests.filter((token) => token === "profiles-more"),
        ).toHaveLength(1),
      );
    }
    enter(messages.name, "Edited");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await waitFor(() => expect(saves).toEqual([1]));
    const history = document.querySelector(".history aside") as HTMLElement;
    if (target === "runs") {
      tab(messages.runs);
      await waitFor(() =>
        expect(within(history).getByText("run-1")).toBeTruthy(),
      );
      fireEvent.click(
        within(history).getByRole("button", { name: messages.more }),
      );
      await waitFor(() =>
        expect(
          runRequests.filter((token) => token === "runs-more"),
        ).toHaveLength(1),
      );
      await act(async () => releaseSave());
    }
    await screen.findByRole("heading", { name: "Edited" });
    await waitFor(() => {
      expect(
        workflowRequests.filter((token) => token === "").length,
      ).toBeGreaterThanOrEqual(2);
      expect(
        profileRequests.filter((token) => token === "").length,
      ).toBeGreaterThanOrEqual(2);
      expect(
        runRequests.filter((token) => token === "").length,
      ).toBeGreaterThanOrEqual(2);
    });
    await act(async () => releaseContinuation());
    if (target === "workflows") {
      await within(navigation).findByRole("button", {
        name: /Workflow 21/,
      });
      expect(
        within(navigation).queryByRole("button", { name: messages.more }),
      ).toBeNull();
    } else if (target === "profiles") {
      tab(messages.edit);
      const select = screen.getByLabelText(
        messages.profile,
      ) as HTMLSelectElement;
      await waitFor(() =>
        expect(
          Array.from(select.options).some(
            (option) => option.textContent === "Linux 21",
          ),
        ).toBe(true),
      );
      const group = select.closest("div.stack.compact");
      expect(
        within(group as HTMLElement).queryByRole("button", {
          name: messages.more,
        }),
      ).toBeNull();
    } else {
      await within(history).findByText("run-21");
      expect(
        within(history).queryByRole("button", { name: messages.more }),
      ).toBeNull();
    }
  },
);

test("keeps the compact navigation drawer open when retrying a failed workflow list read", async () => {
  stubMatchMedia((query) => query === "(max-width: 900px)");
  let offline = true;
  mount(
    <AppShellNavProvider>
      <AppTopBar />
      <Workflows organizationId="studio" />
    </AppShellNavProvider>,
    {
      listWorkflows: () => {
        if (offline) throw new ConnectError("list offline", Code.Unavailable);
        return { workflows: [savedWorkflow("one", "Check")] };
      },
      listRunnerProfiles: () => ({ profiles: [] }),
      listRuns: () => ({ runs: [] }),
    },
  );
  await waitFor(() =>
    expect(screen.getByRole("alert").textContent).toContain("list offline"),
  );
  const trigger = screen.getByRole("button", { name: "Open navigation menu" });
  const openDrawer = async () => {
    fireEvent.click(trigger);
    return within(
      await screen.findByRole("dialog", { name: messages.workflows }),
    );
  };
  fireEvent.click(
    (await openDrawer()).getByRole("button", { name: `+ ${messages.new}` }),
  );
  await screen.findByRole("heading", { name: messages.newWorkflow });
  const drawer = await openDrawer();
  offline = false;
  fireEvent.click(drawer.getByRole("button", { name: messages.retry }));
  await drawer.findByRole("button", { name: /Check/ });
  expect(screen.getByRole("dialog", { name: messages.workflows })).toBeTruthy();
  expect(trigger.getAttribute("aria-expanded")).toBe("true");
});

test.each([true, false])(
  "shows a failed first workflow list read with a retry action in the content area (compact: %s)",
  async (compact) => {
    if (compact) stubMatchMedia((query) => query === "(max-width: 900px)");
    let offline = true;
    mount(
      // The closed drawer hides the sidebar on a compact viewport.
      <AppShellNavProvider>
        <AppTopBar />
        <Workflows organizationId="studio" />
      </AppShellNavProvider>,
      {
        listWorkflows: () => {
          if (offline) throw new ConnectError("list offline", Code.Unavailable);
          return { workflows: [savedWorkflow("one", "Check")] };
        },
        listRunnerProfiles: () => ({ profiles: [] }),
        listRuns: () => ({ runs: [] }),
      },
    );
    const main = () => document.querySelector("section.main") as HTMLElement;
    await waitFor(() =>
      expect(within(main()).getByRole("alert").textContent).toContain(
        "list offline",
      ),
    );
    // One copy of the error and of the action, wherever the sidebar shows.
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(
      screen.getAllByRole("button", { name: messages.retry }),
    ).toHaveLength(1);
    expect(screen.queryByRole("status")).toBeNull();

    offline = false;
    fireEvent.click(
      within(main()).getByRole("button", { name: messages.retry }),
    );
    await screen.findByRole("heading", { name: "Check" });
    expect(screen.queryByRole("alert")).toBeNull();
  },
);

test("keeps the retry action of a failed workflow list read while a new workflow is drafted", async () => {
  let offline = true;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => {
      if (offline) throw new ConnectError("list offline", Code.Unavailable);
      return { workflows: [savedWorkflow("one", "Check")] };
    },
    listRunnerProfiles: () => ({ profiles: [] }),
    listRuns: () => ({ runs: [] }),
  });
  const main = () => document.querySelector("section.main") as HTMLElement;
  await waitFor(() =>
    expect(within(main()).getByRole("alert").textContent).toContain(
      "list offline",
    ),
  );

  fireEvent.click(screen.getByRole("button", { name: `+ ${messages.new}` }));
  await screen.findByRole("heading", { name: messages.newWorkflow });
  // The editor replaced the error in the content area, so the sidebar must
  // carry the error and the only retry action.
  expect(within(main()).queryByRole("alert")).toBeNull();
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(screen.getAllByRole("button", { name: messages.retry })).toHaveLength(
    1,
  );

  offline = false;
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  await screen.findByRole("button", { name: /Check/ });
  expect(screen.queryByRole("alert")).toBeNull();
});

test("confirms run cancellation with AlertDialog instead of window.confirm", async () => {
  let confirmCalled = false;
  window.confirm = () => {
    confirmCalled = true;
    return true;
  };
  const actions: InterveneRequest[] = [];
  mount(<Timeline runId="run-active" />, {
    getRun: () => ({
      run: { runId: "run-active", status: Status.RUNNING },
    }),
    intervene: (request) => {
      actions.push(request);
      return {};
    },
  });

  const trigger = await screen.findByRole("button", { name: messages.cancel });
  await act(async () => {
    fireEvent.click(trigger);
  });
  const dialog = screen.getByRole("alertdialog", { name: messages.cancel });
  expect(dialog.textContent).toContain(messages.cancelConfirm);
  expect(confirmCalled).toBe(false);

  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", { name: messages.close }),
    );
  });
  expect(actions).toHaveLength(0);

  await act(async () => {
    fireEvent.click(trigger);
  });
  const reopened = screen.getByRole("alertdialog", { name: messages.cancel });
  await act(async () => {
    fireEvent.click(
      within(reopened).getByRole("button", { name: messages.cancel }),
    );
  });
  await waitFor(() =>
    expect(actions).toEqual([
      expect.objectContaining({ runId: "run-active", action: Action.CANCEL }),
    ]),
  );
  expect(confirmCalled).toBe(false);
});

test("confirms memory deletion with AlertDialog instead of window.confirm", async () => {
  let confirmCalled = false;
  window.confirm = () => {
    confirmCalled = true;
    return true;
  };
  const saved: SaveMemoryRequest[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({
      memories: [{ revision: 3, markdown: "Important notes" }],
    }),
    saveMemory: (request) => {
      saved.push(request);
      return {};
    },
  });

  await screen.findByDisplayValue("Important notes");
  const trigger = screen.getByRole("button", { name: messages.delete });
  await act(async () => {
    fireEvent.click(trigger);
  });
  const dialog = screen.getByRole("alertdialog", { name: messages.delete });
  expect(dialog.textContent).toContain(messages.deleteConfirm);
  expect(confirmCalled).toBe(false);

  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", { name: messages.close }),
    );
  });
  expect(saved).toHaveLength(0);

  await act(async () => {
    fireEvent.click(trigger);
  });
  const reopened = screen.getByRole("alertdialog", { name: messages.delete });
  await act(async () => {
    fireEvent.click(
      within(reopened).getByRole("button", { name: messages.delete }),
    );
  });
  await waitFor(() =>
    expect(saved).toEqual([
      expect.objectContaining({
        workflowId: "workflow",
        revision: 3,
        markdown: "",
      }),
    ]),
  );
  expect(confirmCalled).toBe(false);
});

test("restores a useful keyboard focus target after confirming memory deletion", async () => {
  const saved: SaveMemoryRequest[] = [];
  let head = { revision: 1, markdown: "Notes" };
  let rejectNext = true;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: head.markdown ? [head] : [] }),
    saveMemory: (request) => {
      saved.push(request);
      if (rejectNext) {
        rejectNext = false;
        throw new ConnectError("invalid memory document", Code.InvalidArgument);
      }
      head = { revision: 2, markdown: request.markdown };
      return { memory: head };
    },
  });
  await screen.findByDisplayValue("Notes");
  const remove = screen.getByRole("button", { name: messages.delete });
  const openWithEnter = async () => {
    remove.focus();
    expect(document.activeElement).toBe(remove);
    await act(async () => {
      fireEvent.keyDown(remove, { key: "Enter" });
      fireEvent.click(remove);
    });
    return screen.findByRole("alertdialog", { name: messages.delete });
  };
  const confirmWithKeyboard = async () => {
    const dialog = await openWithEnter();
    const close = within(dialog).getByRole("button", { name: messages.close });
    await waitFor(() => expect(document.activeElement).toBe(close));
    const confirm = within(dialog).getByRole("button", {
      name: messages.delete,
    });
    await act(async () => {
      fireEvent.keyDown(close, { key: "Tab" });
      confirm.focus();
      expect(document.activeElement).toBe(confirm);
      fireEvent.keyDown(confirm, { key: "Enter" });
      fireEvent.click(confirm);
    });
  };

  // Escape closes the prompt without a request and restores Delete memory.
  const escaped = await openWithEnter();
  const close = within(escaped).getByRole("button", { name: messages.close });
  await waitFor(() => expect(document.activeElement).toBe(close));
  await act(async () => {
    fireEvent.keyDown(close, { key: "Escape" });
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(remove));
  expect(saved).toHaveLength(0);

  // A rejected deletion keeps the document and focuses its error.
  await confirmWithKeyboard();
  await waitFor(() => expect(saved).toHaveLength(1));
  const error = await screen.findByText(/invalid memory document/);
  const errorArea = error.closest("div[tabindex='-1']");
  expect(errorArea).not.toBeNull();
  await waitFor(() => expect(document.activeElement).toBe(errorArea));

  // A successful deletion removes Delete memory and focuses the editor.
  await confirmWithKeyboard();
  await waitFor(() => expect(saved).toHaveLength(2));
  const editor = screen.getByLabelText("Markdown");
  await waitFor(() => expect((editor as HTMLTextAreaElement).value).toBe(""));
  expect(screen.queryByRole("button", { name: messages.delete })).toBeNull();
  await waitFor(() => expect(document.activeElement).toBe(editor));
});

test("drops the cached results of earlier searches when the memory is deleted", async () => {
  let head = { revision: 2, markdown: "Current notes" };
  let deleted = false;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: ({ query }) => {
      // After the deletion, a search read fails like a slow or lost request.
      if (query && deleted) throw new ConnectError("offline", Code.Unavailable);
      return {
        memories: query ? [{ revision: 1, markdown: "Prior content" }] : [head],
      };
    },
    saveMemory: (request) => {
      deleted = !request.markdown;
      head = { revision: 3, markdown: request.markdown };
      return { memory: head };
    },
  });
  await screen.findByDisplayValue("Current notes");
  const search = (value: string) => {
    enter(messages.search, value);
    fireEvent.click(screen.getByRole("button", { name: messages.search }));
  };
  search("Prior");
  await screen.findByText("Prior content", { selector: "pre" });
  // Clearing the query makes the search inactive but keeps its result cached.
  enter(messages.search, "");
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: messages.delete }));
  });
  await act(async () => {
    fireEvent.click(
      within(screen.getByRole("alertdialog")).getByRole("button", {
        name: messages.delete,
      }),
    );
  });
  await waitFor(() =>
    expect(
      (screen.getByLabelText("Markdown") as HTMLTextAreaElement).value,
    ).toBe(""),
  );
  search("Prior");
  await screen.findByText(/offline/);
  expect(screen.queryByText("Prior content")).toBeNull();
  expect(screen.queryByText(messages.empty)).toBeNull();
});

test("keeps retry available until both memory reads recover after deletion", async () => {
  let head = { revision: 2, markdown: "Current notes" };
  let currentOffline = false;
  let searchError = "";
  const reads: string[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: ({ query }) => {
      reads.push(query);
      if (query && searchError)
        throw new ConnectError(searchError, Code.Internal);
      if (!query && currentOffline)
        throw new ConnectError("document offline", Code.Internal);
      return { memories: head.markdown ? [head] : [] };
    },
    saveMemory: (request) => {
      head = { revision: head.revision + 1, markdown: request.markdown };
      currentOffline = true;
      searchError = "search offline";
      return { memory: head };
    },
  });
  await screen.findByDisplayValue("Current notes");
  enter(messages.search, "notes");
  fireEvent.click(screen.getByRole("button", { name: messages.search }));
  await screen.findByText("Current notes", { selector: "pre" });
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: messages.delete }));
  });
  await act(async () => {
    fireEvent.click(
      within(screen.getByRole("alertdialog")).getByRole("button", {
        name: messages.delete,
      }),
    );
  });
  await screen.findByText(messages.savedNotRefreshed);
  await screen.findByText(/search offline/);
  expect(screen.queryByText("Current notes", { selector: "pre" })).toBeNull();

  const retry = async () => {
    reads.length = 0;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: messages.retry }));
    });
    expect(reads).toEqual(expect.arrayContaining(["", "notes"]));
  };
  currentOffline = false;
  searchError = "search still offline";
  await retry();
  await screen.findByText(/search still offline/);
  expect(screen.queryByText("Current notes", { selector: "pre" })).toBeNull();
  expect(screen.getByRole("button", { name: messages.retry })).toHaveProperty(
    "disabled",
    false,
  );

  searchError = "";
  await retry();
  await screen.findByText(messages.empty);
  expect(screen.queryByText("Current notes", { selector: "pre" })).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("keeps the memory deletion prompt closed after its document disappears and returns", async () => {
  let head = { revision: 1, markdown: "Notes" };
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
  });
  await screen.findByDisplayValue("Notes");
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: messages.delete }));
  });
  screen.getByRole("alertdialog", { name: messages.delete });
  // Another client deletes the document, then writes a new one.
  const refresh = async () => {
    await act(async () => {
      // React Query reads again when the page becomes visible.
      fireEvent(window, new Event("visibilitychange"));
    });
  };
  head = { revision: 2, markdown: "" };
  await refresh();
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  head = { revision: 3, markdown: "Recreated" };
  await refresh();
  await screen.findByDisplayValue("Recreated");
  expect(screen.queryByRole("alertdialog")).toBeNull();
});

test("closes the memory deletion prompt when another client saves a newer revision", async () => {
  let head = { revision: 2, markdown: "Reviewed notes" };
  const saved: SaveMemoryRequest[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
    saveMemory: (request) => {
      saved.push(request);
      return {};
    },
  });
  await screen.findByDisplayValue("Reviewed notes");
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: messages.delete }));
  });
  screen.getByRole("alertdialog", { name: messages.delete });
  // Another tab saves revision 3 while the prompt is open.
  head = { revision: 3, markdown: "Unreviewed notes" };
  await act(async () => {
    fireEvent(window, new Event("visibilitychange"));
  });
  await screen.findByDisplayValue("Unreviewed notes");
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(saved).toHaveLength(0);
  // A new prompt reviews the newer revision.
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: messages.delete }));
  });
  await act(async () => {
    fireEvent.click(
      within(screen.getByRole("alertdialog")).getByRole("button", {
        name: messages.delete,
      }),
    );
  });
  await waitFor(() =>
    expect(saved).toEqual([
      expect.objectContaining({ revision: 3, markdown: "" }),
    ]),
  );
});

test("disables memory save and delete while the draft shows an older revision", async () => {
  let head = { revision: 1, markdown: "Reviewed notes" };
  const saved: SaveMemoryRequest[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
    saveMemory: (request) => {
      saved.push(request);
      return {};
    },
  });
  await screen.findByDisplayValue("Reviewed notes");
  enter("Markdown", "unsaved draft");
  // Another tab saves revision 2 while the textarea still shows the draft.
  head = { revision: 2, markdown: "Unreviewed notes" };
  await act(async () => {
    fireEvent(window, new Event("visibilitychange"));
  });
  await screen.findByText(messages.changed);
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  const remove = screen.getByRole("button", {
    name: messages.delete,
  }) as HTMLButtonElement;
  expect(save.disabled).toBe(true);
  expect(remove.disabled).toBe(true);
  fireEvent.click(save);
  await act(async () => {});
  expect(saved).toHaveLength(0);
  // Discarding the draft shows the newer revision and enables a deletion of it.
  fireEvent.click(screen.getByRole("button", { name: messages.discard }));
  await screen.findByDisplayValue("Unreviewed notes");
  await waitFor(() => expect(remove.disabled).toBe(false));
  expect(screen.queryByText(messages.changed)).toBeNull();
  // A fresh edit reconciles the draft with the newer revision.
  enter("Markdown", "newer notes");
  fireEvent.click(save);
  await waitFor(() =>
    expect(saved).toEqual([
      expect.objectContaining({ revision: 2, markdown: "newer notes" }),
    ]),
  );
});

test.each([
  [3, false],
  [4, false],
  [3, true],
  [4, true],
] as const)(
  "keeps memory revision %i open and selected across a page shift (compact %s)",
  async (revision, compact) => {
    stubMatchMedia((query) => compact && query.includes("max-width: 760px"));
    const memories = Array.from({ length: 22 }, (_, i) => ({
      revision: 22 - i,
      markdown: `Notes ${22 - i}`,
    }));
    mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
      listMemory: ({ pageToken }) => ({
        memories: pageToken ? memories.slice(20) : memories.slice(0, 20),
        nextPageToken: pageToken ? "" : "older",
      }),
    });
    const markdown = await screen.findByText(`Notes ${revision}`);
    const details = markdown.closest("details")!;
    const summary = details.querySelector("summary")!;
    summary.focus();
    fireEvent.click(summary);
    const selection = window.getSelection()!;
    selection.selectAllChildren(markdown);
    function expectReadingPosition() {
      expect(details.isConnected).toBe(true);
      expect(details.open).toBe(true);
      expect(document.activeElement).toBe(summary);
      expect(selection.toString()).toBe(`Notes ${revision}`);
    }
    expectReadingPosition();

    memories.unshift({ revision: 23, markdown: "Notes 23" });
    await act(async () => {
      onlineManager.setOnline(false);
      onlineManager.setOnline(true);
    });
    await screen.findByDisplayValue("Notes 23");
    expectReadingPosition();

    fireEvent.click(screen.getByRole("button", { name: messages.more }));
    await screen.findByText("Notes 1");
    expectReadingPosition();
    expect(
      screen.getAllByText(/^Notes \d+$/, { selector: "pre" }),
    ).toHaveLength(23);
  },
);

test("does not restore an open memory revision after its history was replaced", async () => {
  let memories = [{ revision: 1, markdown: "Old notes" }];
  const client = mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({
      memories: memories.slice(0, 20),
      nextPageToken: memories.length > 20 ? "older" : "",
    }),
  });
  const old = await screen.findByText("Old notes", { selector: "pre" });
  fireEvent.click(old.closest("details")!.querySelector("summary")!);
  // Another client deletes the history and creates a new document.
  memories = [{ revision: 3, markdown: "New notes" }];
  await client.invalidateQueries();
  await screen.findByDisplayValue("New notes");
  expect(screen.queryByText("Old notes")).toBeNull();

  memories = Array.from({ length: 21 }, (_, i) => ({
    revision: 24 - i,
    markdown: `New notes ${24 - i}`,
  })).concat(memories);
  await client.invalidateQueries();
  await screen.findByDisplayValue("New notes 24");
  expect(screen.queryByText("Old notes")).toBeNull();
});

test("follows a newer memory revision after the owner restores the original text", async () => {
  let head = { revision: 1, markdown: "Original notes" };
  const saved: SaveMemoryRequest[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
    saveMemory: (request) => {
      saved.push(request);
      throw new ConnectError("invalid memory document", Code.InvalidArgument);
    },
  });
  await screen.findByDisplayValue("Original notes");
  enter("Markdown", "Temporary edit");
  enter("Markdown", "Original notes");
  // Restoring the saved text leaves no draft to submit.
  expect(screen.queryByRole("button", { name: messages.discard })).toBeNull();
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);
  // Another client saves revision 2 before the owner returns to the view.
  head = { revision: 2, markdown: "Newer notes" };
  await act(async () => {
    fireEvent(window, new Event("visibilitychange"));
  });
  await screen.findByDisplayValue("Newer notes");
  expect(screen.queryByText(messages.changed)).toBeNull();
  expect(screen.queryByText(/invalid memory document/)).toBeNull();
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(save.disabled).toBe(true);
  fireEvent.click(save);
  await act(async () => {});
  expect(saved).toHaveLength(0);
});

test("clears a draft that matches a newer memory revision before another refresh", async () => {
  let head = { revision: 1, markdown: "Original notes" };
  const saved: SaveMemoryRequest[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
    saveMemory: (request) => {
      saved.push(request);
      head = { revision: request.revision + 1, markdown: request.markdown };
      return { memory: head };
    },
  });
  await screen.findByDisplayValue("Original notes");
  enter("Markdown", "Draft B");
  // Another client saves the same text as revision 2.
  head = { revision: 2, markdown: "Draft B" };
  await act(async () => {
    fireEvent(window, new Event("visibilitychange"));
  });
  await screen.findByDisplayValue("Draft B");
  expect(screen.queryByText(messages.changed)).toBeNull();
  expect(screen.queryByRole("button", { name: messages.discard })).toBeNull();
  // A later refresh loads revision 3. The cleared draft must not return.
  head = { revision: 3, markdown: "Revision C" };
  await act(async () => {
    fireEvent(window, new Event("visibilitychange"));
  });
  await screen.findByDisplayValue("Revision C");
  expect(screen.queryByText(messages.changed)).toBeNull();
  expect(screen.queryByRole("button", { name: messages.discard })).toBeNull();
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(save.disabled).toBe(true);
  fireEvent.click(save);
  await act(async () => {});
  expect(saved).toHaveLength(0);
  const remove = screen.getByRole("button", {
    name: messages.delete,
  }) as HTMLButtonElement;
  expect(remove.disabled).toBe(false);
  await act(async () => {
    fireEvent.click(remove);
  });
  await act(async () => {
    fireEvent.click(
      within(
        screen.getByRole("alertdialog", { name: messages.delete }),
      ).getByRole("button", { name: messages.delete }),
    );
  });
  await waitFor(() =>
    expect(saved).toEqual([
      expect.objectContaining({
        workflowId: "workflow",
        revision: 3,
        markdown: "",
      }),
    ]),
  );
});

test("clears a rejected save error when a matching draft is cleared", async () => {
  let head = { revision: 1, markdown: "Original notes" };
  let saves = 0;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
    saveMemory: (request) => {
      saves += 1;
      if (request.revision !== head.revision)
        throw new ConnectError("memory changed", Code.Aborted);
      return {};
    },
  });
  await screen.findByDisplayValue("Original notes");
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  enter("Markdown", "Shared text");
  // Another client saves the same text just before this client submits.
  head = { revision: 2, markdown: "Shared text" };
  fireEvent.click(save);
  // The rejected save refreshes to revision 2 and clears the matching draft.
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: messages.discard })).toBeNull(),
  );
  expect(saves).toBe(1);
  expect(screen.getByDisplayValue("Shared text")).toBeTruthy();
  await waitFor(() => expect(screen.queryByText(/memory changed/)).toBeNull());
  expect(screen.queryByText(messages.changed)).toBeNull();
});

test("does not save a memory document over 64 KiB of UTF-8", async () => {
  const saved: SaveMemoryRequest[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [{ revision: 1, markdown: "Notes" }] }),
    saveMemory: (request) => {
      saved.push(request);
      return {};
    },
  });
  await screen.findByDisplayValue("Notes");
  const editor = screen.getByLabelText("Markdown");
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  for (const value of ["a".repeat(65536), "é".repeat(32768)]) {
    enter("Markdown", value);
    expect(editor.getAttribute("aria-invalid")).toBe("false");
    expect(editor.getAttribute("aria-describedby")).toBeNull();
    expect(save.disabled).toBe(false);
    expect(screen.queryByText(messages.memoryTooLarge)).toBeNull();
  }
  // The server counts bytes, so 32,769 two-byte characters are too long.
  for (const value of ["a".repeat(65537), "é".repeat(32769)]) {
    enter("Markdown", value);
    expect(editor.getAttribute("aria-invalid")).toBe("true");
    const error = screen.getByText(messages.memoryTooLarge);
    expect(editor.getAttribute("aria-describedby")).toBe(error.id);
    expect(save.disabled).toBe(true);
    fireEvent.click(save);
    fireEvent.submit(save.form ?? editor);
  }
  expect(saved).toHaveLength(0);
  enter("Markdown", "Shorter");
  expect(save.disabled).toBe(false);
  expect(editor.getAttribute("aria-describedby")).toBeNull();
  expect(screen.queryByText(messages.memoryTooLarge)).toBeNull();
  fireEvent.click(save);
  await waitFor(() => expect(saved).toHaveLength(1));
});

test("suppresses autoFocus on compact or coarse-pointer viewports in Editor and MemoryPanel", async () => {
  stubMatchMedia((query) => query.includes("pointer: coarse"));
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [] }),
    listRunnerProfiles: () => ({ profiles: [] }),
  });
  const nameInput = await screen.findByLabelText(messages.name);
  expect(document.activeElement).not.toBe(nameInput);

  cleanup();
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [{ revision: 1, markdown: "Notes" }] }),
  });
  const markdownInput = await screen.findByLabelText("Markdown");
  expect(document.activeElement).not.toBe(markdownInput);
});

test("keeps the focused memory search visible when the loaded editor appears on a compact screen", async () => {
  stubMatchMedia((query) => query.includes("max-width: 760px"));
  const scrolled: { target: Element; options?: ScrollIntoViewOptions }[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (
    options?: ScrollIntoViewOptions,
  ) {
    scrolled.push({ target: this, options });
  };
  let release: (() => void) | undefined;
  let requested = false;
  try {
    mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
      listMemory: async () => {
        requested = true;
        await new Promise<void>((resolve) => {
          release = resolve;
        });
        return { memories: [{ revision: 1, markdown: "Loaded notes" }] };
      },
    });
    const search = screen.getByLabelText(messages.search) as HTMLInputElement;
    expect(screen.queryByLabelText("Markdown")).toBeNull();
    await waitFor(() => expect(requested).toBe(true));
    search.focus();
    fireEvent.change(search, { target: { value: "first" } });
    expect(document.activeElement).toBe(search);
    expect(scrolled).toEqual([]);

    await act(async () => release?.());

    expect(await screen.findByLabelText("Markdown")).toBeTruthy();
    expect(document.activeElement).toBe(search);
    expect(search.value).toBe("first");
    expect(scrolled).toContainEqual({
      target: search,
      options: { block: "nearest" },
    });
  } finally {
    Element.prototype.scrollIntoView = original;
  }
});

test.each(["wide", "compact"])(
  "keeps typing in the memory revision search when the loaded document arrives on a %s viewport",
  async (viewport) => {
    stubMatchMedia(
      (query) => viewport === "compact" && query.includes("max-width: 760px"),
    );
    const saved: SaveMemoryRequest[] = [];
    let requested = false;
    let release: (() => void) | undefined;
    mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
      listMemory: async () => {
        requested = true;
        await new Promise<void>((resolve) => {
          release = resolve;
        });
        return { memories: [{ revision: 1, markdown: "Original text" }] };
      },
      saveMemory: (request) => {
        saved.push(request);
        return {};
      },
    });
    const search = screen.getByLabelText(messages.search) as HTMLInputElement;
    expect(screen.queryByLabelText("Markdown")).toBeNull();
    await waitFor(() => expect(requested).toBe(true));
    search.focus();
    fireEvent.change(search, { target: { value: "first" } });
    expect(document.activeElement).toBe(search);
    expect(search.value).toBe("first");

    await act(async () => release?.());

    const editor = (await screen.findByLabelText(
      "Markdown",
    )) as HTMLTextAreaElement;
    expect(editor.value).toBe("Original text");
    expect(document.activeElement).toBe(search);
    expect(search.value).toBe("first");

    fireEvent.change(search, { target: { value: "first second" } });
    expect(document.activeElement).toBe(search);
    expect(search.value).toBe("first second");
    expect(editor.value).toBe("Original text");
    const save = screen.getByRole("button", {
      name: messages.save,
    }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    expect(screen.queryByRole("button", { name: messages.discard })).toBeNull();
    expect(saved).toEqual([]);
  },
);

test("associates run and memory validation messages with their invalid fields", async () => {
  const searches: string[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({
      workflows: [{ workflowId: "one", name: "Check" }],
    }),
    listRuns: () => ({
      runs: [{ runId: "run-1", status: Status.WAITING }],
    }),
    getRun: () => ({
      run: {
        runId: "run-1",
        status: Status.WAITING,
        steps: [
          {
            stepId: "evt-1",
            kind: Kind.EVENT,
            name: "Build",
            status: Status.WAITING,
          },
          {
            stepId: "evt-2",
            kind: Kind.EVENT,
            name: "Deploy",
            status: Status.WAITING,
          },
        ],
      },
    }),
    listMemory: ({ query }) => {
      searches.push(query);
      return { memories: [{ revision: 1, markdown: "Notes" }] };
    },
  });

  await screen.findAllByRole("button", { name: messages.send });
  const start = screen.getByRole("textbox", { name: messages.runInput });
  const events = [
    screen.getByRole("textbox", {
      name: `${messages.eventInput} 1 Build Event Waiting`,
    }),
    screen.getByRole("textbox", {
      name: `${messages.eventInput} 2 Deploy Event Waiting`,
    }),
  ];
  const fields = [start, ...events];
  for (const field of fields) {
    fireEvent.change(field, { target: { value: "{bad" } });
  }

  const errors = screen.getAllByText(messages.invalidJson);
  expect(errors).toHaveLength(3);
  for (const error of errors) {
    expect(error.closest(".row.start")).toBeNull();
    expect(error.classList.contains("field-error")).toBe(true);
  }
  const describedBy = fields.map((input) =>
    input.getAttribute("aria-describedby"),
  );
  expect(new Set(describedBy).size).toBe(3);
  for (const [index, input] of fields.entries()) {
    expect(input.getAttribute("aria-invalid")).toBe("true");
    const error = errors.find((item) => item.id === describedBy[index]);
    expect(error?.textContent).toBe(messages.invalidJson);
  }
  fireEvent.change(start, { target: { value: "{}" } });
  expect(start.getAttribute("aria-describedby")).toBeNull();
  expect(screen.getAllByText(messages.invalidJson)).toHaveLength(2);

  tab(messages.memory);
  await screen.findByDisplayValue("Notes");
  const search = screen.getByLabelText(messages.search);
  enter(messages.search, "a".repeat(513));
  fireEvent.click(screen.getByRole("button", { name: messages.search }));
  const searchError = await screen.findByText(messages.searchTooLong);
  expect(search.getAttribute("aria-invalid")).toBe("true");
  expect(search.getAttribute("aria-describedby")).toBe(searchError.id);
  expect(searches).toEqual([""]);
});

test("discarding a rejected memory draft clears its error and restores the saved document", async () => {
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [{ revision: 1, markdown: "beta" }] }),
    saveMemory: () => {
      throw new ConnectError("invalid memory document", Code.InvalidArgument);
    },
  });
  await screen.findByDisplayValue("beta");
  enter("Markdown", "too long");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await screen.findByText(/invalid memory document/);
  fireEvent.click(screen.getByRole("button", { name: messages.discard }));
  await screen.findByDisplayValue("beta");
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
});

test("brings a rejected memory save into view and keeps focus on its error while the editor is scrolled", async () => {
  const memories = Array.from({ length: 20 }, (_, index) => ({
    revision: 20 - index,
    markdown: index === 0 ? "Current notes" : `Revision ${20 - index}`,
  }));
  let finish: (() => void) | undefined;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories }),
    saveMemory: async () => {
      await new Promise<void>((resolve) => {
        finish = resolve;
      });
      throw new ConnectError("invalid memory document", Code.InvalidArgument);
    },
  });
  await screen.findByDisplayValue("Current notes");
  expect(
    screen.getAllByText(/^(Current notes|Revision \d+)$/, { selector: "pre" }),
  ).toHaveLength(20);
  enter("Markdown", "Draft to reject");
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  const scrolled: { target: Element; options?: ScrollIntoViewOptions }[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (
    options?: ScrollIntoViewOptions,
  ) {
    scrolled.push({ target: this, options });
  };
  const previousBodyTabIndex = document.body.getAttribute("tabindex");
  document.body.tabIndex = -1;
  try {
    save.focus();
    fireEvent.click(save);
    await waitFor(() => expect(finish).toBeDefined());
    await waitFor(() => expect(save.disabled).toBe(true));
    // Model the browser leaving disabled Save and dropping focus to the body.
    document.body.focus();
    expect(document.activeElement).toBe(document.body);

    await act(async () => finish?.());

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("invalid memory document");
    const errorArea = alert.closest("div[tabindex='-1']");
    expect(errorArea).not.toBeNull();
    expect(document.activeElement).toBe(errorArea);
    expect(scrolled).toContainEqual({
      target: errorArea,
      options: { block: "nearest" },
    });
    expect(
      (screen.getByLabelText("Markdown") as HTMLTextAreaElement).value,
    ).toBe("Draft to reject");
    expect(save.disabled).toBe(false);
  } finally {
    Element.prototype.scrollIntoView = original;
    if (previousBodyTabIndex === null)
      document.body.removeAttribute("tabindex");
    else document.body.setAttribute("tabindex", previousBodyTabIndex);
  }
});

test("returns focus to the memory editor after saving or discarding a draft and focuses a rejected save error", async () => {
  let head = { revision: 1, markdown: "Revision 1" };
  let finishSave: (() => void) | undefined;
  let reject = false;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
    saveMemory: async ({ markdown }) => {
      if (reject) {
        reject = false;
        throw new ConnectError("invalid memory document", Code.InvalidArgument);
      }
      await new Promise<void>((resolve) => {
        finishSave = resolve;
      });
      head = { revision: head.revision + 1, markdown };
      return { memory: head };
    },
  });
  await screen.findByDisplayValue("Revision 1");
  const editor = screen.getByLabelText("Markdown") as HTMLTextAreaElement;
  const activate = async (name: string) => {
    const button = screen.getByRole("button", { name }) as HTMLButtonElement;
    button.focus();
    expect(document.activeElement).toBe(button);
    await act(async () => {
      fireEvent.keyDown(button, { key: "Enter" });
      fireEvent.click(button);
    });
    return button;
  };

  // Discarding a draft removes Discard changes and returns focus to the editor.
  enter("Markdown", "Discard me");
  await activate(messages.discard);
  await screen.findByDisplayValue("Revision 1");
  await waitFor(() => expect(document.activeElement).toBe(editor));

  // Saving disables Save and the editor while pending. Once the save settles,
  // the editor has focus again although Save stays disabled and Discard is gone.
  enter("Markdown", "Saved draft");
  const save = await activate(messages.save);
  await waitFor(() => expect(finishSave).toBeDefined());
  await waitFor(() => expect(save.disabled).toBe(true));
  document.body.focus();
  expect(document.activeElement).toBe(document.body);
  await act(async () => finishSave?.());
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: messages.discard })).toBeNull(),
  );
  await screen.findByText("Saved draft", { selector: "pre" });
  await waitFor(() => expect(document.activeElement).toBe(editor));
  expect(editor.value).toBe("Saved draft");

  // A rejected save keeps the draft and focuses its error.
  reject = true;
  enter("Markdown", "Rejected draft");
  await activate(messages.save);
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("invalid memory document");
  const errorArea = alert.closest("div[tabindex='-1']");
  expect(errorArea).not.toBeNull();
  await waitFor(() => expect(document.activeElement).toBe(errorArea));
  expect(editor.value).toBe("Rejected draft");
});

test("discarding a conflicting memory draft shows the newer revision and saves against it", async () => {
  let head = { revision: 1, markdown: "revision A" };
  const revisions: number[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => ({ memories: [head] }),
    saveMemory: ({ revision, markdown }) => {
      revisions.push(revision);
      if (revision !== head.revision)
        throw new ConnectError("memory changed", Code.Aborted);
      head = { revision: revision + 1, markdown };
      return { memory: head };
    },
  });
  await screen.findByDisplayValue("revision A");
  enter("Markdown", "stale draft");
  head = { revision: 2, markdown: "revision C" };
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  // The conflict loads the newer revision but keeps the draft for copying.
  await screen.findByText(messages.changed);
  expect(screen.getByDisplayValue("stale draft")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: messages.discard }));
  await screen.findByDisplayValue("revision C");
  expect(screen.queryByRole("alert")).toBeNull();
  enter("Markdown", "revision D");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() => expect(revisions).toEqual([1, 2]));
  await screen.findByDisplayValue("revision D");
  expect(screen.queryByRole("alert")).toBeNull();
});

test("surfaces a failed memory refresh after a save conflict and retries it with the draft kept", async () => {
  let head = { revision: 1, markdown: "revision A" };
  let offline = false;
  let reads = 0;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => {
      reads += 1;
      if (offline) throw new ConnectError("refresh failed", Code.Internal);
      return { memories: [head] };
    },
    saveMemory: () => {
      head = { revision: 2, markdown: "revision C" };
      offline = true;
      throw new ConnectError("memory changed", Code.Aborted);
    },
  });
  await screen.findByDisplayValue("revision A");
  enter("Markdown", "stale draft");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await screen.findByText(messages.conflictNotRefreshed);
  const editor = screen.getByLabelText("Markdown") as HTMLTextAreaElement;
  expect(editor.value).toBe("stale draft");
  expect(screen.queryByText(messages.savedNotRefreshed)).toBeNull();
  expect(screen.queryByText(/refresh failed/)).toBeNull();
  expect(screen.getAllByRole("button", { name: messages.retry })).toHaveLength(
    1,
  );
  offline = false;
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  await waitFor(() =>
    expect(screen.queryByText(messages.conflictNotRefreshed)).toBeNull(),
  );
  expect(editor.value).toBe("stale draft");
  await screen.findByText(messages.changed);
  expect(screen.getByText("revision C", { selector: "pre" })).toBeTruthy();
  expect(reads).toBe(3);
});

test("refreshes an active memory search when discarding a draft", async () => {
  let revisions = [{ revision: 1, markdown: "example notes" }];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: ({ query }) => ({
      memories: revisions.filter(
        (item) => !query || item.markdown.includes(query),
      ),
    }),
  });
  await screen.findByDisplayValue("example notes");
  enter(messages.search, "example");
  fireEvent.click(screen.getByRole("button", { name: messages.search }));
  await screen.findByText("example notes", { selector: "pre" });
  enter("Markdown", "draft");
  revisions = [{ revision: 2, markdown: "example newer" }, ...revisions];
  fireEvent.click(screen.getByRole("button", { name: messages.discard }));
  await screen.findByDisplayValue("example newer");
  await screen.findByText("example newer", { selector: "pre" });
  expect(screen.getByText("example notes", { selector: "pre" })).toBeTruthy();
  // Another client deletes the document while the draft is open.
  enter("Markdown", "another draft");
  revisions = [{ revision: 3, markdown: "" }];
  fireEvent.click(screen.getByRole("button", { name: messages.discard }));
  await screen.findByText(messages.empty);
  expect(screen.queryByText("example newer", { selector: "pre" })).toBeNull();
  expect(screen.queryByText("example notes", { selector: "pre" })).toBeNull();
});

test("keeps the submitted memory draft when a save omits the revision and the refresh fails", async () => {
  let history = [{ revision: 1, markdown: "Reviewed notes" }];
  let offline = false;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => {
      if (offline) throw new ConnectError("offline", Code.Unavailable);
      return { memories: history };
    },
    saveMemory: ({ markdown }) => {
      history = [{ revision: history[0].revision + 1, markdown }, ...history];
      offline = true;
      return {};
    },
  });
  await screen.findByDisplayValue("Reviewed notes");
  enter("Markdown", "Submitted notes");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await screen.findByText(messages.savedRevisionUnavailable);
  let editor = screen.getByLabelText("Markdown") as HTMLTextAreaElement;
  expect(editor.value).toBe("Submitted notes");
  expect(screen.getByRole("button", { name: messages.discard })).toBeTruthy();
  // The history still shows the previous revision until a read verifies the save.
  expect(
    screen.queryAllByText("Reviewed notes", { selector: "pre" }),
  ).toHaveLength(1);
  offline = false;
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  await waitFor(() =>
    expect(screen.queryByText(messages.savedRevisionUnavailable)).toBeNull(),
  );
  editor = screen.getByLabelText("Markdown") as HTMLTextAreaElement;
  expect(editor.value).toBe("Submitted notes");
  expect(screen.queryByRole("button", { name: messages.discard })).toBeNull();
  expect(screen.getByText("Submitted notes", { selector: "pre" })).toBeTruthy();
  expect(screen.getByText("Reviewed notes", { selector: "pre" })).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test.each(["processed update", ""])(
  "keeps a confirmed memory save of %j visible when the history refresh fails",
  async (markdown) => {
    let head = { revision: 1, markdown: "test fresh" };
    let offline = false;
    mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
      listMemory: () => {
        if (offline) throw new ConnectError("offline", Code.Unavailable);
        return { memories: [head] };
      },
      saveMemory: (request) => {
        head = { revision: 2, markdown: request.markdown };
        offline = true;
        return { memory: head };
      },
    });
    await screen.findByDisplayValue("test fresh");
    if (markdown) {
      enter("Markdown", markdown);
      fireEvent.click(screen.getByRole("button", { name: messages.save }));
    } else {
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: messages.delete }));
      });
      await act(async () => {
        fireEvent.click(
          within(screen.getByRole("alertdialog")).getByRole("button", {
            name: messages.delete,
          }),
        );
      });
    }
    await screen.findByText(messages.savedNotRefreshed);
    const editor = screen.getByLabelText("Markdown") as HTMLTextAreaElement;
    expect(editor.value).toBe(markdown);
    expect(screen.queryByText(/offline/)).toBeNull();
    // A deletion removes the earlier revisions from the shown history.
    expect(
      screen.queryAllByText("test fresh", { selector: "pre" }),
    ).toHaveLength(markdown ? 1 : 0);
    offline = false;
    fireEvent.click(screen.getByRole("button", { name: messages.retry }));
    await waitFor(() =>
      expect(screen.queryByText(messages.savedNotRefreshed)).toBeNull(),
    );
    expect(editor.value).toBe(markdown);
    expect(screen.queryByRole("alert")).toBeNull();
  },
);

test.each([
  ["memory", "wide"],
  ["memory", "compact"],
  ["runs", "wide"],
  ["runs", "compact"],
  ["another workflow", "wide"],
  ["another workflow", "compact"],
] as const)(
  "keeps the saved memory confirmation and retry when the save finishes on %s on a %s viewport",
  async (leave, viewport) => {
    if (viewport === "compact")
      stubMatchMedia((query) => query.includes("max-width: 900px"));
    let memories = [{ revision: 1, markdown: "Original notes" }];
    let failReads = false;
    const saved: SaveMemoryRequest[] = [];
    let finishSave: (() => void) | undefined;
    const client = mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({
        workflows: [
          savedWorkflow("one", "First"),
          savedWorkflow("two", "Second"),
        ],
      }),
      listRuns: () => ({ runs: [] }),
      listMemory: ({ workflowId }) => {
        if (workflowId !== "one") return { memories: [] };
        if (failReads)
          throw new ConnectError("history offline", Code.Unavailable);
        return { memories };
      },
      saveMemory: async (request) => {
        saved.push(request);
        await new Promise<void>((resolve) => {
          finishSave = resolve;
        });
        const memory = { revision: 2, markdown: request.markdown };
        memories = [memory, ...memories];
        return { memory };
      },
    });
    await screen.findByRole("heading", { name: "First" });
    tab(messages.memory);
    await screen.findByDisplayValue("Original notes");
    enter("Markdown", "Saved notes");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await waitFor(() => expect(finishSave).toBeDefined());
    if (leave === "runs") {
      tab(messages.runs);
    } else if (leave === "another workflow") {
      fireEvent.click(screen.getByRole("button", { name: /^Second/ }));
      await screen.findByRole("heading", { name: "Second" });
    }
    failReads = true;
    await act(async () => finishSave?.());
    await waitFor(() => expect(client.isMutating()).toBe(0));
    if (leave === "another workflow") {
      fireEvent.click(screen.getByRole("button", { name: /^First/ }));
      await screen.findByRole("heading", { name: "First" });
      tab(messages.memory);
    } else if (leave === "runs") {
      tab(messages.memory);
    }
    const editor = (await screen.findByDisplayValue(
      "Saved notes",
    )) as HTMLTextAreaElement;
    await screen.findByText(messages.savedNotRefreshed);
    expect(screen.queryByText(/history offline/)).toBeNull();
    expect(
      screen.getAllByRole("button", { name: messages.retry }),
    ).toHaveLength(1);
    expect(editor.value).toBe("Saved notes");
    expect(saved).toEqual([
      expect.objectContaining({
        workflowId: "one",
        revision: 1,
        markdown: "Saved notes",
      }),
    ]);
    failReads = false;
    fireEvent.click(screen.getByRole("button", { name: messages.retry }));
    await waitFor(() =>
      expect(screen.queryByText(messages.savedNotRefreshed)).toBeNull(),
    );
    expect(editor.value).toBe("Saved notes");
    await screen.findByText("Saved notes", { selector: "pre" });
    expect(
      screen.getByText("Original notes", { selector: "pre" }),
    ).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  },
);

test("reports a failed background memory read without claiming an unsaved draft was saved", async () => {
  let head = { revision: 1, markdown: "Original notes" };
  let offline = false;
  let reads = 0;
  const saves: string[] = [];
  const client = mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: () => {
      reads += 1;
      if (offline) throw new ConnectError("offline", Code.Unavailable);
      return { memories: [head] };
    },
    saveMemory: ({ revision, markdown }) => {
      saves.push(markdown);
      head = { revision: revision + 1, markdown };
      return { memory: head };
    },
  });
  await screen.findByDisplayValue("Original notes");
  const initialReads = reads;
  enter("Markdown", "Saved edit");
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() => expect(reads).toBeGreaterThan(initialReads));
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect((screen.getByLabelText("Markdown") as HTMLTextAreaElement).value).toBe(
    "Saved edit",
  );
  enter("Markdown", "Unsent draft");
  offline = true;
  await act(async () => {
    fireEvent(window, new Event("visibilitychange"));
  });
  await screen.findByText(/offline/);
  expect(screen.queryByText(messages.savedNotRefreshed)).toBeNull();
  expect((screen.getByLabelText("Markdown") as HTMLTextAreaElement).value).toBe(
    "Unsent draft",
  );
  expect(
    (screen.getByRole("button", { name: messages.save }) as HTMLButtonElement)
      .disabled,
  ).toBe(false);
  expect(screen.getByRole("button", { name: messages.discard })).toBeTruthy();
  expect(saves).toEqual(["Saved edit"]);
});

test("unlocks memory editing after its history refresh while the workflow list is still loading", async () => {
  const memories = [{ revision: 1, markdown: "Original notes" }];
  let workflowReads = 0;
  let memoryReads = 0;
  let releaseWorkflows = () => {};
  let releaseHistory = () => {};
  const heldWorkflows = new Promise<void>((resolve) => {
    releaseWorkflows = resolve;
  });
  const heldHistory = new Promise<void>((resolve) => {
    releaseHistory = resolve;
  });
  const client = mount(<Workflows organizationId="studio" />, {
    listWorkflows: async () => {
      if (++workflowReads > 1) await heldWorkflows;
      return { workflows: [savedWorkflow("one", "First")] };
    },
    listRuns: () => ({ runs: [] }),
    listMemory: async () => {
      if (++memoryReads > 1) await heldHistory;
      return { memories };
    },
    saveMemory: ({ revision, markdown }) => {
      const memory = { revision: revision + 1, markdown };
      memories.unshift(memory);
      return { memory };
    },
  });
  await screen.findByRole("heading", { name: "First" });
  tab(messages.memory);
  const editor = (await screen.findByDisplayValue(
    "Original notes",
  )) as HTMLTextAreaElement;
  const deleteButton = screen.getByRole("button", {
    name: messages.delete,
  }) as HTMLButtonElement;
  const workflowList = {
    queryKey: createConnectQueryKey({
      schema: WorkflowService.method.listWorkflows,
      cardinality: "infinite",
    }),
  };

  try {
    enter("Markdown", "Updated notes");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await waitFor(() => expect(workflowReads).toBe(2));
    await waitFor(() => expect(memoryReads).toBe(2));
    expect(editor.disabled).toBe(true);
    expect(deleteButton.disabled).toBe(true);

    await act(async () => releaseHistory());
    await screen.findByText("Updated notes", { selector: "pre" });
    await waitFor(() => expect(editor.disabled).toBe(false));
    expect(deleteButton.disabled).toBe(false);
    expect(client.isFetching(workflowList)).toBe(1);
    await act(async () => releaseWorkflows());
    await waitFor(() => expect(client.isFetching(workflowList)).toBe(0));
  } finally {
    releaseHistory();
    releaseWorkflows();
  }
});

test("offers an in-panel retry when the initial memory read leaves the editor unavailable", async () => {
  const notes = [
    { revision: 2, markdown: "Current notes" },
    { revision: 1, markdown: "Prior notes" },
  ];
  const reads: string[] = [];
  let offline = true;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "First")] }),
    listRuns: () => ({ runs: [] }),
    listMemory: ({ query }) => {
      reads.push(query);
      if (!query && offline) {
        offline = false;
        throw new ConnectError("memory offline", Code.Unavailable);
      }
      return {
        memories: query
          ? notes.filter((item) => item.markdown.includes(query))
          : notes,
      };
    },
  });
  await screen.findByRole("heading", { name: "First" });
  tab(messages.memory);
  // The first read of the document fails. The panel reports the failure with
  // an in-panel retry and leaves the editor unavailable.
  expect((await screen.findByRole("alert")).textContent).toContain(
    "memory offline",
  );
  expect(screen.queryByLabelText("Markdown")).toBeNull();
  screen.getByRole("button", { name: messages.retry });

  // A matching search shows its result while the document stays unavailable;
  // the retry remains in the panel.
  enter(messages.search, "Prior");
  fireEvent.click(screen.getByRole("button", { name: messages.search }));
  await screen.findByText("Prior notes", { selector: "pre" });
  expect(screen.queryByLabelText("Markdown")).toBeNull();
  expect(screen.getAllByRole("button", { name: messages.retry })).toHaveLength(
    1,
  );

  // Clearing the search returns to the failed document, and the retry loads
  // the editor and full history once reads recover.
  enter(messages.search, "");
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  await screen.findByDisplayValue("Current notes");
  await screen.findByText("Prior notes", { selector: "pre" });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(
    (screen.getByLabelText(messages.search) as HTMLInputElement).value,
  ).toBe("");
  expect(reads).toEqual(["", "Prior", ""]);
});

test("reports an over-limit or failed memory search without an empty result", async () => {
  const queries: string[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: ({ query }) => {
      queries.push(query);
      if (query === "broken")
        throw new ConnectError("search failed", Code.Unavailable);
      return {
        memories:
          query === "absent" ? [] : [{ revision: 1, markdown: "Notes" }],
      };
    },
  });
  await screen.findByDisplayValue("Notes");
  const submit = (value: string) => {
    enter(messages.search, value);
    fireEvent.click(screen.getByRole("button", { name: messages.search }));
  };
  submit("absent");
  await screen.findByText(messages.empty);
  // 171 three-byte characters are 513 UTF-8 bytes but 171 UTF-16 units.
  submit("한".repeat(171));
  await screen.findByText(messages.searchTooLong);
  expect(screen.queryByText(messages.empty)).toBeNull();
  submit("broken");
  await screen.findByText(/search failed/);
  expect(screen.queryByText(messages.searchTooLong)).toBeNull();
  expect(screen.queryByText(messages.empty)).toBeNull();
  submit("한".repeat(170));
  await screen.findByText("Notes", { selector: "pre" });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(queries).toEqual(["", "absent", "broken", "한".repeat(170)]);
});

test("clears the over-limit memory search report when the visible query fits the limit", async () => {
  const queries: string[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: ({ query }) => {
      queries.push(query);
      return {
        memories: [
          query
            ? { revision: 1, markdown: "Earlier notes" }
            : { revision: 2, markdown: "Current notes" },
        ],
      };
    },
  });
  await screen.findByDisplayValue("Current notes");
  const input = screen.getByLabelText(messages.search) as HTMLInputElement;
  expect(input.getAttribute("aria-describedby")).toBeNull();
  enter(messages.search, "a".repeat(513));
  fireEvent.click(screen.getByRole("button", { name: messages.search }));
  const error = await screen.findByText(messages.searchTooLong);
  expect(input.getAttribute("aria-invalid")).toBe("true");
  expect(input.getAttribute("aria-describedby")).toBe(error.id);
  expect(queries).toEqual([""]);

  // Removing one character leaves a 512-byte query, which the field accepts.
  enter(messages.search, "a".repeat(512));
  expect(screen.queryByText(messages.searchTooLong)).toBeNull();
  expect(input.getAttribute("aria-invalid")).toBeNull();
  expect(input.getAttribute("aria-describedby")).toBeNull();
  expect(queries).toEqual([""]);

  // The search reads only after explicit submission.
  fireEvent.submit(input.closest("form")!);
  await waitFor(() => expect(queries).toEqual(["", "a".repeat(512)]));
  await screen.findByText("Earlier notes", { selector: "pre" });
});

test("retries a failed memory search when the owner submits the same query again", async () => {
  const revisions = [
    { revision: 2, markdown: "Current notes" },
    { revision: 1, markdown: "Prior notes" },
  ];
  const queries: string[] = [];
  let fail = true;
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: ({ query }) => {
      if (!query) return { memories: revisions };
      queries.push(query);
      if (fail) throw new ConnectError("search failed", Code.Internal);
      return { memories: revisions.filter((m) => m.markdown.includes(query)) };
    },
  });
  await screen.findByDisplayValue("Current notes");
  const submit = (value: string) => {
    enter(messages.search, value);
    fireEvent.submit(
      screen.getByRole("button", { name: messages.search }).closest("form")!,
    );
  };
  // A failed read shows its error, never an empty result.
  submit(" Prior ");
  await screen.findByText(/search failed/);
  expect(screen.queryByText(messages.empty)).toBeNull();
  fail = false;
  // Submitting the same trimmed query again retries the failed read.
  submit(" Prior ");
  await screen.findByText("Prior notes", { selector: "pre" });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText(messages.empty)).toBeNull();
  // A successful search with no matches stays a result, not a failure.
  submit("Absent");
  await screen.findByText(messages.empty);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(queries).toEqual(["Prior", "Prior", "Absent"]);
});

test("announces an empty revision search and a match count without moving focus", async () => {
  const held: { query: string; release: () => void }[] = [];
  mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
    listMemory: async ({ query }) => {
      if (!query) return { memories: [{ revision: 1, markdown: "Notes" }] };
      await new Promise<void>((resolve) => {
        held.push({ query, release: resolve });
      });
      return {
        memories: query === "notes" ? [{ revision: 1, markdown: "Notes" }] : [],
      };
    },
  });
  await screen.findByDisplayValue("Notes");
  const input = screen.getByLabelText(messages.search) as HTMLInputElement;
  input.focus();
  const submit = (value: string) => {
    fireEvent.change(input, { target: { value } });
    fireEvent.submit(input.closest("form")!);
  };

  submit("absent");
  await waitFor(() => expect(held).toHaveLength(1));
  expect(held[0]?.query).toBe("absent");
  expect(document.activeElement).toBe(input);
  expect(screen.getByRole("status").textContent).toBe(messages.loading);
  await act(async () => held[0]?.release());
  await waitFor(() =>
    expect(screen.getByRole("status").textContent).toBe(messages.empty),
  );
  expect(screen.queryByText("Notes", { selector: "pre" })).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(document.activeElement).toBe(input);

  submit("notes");
  await waitFor(() => expect(held).toHaveLength(2));
  expect(held[1]?.query).toBe("notes");
  expect(document.activeElement).toBe(input);
  expect(screen.getByRole("status").textContent).toBe(messages.loading);
  await act(async () => held[1]?.release());
  await waitFor(() =>
    expect(screen.getByRole("status").textContent).toBe(
      messages["revisionsFound.one"].replace("{count}", "1"),
    ),
  );
  expect(screen.getByText("Notes", { selector: "pre" })).toBeTruthy();
  expect(screen.queryByText(messages.empty)).toBeNull();
  expect(document.activeElement).toBe(input);
});

test.each(["unfiltered", "search"])(
  "shows a failed memory continuation beside Load more and retries that page (%s)",
  async (scenario) => {
    const revisions = Array.from({ length: 22 }, (_, index) => ({
      revision: 22 - index,
      markdown: `Revision ${22 - index} notes`,
    }));
    const searchQuery = scenario === "search" ? "Revision" : "";
    const requests: { query: string; pageToken: string }[] = [];
    let failOlder = true;
    const scrolled: { target: Element; options?: ScrollIntoViewOptions }[] = [];
    const originalScroll = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (
      this: Element,
      options?: ScrollIntoViewOptions,
    ) {
      scrolled.push({ target: this, options });
    };
    try {
      mount(<MemoryPanel workflowId="workflow" mode={Mode.GOAL} />, {
        listMemory: ({ query, pageToken }) => {
          requests.push({ query, pageToken });
          const matching = query
            ? revisions.filter((item) => item.markdown.includes(query))
            : revisions;
          if (pageToken === "older") {
            if (failOlder)
              throw new ConnectError("older memory offline", Code.Internal);
            return { memories: matching.slice(20) };
          }
          return { memories: matching.slice(0, 20), nextPageToken: "older" };
        },
      });
      await screen.findByDisplayValue("Revision 22 notes");
      if (searchQuery) {
        enter(messages.search, searchQuery);
        fireEvent.click(screen.getByRole("button", { name: messages.search }));
        await waitFor(() =>
          expect(
            requests.some(
              (item) => item.query === searchQuery && item.pageToken === "",
            ),
          ).toBe(true),
        );
        await waitFor(() =>
          expect(screen.getByRole("status").textContent).toBe(
            messages["revisionsFound.other"].replace("{count}", "20"),
          ),
        );
      }
      await waitFor(() =>
        expect(document.querySelectorAll("details")).toHaveLength(20),
      );
      const more = screen.getByRole("button", { name: messages.more });
      const lastEntry = document.querySelectorAll("details")[19];
      expect(
        lastEntry &&
          lastEntry.compareDocumentPosition(more) &
            Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      more.focus();
      expect(document.activeElement).toBe(more);
      fireEvent.keyDown(more, { key: "Enter" });
      fireEvent.click(more);

      const alert = await screen.findByRole("alert");
      expect(alert.textContent).toContain("older memory offline");
      await waitFor(() => expect(document.activeElement).toBe(alert));
      expect(scrolled).toContainEqual({
        target: alert,
        options: { block: "nearest" },
      });
      expect(more.parentElement?.contains(alert)).toBe(true);
      expect(document.querySelectorAll("details")).toHaveLength(20);
      expect(screen.getByRole("button", { name: messages.more })).toBe(more);

      failOlder = false;
      fireEvent.click(screen.getByRole("button", { name: messages.retry }));
      await screen.findByText("Revision 1 notes", { selector: "pre" });
      await waitFor(() =>
        expect(document.querySelectorAll("details")).toHaveLength(22),
      );
      expect(screen.queryByRole("alert")).toBeNull();
      expect(screen.queryByRole("button", { name: messages.more })).toBeNull();
      expect(requests.filter((item) => item.query === searchQuery)).toEqual([
        { query: searchQuery, pageToken: "" },
        { query: searchQuery, pageToken: "older" },
        { query: searchQuery, pageToken: "older" },
      ]);
    } finally {
      Element.prototype.scrollIntoView = originalScroll;
    }
  },
);

test("does not start a run with input over 64 KiB of UTF-8", async () => {
  let starts = 0;
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [savedWorkflow("one", "Check")] }),
    listRuns: () => ({ runs: [] }),
    startRun: () => {
      starts += 1;
      return {};
    },
  });
  await screen.findByText(messages.noRuns);
  const input = screen.getByLabelText(messages.runInput);
  const start = screen.getByRole("button", {
    name: messages.start,
  }) as HTMLButtonElement;
  // The quotes of a JSON string take two of the bytes.
  const atLimit = `"${"a".repeat(65534)}"`;
  for (const value of [atLimit, `"${"é".repeat(32767)}"`]) {
    enter(messages.runInput, value);
    expect(input.getAttribute("aria-invalid")).toBe("false");
    expect(input.getAttribute("aria-describedby")).toBeNull();
    expect(start.disabled).toBe(false);
    expect(screen.queryByText(messages.inputTooLarge)).toBeNull();
  }
  for (const value of [`"${"a".repeat(65535)}"`, `"${"é".repeat(32768)}"`]) {
    enter(messages.runInput, value);
    expect(input.getAttribute("aria-invalid")).toBe("true");
    const error = screen.getByText(messages.inputTooLarge);
    expect(input.getAttribute("aria-describedby")).toBe(error.id);
    expect(start.disabled).toBe(true);
    fireEvent.submit(start.form as HTMLFormElement);
  }
  await act(async () => {});
  expect(starts).toBe(0);
});

function stubWorkflowListGeometry(): () => void {
  const original = Element.prototype.getBoundingClientRect;
  Element.prototype.getBoundingClientRect = function () {
    if (this instanceof HTMLElement && this.classList.contains("choices")) {
      return new DOMRect(0, 0, 304, 220);
    }
    if (
      this instanceof HTMLElement &&
      this.classList.contains("dui-sidebar-groups") &&
      this.closest(".dui-sidebar-in-drawer")
    ) {
      return new DOMRect(0, 0, 304, 220);
    }
    if (
      this instanceof HTMLElement &&
      this.classList.contains("sandflow-workflow-btn")
    ) {
      const drawer = this.closest(".dui-sidebar-in-drawer");
      const scroller = this.closest<HTMLElement>(
        drawer ? ".dui-sidebar-groups" : ".choices",
      );
      const contentTop = drawer
        ? this.getAttribute("aria-current") === "true"
          ? 283
          : 5
        : 0;
      return new DOMRect(0, contentTop - (scroller?.scrollTop ?? 0), 304, 60);
    }
    return original.call(this);
  };
  return () => {
    Element.prototype.getBoundingClientRect = original;
  };
}

test.each([
  ["wide", false],
  ["compact", true],
])("shows the row of a new workflow on a %s screen", async (_, compact) => {
  stubMatchMedia((query) => compact && query === "(max-width: 900px)");
  const revealed: Element[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function () {
    revealed.push(this);
  };
  const restoreGeometry = stubWorkflowListGeometry();
  const stored = [savedWorkflow("old", "Old check")];
  try {
    mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({ workflows: [...stored] }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: () => ({ runs: [] }),
      saveWorkflow: ({ workflow }) => {
        if (!workflow) throw new Error("missing workflow");
        const saved = create(WorkflowSchema, {
          ...workflow,
          workflowId: "new",
          revision: 1,
        });
        stored.unshift(saved);
        return { workflow: saved };
      },
    });
    await screen.findByRole("heading", { name: "Old check" });
    const library = screen
      .getByRole("button", { name: /Old check/ })
      .closest(".choices") as HTMLElement;
    fireEvent.click(
      screen.getAllByRole("button", { name: `+ ${messages.new}` })[0],
    );
    await screen.findByText("Linux dev");
    enter(messages.name, "Release check");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    // Opening the New editor scrolled its heading. This test checks the row and
    // the heading of the saved workflow.
    revealed.length = 0;
    library.scrollTop = 200;
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    const heading = await screen.findByRole("heading", {
      name: "Release check",
    });

    const row = within(library).getByRole("button", { name: /Release check/ });
    expect(row.getAttribute("aria-current")).toBe("true");
    if (compact) {
      expect(library.scrollTop).toBe(0);
      expect(revealed).toEqual([heading]);
    } else {
      expect(revealed).toEqual([row, heading]);
    }
  } finally {
    Element.prototype.scrollIntoView = original;
    restoreGeometry();
  }
});

test("reveals the saved workflow row in the compact drawer when a newer workflow is first", async () => {
  stubMatchMedia((query) => query === "(max-width: 900px)");
  const restoreGeometry = stubWorkflowListGeometry();
  try {
    let stored: Workflow[] = [];
    mount(
      <AppShellNavProvider>
        <AppTopBar />
        <Workflows organizationId="studio" />
      </AppShellNavProvider>,
      {
        listWorkflows: () => ({ workflows: [...stored] }),
        listRunnerProfiles: () => ({
          profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
        }),
        listRuns: () => ({ runs: [] }),
        saveWorkflow: ({ workflow }) => {
          if (!workflow) throw new Error("missing workflow");
          const saved = create(WorkflowSchema, {
            ...workflow,
            workflowId: "new",
            revision: 1,
          });
          stored = [savedWorkflow("newer", "x".repeat(200)), saved];
          return { workflow: saved };
        },
      },
    );
    await screen.findByText("Linux dev");
    enter(messages.name, "Release check");
    enter(messages.goal, "Check the branch");
    enter(messages.profile, "linux");
    fireEvent.click(screen.getByRole("button", { name: messages.save }));
    await screen.findByRole("heading", { name: "Release check" });

    fireEvent.click(
      screen.getByRole("button", { name: "Open navigation menu" }),
    );
    const drawer = await screen.findByRole("dialog", {
      name: messages.workflows,
    });
    await within(drawer).findByRole("button", { name: /^x{200}/ });
    const row = await within(drawer).findByRole("button", {
      name: /Release check/,
    });
    expect(row.getAttribute("aria-current")).toBe("true");
    const scroller = row.closest<HTMLElement>(".dui-sidebar-groups");
    expect(scroller).not.toBeNull();
    const view = scroller!.getBoundingClientRect();
    const item = row.getBoundingClientRect();
    expect(scroller!.scrollTop).toBeGreaterThan(0);
    expect(item.top).toBeGreaterThanOrEqual(view.top);
    expect(item.bottom).toBeLessThanOrEqual(view.bottom);
  } finally {
    restoreGeometry();
  }
});

test("shows every field of a step result instead of only its compact shape", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.SUCCEEDED,
        steps: [
          {
            stepId: "exact-command",
            kind: Kind.COMMAND,
            status: Status.SUCCEEDED,
            resultJson: '{"exitCode":0,"stdout":"built","stderr":""}',
          },
          {
            stepId: "big-command",
            kind: Kind.COMMAND,
            status: Status.SUCCEEDED,
            resultJson:
              '{"exitCode":9007199254740993,"stdout":"keep the code","stderr":""}',
          },
          {
            stepId: "extra-command",
            kind: Kind.COMMAND,
            status: Status.SUCCEEDED,
            resultJson:
              '{"exitCode":0,"stdout":"built","stderr":"","artifact":"dist.tgz"}',
          },
          {
            stepId: "exact-agent",
            kind: Kind.AGENT,
            status: Status.SUCCEEDED,
            resultJson: '{"sessionId":"s1","text":"all good"}',
          },
          {
            stepId: "invalid-agent",
            kind: Kind.AGENT,
            status: Status.SUCCEEDED,
            resultJson: '{"sessionId":9007199254740993,"text":"keep the ID"}',
          },
          {
            stepId: "extra-agent",
            kind: Kind.AGENT,
            status: Status.SUCCEEDED,
            resultJson: '{"sessionId":"s2","text":"reviewed","score":"A+"}',
          },
        ],
      },
    }),
  });
  // An exact shape keeps its compact view, including a big integer token.
  const exactCommand = (await screen.findByText(/exitCode 0/)).closest("pre");
  expect(exactCommand?.textContent).toContain("built");
  const bigCommand = screen
    .getByText(/exitCode 9007199254740993/)
    .closest("pre");
  expect(bigCommand?.textContent).toContain("keep the code");
  expect(bigCommand?.textContent).not.toContain("9007199254740992");
  expect(screen.getByText("all good").tagName).toBe("PRE");
  // Any other key switches to the complete JSON, so no field is hidden.
  const extraCommand = screen.getByText(/dist\.tgz/);
  expect(extraCommand.textContent).toContain('"stdout": "built"');
  expect(screen.getByText(/keep the ID/).textContent).toContain(
    '"sessionId": 9007199254740993',
  );
  const extraAgent = screen.getByText(/"score": "A\+"/);
  expect(extraAgent.textContent).toContain('"sessionId": "s2"');
  expect(extraAgent.textContent).toContain('"text": "reviewed"');
});

test("keeps the stored exitCode token in a compact command result", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.SUCCEEDED,
        steps: [
          {
            stepId: "big-exit",
            kind: Kind.COMMAND,
            name: "Big exit",
            status: Status.SUCCEEDED,
            resultJson:
              '{"exitCode":9007199254740993,"stdout":"ok","stderr":""}',
          },
          {
            stepId: "decimal-exit",
            kind: Kind.COMMAND,
            name: "Decimal exit",
            status: Status.SUCCEEDED,
            resultJson: '{"exitCode":1.0,"stdout":"ok","stderr":""}',
          },
          {
            stepId: "negative-zero-exit",
            kind: Kind.COMMAND,
            name: "Negative zero exit",
            status: Status.SUCCEEDED,
            resultJson: '{"exitCode":-0,"stdout":"ok","stderr":""}',
          },
        ],
      },
    }),
  });
  const output = async (name: RegExp) => {
    const article = await screen.findByRole("article", { name });
    fireEvent.click(article.querySelector("summary")!);
    return article.querySelector("pre")?.textContent ?? "";
  };
  expect(await output(/^1 Big exit Command Succeeded$/)).toBe(
    "exitCode 9007199254740993\nstdout\nok\nstderr\n",
  );
  expect(await output(/^2 Decimal exit Command Succeeded$/)).toBe(
    "exitCode 1.0\nstdout\nok\nstderr\n",
  );
  expect(await output(/^3 Negative zero exit Command Succeeded$/)).toBe(
    "exitCode -0\nstdout\nok\nstderr\n",
  );
});

test("keeps stored numeric tokens verbatim in event results", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.SUCCEEDED,
        steps: [
          {
            stepId: "big-exit-code",
            kind: Kind.EVENT,
            name: "Big exit code",
            status: Status.SUCCEEDED,
            resultJson:
              '{"exitCode":9007199254740993,"stdout":"QAo","stderr":"QAe"}',
          },
          {
            stepId: "extra-key",
            kind: Kind.EVENT,
            name: "Extra key",
            status: Status.SUCCEEDED,
            resultJson:
              '{"exitCode":9007199254740993,"stdout":"QAo","stderr":"QAe","extra":true}',
          },
          {
            stepId: "infinite-exit-code",
            kind: Kind.EVENT,
            name: "Infinite exit code",
            status: Status.SUCCEEDED,
            resultJson: '{"exitCode":1e400,"stdout":"QAo","stderr":"QAe"}',
          },
          {
            stepId: "decimal-exit-code",
            kind: Kind.EVENT,
            name: "Decimal exit code",
            status: Status.SUCCEEDED,
            resultJson: '{"exitCode":1.0,"stdout":"QAo","stderr":"QAe"}',
          },
          {
            stepId: "negative-zero-exit-code",
            kind: Kind.EVENT,
            name: "Negative zero exit code",
            status: Status.SUCCEEDED,
            resultJson: '{"exitCode":-0,"stdout":"QAo","stderr":"QAe"}',
          },
        ],
      },
    }),
  });
  const outputOf = async (name: RegExp) => {
    const article = await screen.findByRole("article", { name });
    fireEvent.click(article.querySelector("summary")!);
    return article.querySelector("pre")?.textContent ?? "";
  };
  const big = await outputOf(/Big exit code Event Succeeded$/);
  expect(big).toBe("exitCode 9007199254740993\nstdout\nQAo\nstderr\nQAe");
  expect(big).not.toContain("9007199254740992");
  expect(await outputOf(/Extra key Event Succeeded$/)).toContain(
    '"extra": true',
  );
  const infinite = await outputOf(/Infinite exit code Event Succeeded$/);
  expect(infinite).toContain('"exitCode": 1e400');
  expect(infinite).not.toContain("Infinity");
  expect(await outputOf(/Decimal exit code Event Succeeded$/)).toContain(
    "exitCode 1.0\nstdout\nQAo\nstderr\nQAe",
  );
  expect(await outputOf(/Negative zero exit code Event Succeeded$/)).toContain(
    "exitCode -0\nstdout\nQAo\nstderr\nQAe",
  );
});

test("retains a failed attempt output when the final result repeats it", async () => {
  const output = '{"exitCode":0,"stdout":"built","stderr":""}';
  const partial = '{"exitCode":0,"stdout":"partial","stderr":""}';
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.SUCCEEDED,
        steps: [
          {
            stepId: "same",
            kind: Kind.COMMAND,
            name: "Same output",
            status: Status.SUCCEEDED,
            attempts: [
              { attemptId: "timeout", error: "timed out", outputJson: output },
              { attemptId: "manual", manual: true, outputJson: output },
            ],
            resultJson: output,
          },
          {
            stepId: "different",
            kind: Kind.COMMAND,
            name: "Different output",
            status: Status.SUCCEEDED,
            attempts: [
              {
                attemptId: "timeout",
                error: "timed out",
                outputJson: partial,
              },
              { attemptId: "manual", manual: true, outputJson: output },
            ],
            resultJson: output,
          },
          {
            stepId: "missing",
            kind: Kind.COMMAND,
            name: "Missing output",
            status: Status.SUCCEEDED,
            attempts: [
              { attemptId: "timeout", error: "timed out" },
              { attemptId: "manual", manual: true, outputJson: output },
            ],
            resultJson: output,
          },
        ],
      },
    }),
  });
  const cases = [
    { name: /^1 Same output Command Succeeded$/, attempt: "built" },
    { name: /^2 Different output Command Succeeded$/, attempt: "partial" },
    { name: /^3 Missing output Command Succeeded$/, attempt: null },
  ] as const;
  for (const item of cases) {
    const article = await screen.findByRole("article", { name: item.name });
    fireEvent.click(article.querySelector("summary")!);
    expect(article.querySelector("details")?.open).toBe(true);
    const attempts = article.querySelectorAll(".attempt");
    expect(attempts).toHaveLength(2);
    const attemptOutput = attempts[0].querySelector("pre");
    if (item.attempt === null) {
      expect(attemptOutput).toBeNull();
    } else {
      expect(attemptOutput?.textContent).toContain(item.attempt);
    }
    expect(attempts[1].querySelector("pre")).toBeNull();
    const results = article.querySelectorAll(".stack > pre");
    expect(results).toHaveLength(1);
    expect(results[0].textContent).toContain("built");
  }
});

test("shows JSON strings differently from other scalar results", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.SUCCEEDED,
        steps: [
          {
            stepId: "string-null",
            kind: Kind.EVENT,
            name: "String null",
            status: Status.SUCCEEDED,
            resultJson: '"null"',
          },
          {
            stepId: "null",
            kind: Kind.EVENT,
            name: "Literal null",
            status: Status.SUCCEEDED,
            resultJson: "null",
          },
          {
            stepId: "string-true",
            kind: Kind.EVENT,
            name: "String true",
            status: Status.SUCCEEDED,
            resultJson: '"true"',
          },
          {
            stepId: "true",
            kind: Kind.EVENT,
            name: "Literal true",
            status: Status.SUCCEEDED,
            resultJson: "true",
          },
          {
            stepId: "string-number",
            kind: Kind.EVENT,
            name: "String number",
            status: Status.SUCCEEDED,
            resultJson: '"1"',
          },
          {
            stepId: "number",
            kind: Kind.EVENT,
            name: "Literal number",
            status: Status.SUCCEEDED,
            resultJson: "1",
          },
        ],
      },
    }),
  });
  const stringNull = await screen.findByRole("article", {
    name: /^1 String null Event Succeeded$/,
  });
  expect(within(stringNull).getByText('"null"').tagName).toBe("PRE");
  const literalNull = screen.getByRole("article", {
    name: /^2 Literal null Event Succeeded$/,
  });
  expect(within(literalNull).getByText("null").tagName).toBe("PRE");
  const stringTrue = screen.getByRole("article", {
    name: /^3 String true Event Succeeded$/,
  });
  expect(within(stringTrue).getByText('"true"').tagName).toBe("PRE");
  const literalTrue = screen.getByRole("article", {
    name: /^4 Literal true Event Succeeded$/,
  });
  expect(within(literalTrue).getByText("true").tagName).toBe("PRE");
  const stringNumber = screen.getByRole("article", {
    name: /^5 String number Event Succeeded$/,
  });
  expect(within(stringNumber).getByText('"1"').tagName).toBe("PRE");
  const literalNumber = screen.getByRole("article", {
    name: /^6 Literal number Event Succeeded$/,
  });
  expect(within(literalNumber).getByText("1").tagName).toBe("PRE");
});

test("indents stored JSON like JSON.stringify and keeps every number token", () => {
  for (const value of [
    {},
    [],
    { a: [], b: {}, c: [[], [1, [2, {}]]] },
    { quote: 'say "hi"', brace: "}{][,:", slash: "\\", escaped: '\\"]' },
    { nested: { list: [1, -2.5, 3e10, true, false, null, "é\n"] } },
    [{ a: 1 }, { b: [] }],
    "text",
    -12,
    null,
  ]) {
    expect(formatJson(JSON.stringify(value))).toBe(
      JSON.stringify(value, null, 2),
    );
  }
  // Whitespace of the stored text does not matter.
  expect(formatJson(' {\n "a" :\t[ 1 , { } ] }\r\n')).toBe(
    '{\n  "a": [\n    1,\n    {}\n  ]\n}',
  );
  // A number keeps the digits that a JavaScript number cannot hold.
  expect(formatJson('{"order":9007199254740993,"x":[1.0,1e400,-0]}')).toBe(
    '{\n  "order": 9007199254740993,\n  "x": [\n    1.0,\n    1e400,\n    -0\n  ]\n}',
  );
});

test("shows an integer above 2^53 in a run result exactly as stored", async () => {
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.SUCCEEDED,
        outputJson: '{"order":9007199254740993,"ids":[1.0,1e400]}',
        steps: [
          {
            stepId: "build",
            kind: Kind.COMMAND,
            status: Status.SUCCEEDED,
            payloadJson: '{"id":18446744073709551615}',
            resultJson: '{"number":9007199254740993,"extra":true}',
          },
        ],
      },
    }),
  });
  const output = await screen.findByText(/"ids"/);
  expect(output.textContent).toContain('"order": 9007199254740993');
  expect(output.textContent).toContain("1.0,");
  expect(output.textContent).toContain("1e400");
  expect(output.textContent).not.toContain("9007199254740992");
  expect(screen.getByText(/"number"/).textContent).toContain(
    '"number": 9007199254740993',
  );
  expect(screen.getByText(/"id"/).textContent).toContain(
    "18446744073709551615",
  );
});

test("keeps an acknowledged cancellation visible when the following read fails", async () => {
  let acknowledged = false;
  const actions: InterveneRequest[] = [];
  mount(<Timeline runId="run" />, {
    getRun: () => {
      if (acknowledged) throw new ConnectError("offline", Code.Unavailable);
      return {
        run: {
          runId: "run",
          status: Status.WAITING,
          steps: [
            {
              stepId: "gate",
              kind: Kind.APPROVAL,
              name: "Gate",
              status: Status.WAITING,
            },
          ],
        },
      };
    },
    intervene: (request) => {
      actions.push(request);
      acknowledged = true;
      return {
        run: {
          runId: "run",
          status: Status.CANCELLED,
          steps: [
            {
              stepId: "gate",
              kind: Kind.APPROVAL,
              name: "Gate",
              status: Status.CANCELLED,
            },
          ],
        },
      };
    },
  });
  fireEvent.click(await screen.findByRole("button", { name: messages.cancel }));
  const dialog = await screen.findByRole("alertdialog");
  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", { name: messages.cancel }),
    );
  });
  await waitFor(() => expect(actions).toHaveLength(1));
  // The read after the action failed, and its error is visible.
  await screen.findByText(/offline/);
  const buttons = screen.queryAllByRole("button").map((b) => b.textContent);
  expect(buttons).not.toContain(messages.cancel);
  expect(buttons).not.toContain(messages.approve);
  expect(buttons).not.toContain(messages.reject);
  expect(screen.getAllByText(messages.cancelled).length).toBeGreaterThan(0);
  expect(screen.queryByText(messages.waiting)).toBeNull();
});

test("shows a failed approval while the run refresh is still failing", async () => {
  let offline = false;
  const actions: InterveneRequest[] = [];
  const client = mount(<Timeline runId="run" />, {
    getRun: () => {
      if (offline) throw new ConnectError("refresh offline", Code.Unavailable);
      return {
        run: {
          runId: "run",
          status: Status.WAITING,
          steps: [
            {
              stepId: "gate",
              kind: Kind.APPROVAL,
              name: "Gate",
              status: Status.WAITING,
            },
          ],
        },
      };
    },
    intervene: (request) => {
      actions.push(request);
      throw new ConnectError("approval rejected", Code.FailedPrecondition);
    },
  });
  const approve = await screen.findByRole("button", {
    name: /^Approve 1 Gate Approval Waiting$/,
  });
  // The connection drops, so the background refresh fails.
  offline = true;
  await act(async () => {
    onlineManager.setOnline(false);
  });
  await act(async () => {
    onlineManager.setOnline(true);
  });
  await screen.findByText(/refresh offline/);
  fireEvent.click(approve);
  await waitFor(() => expect(actions).toHaveLength(1));
  // Both the refresh failure and the approval failure are visible.
  await waitFor(() =>
    expect(screen.getByText(/approval rejected/).getAttribute("role")).toBe(
      "alert",
    ),
  );
  expect(screen.getByText(/refresh offline/).getAttribute("role")).toBe(
    "alert",
  );
  // A later successful read clears only the refresh failure.
  offline = false;
  await act(async () => {
    await client.invalidateQueries();
  });
  await waitFor(() => expect(screen.queryByText(/refresh offline/)).toBeNull());
  expect(screen.getByText(/approval rejected/).getAttribute("role")).toBe(
    "alert",
  );
});

test("refreshes a rejected step decision before accepting another intervention", async () => {
  const actions: InterveneRequest[] = [];
  let reads = 0;
  let release: (() => void) | undefined;
  mount(<Timeline runId="run" />, {
    getRun: async () => {
      reads += 1;
      if (reads === 1)
        return {
          run: {
            runId: "run",
            status: Status.WAITING,
            steps: [
              {
                stepId: "gate",
                kind: Kind.APPROVAL,
                name: "Gate",
                status: Status.WAITING,
              },
            ],
          },
        };
      await new Promise<void>((resolve) => {
        release = resolve;
      });
      return {
        run: {
          runId: "run",
          status: Status.SUCCEEDED,
          steps: [
            {
              stepId: "gate",
              kind: Kind.APPROVAL,
              name: "Gate",
              status: Status.SUCCEEDED,
            },
          ],
        },
      };
    },
    intervene: (request) => {
      actions.push(request);
      throw new ConnectError(
        "operation does not match the current step",
        Code.FailedPrecondition,
      );
    },
  });
  const approve = await screen.findByRole("button", {
    name: /^Approve 1 Gate Approval Waiting$/,
  });
  fireEvent.click(approve);
  await waitFor(() => expect(actions).toHaveLength(1));
  await waitFor(() => expect(reads).toBe(2));
  await waitFor(() =>
    expect(
      screen.getByText(/does not match the current step/).getAttribute("role"),
    ).toBe("alert"),
  );
  const reject = screen.getByRole("button", {
    name: /^Reject 1 Gate Approval Waiting$/,
  }) as HTMLButtonElement;
  expect(reject.disabled).toBe(true);
  fireEvent.click(reject);
  await act(async () => {});
  expect(actions).toHaveLength(1);
  release?.();
  await screen.findByRole("article", {
    name: /^1 Gate Approval Succeeded$/,
  });
  expect(
    screen.queryByRole("button", { name: /^Reject 1 Gate Approval Waiting$/ }),
  ).toBeNull();
  expect(actions).toHaveLength(1);
});

test("clears a rejected decision lock after an unchanged successful read", async () => {
  const actions: InterveneRequest[] = [];
  let reads = 0;
  let release: (() => void) | undefined;
  const waitingRun = () => ({
    runId: "run",
    status: Status.WAITING,
    steps: [
      {
        stepId: "gate",
        kind: Kind.APPROVAL,
        name: "Gate",
        status: Status.WAITING,
      },
    ],
  });
  mount(<Timeline runId="run" />, {
    getRun: async () => {
      reads += 1;
      if (reads === 1) return { run: waitingRun() };
      await new Promise<void>((resolve) => {
        release = resolve;
      });
      return { run: waitingRun() };
    },
    intervene: (request) => {
      actions.push(request);
      throw new ConnectError(
        "operation does not match the current step",
        Code.FailedPrecondition,
      );
    },
  });
  const approve = await screen.findByRole("button", {
    name: /^Approve 1 Gate Approval Waiting$/,
  });
  fireEvent.click(approve);
  await waitFor(() => expect(actions).toHaveLength(1));
  await waitFor(() => expect(reads).toBe(2));
  const reject = screen.getByRole("button", {
    name: /^Reject 1 Gate Approval Waiting$/,
  }) as HTMLButtonElement;
  expect(reject.disabled).toBe(true);
  release?.();
  await waitFor(() => expect(reject.disabled).toBe(false));
});

test("keeps a rejected pending decision locked after a changed read on return", async () => {
  const actions: InterveneRequest[] = [];
  let rejectDecision: ((error: unknown) => void) | undefined;
  let firstReads = 0;
  let releaseRefresh: (() => void) | undefined;
  const approvalRun = (name: string) => ({
    organizationId: "org",
    runId: "first",
    status: Status.WAITING,
    steps: [
      {
        stepId: "gate",
        kind: Kind.APPROVAL,
        name,
        status: Status.WAITING,
      },
    ],
  });
  const client = mount(<Runs workflow={savedWorkflow("one", "Check")} />, {
    listRuns: () => ({
      runs: [
        { runId: "first", status: Status.WAITING },
        { runId: "second", status: Status.WAITING },
      ],
    }),
    getRun: async ({ runId }) => {
      if (runId !== "first")
        return {
          run: {
            organizationId: "org",
            runId,
            status: Status.WAITING,
            steps: [
              {
                stepId: "gate",
                kind: Kind.APPROVAL,
                name: "Gate second",
                status: Status.WAITING,
              },
            ],
          },
        };
      firstReads += 1;
      if (firstReads === 1) return { run: approvalRun("Gate first") };
      if (firstReads === 2) return { run: approvalRun("Gate current") };
      await new Promise<void>((resolve) => {
        releaseRefresh = resolve;
      });
      return { run: approvalRun("Gate current") };
    },
    intervene: async (request) => {
      actions.push(request);
      await new Promise<void>((_, reject) => {
        rejectDecision = reject;
      });
      return {};
    },
  });
  const approve = await screen.findByRole("button", {
    name: /^Approve 1 Gate first Approval Waiting$/,
  });
  fireEvent.click(approve);
  await waitFor(() => expect(actions).toHaveLength(1));
  const choices = document.querySelector(".choices") as HTMLElement;
  fireEvent.click(within(choices).getByRole("button", { name: /second/ }));
  await screen.findByText("Gate second");
  fireEvent.click(within(choices).getByRole("button", { name: /first/ }));
  await screen.findByText("Gate current");
  await waitFor(() => expect(firstReads).toBe(2));
  await act(async () => {
    rejectDecision?.(
      new ConnectError(
        "operation does not match the current step",
        Code.FailedPrecondition,
      ),
    );
  });
  await waitFor(() => expect(firstReads).toBe(3));
  await waitFor(() => expect(client.isMutating()).toBe(0));
  await act(async () => {});
  const reject = screen.getByRole("button", {
    name: /^Reject 1 Gate current Approval Waiting$/,
  }) as HTMLButtonElement;
  expect(reject.disabled).toBe(true);
  fireEvent.click(reject);
  await act(async () => {});
  expect(actions).toHaveLength(1);
  releaseRefresh?.();
  await waitFor(() => expect(reject.disabled).toBe(false));
});

test.each(["stalled", "failing"] as const)(
  "moves focus to the step summary while a rejected decision refresh is %s",
  async (refresh) => {
    const actions: InterveneRequest[] = [];
    let reads = 0;
    let rejectDecision: ((error: unknown) => void) | undefined;
    const stalled = new Promise<void>(() => {
      // The refresh stays pending while the rejected decision is inspected.
    });
    mount(<Timeline runId="run" />, {
      getRun: async () => {
        reads += 1;
        if (reads > 1) {
          if (refresh === "stalled") await stalled;
          throw new ConnectError("refresh offline", Code.Unavailable);
        }
        return {
          run: {
            organizationId: "org",
            runId: "run",
            status: Status.WAITING,
            steps: [
              {
                stepId: "gate",
                kind: Kind.APPROVAL,
                name: "Gate",
                status: Status.WAITING,
              },
            ],
          },
        };
      },
      intervene: async (request) => {
        actions.push(request);
        await new Promise<void>((_, reject) => {
          rejectDecision = reject;
        });
        return {};
      },
    });
    const article = await screen.findByRole("article", {
      name: /^1 Gate Approval Waiting$/,
    });
    const summary = article.querySelector("summary");
    expect(summary).not.toBeNull();
    const approve = within(article).getByRole("button", {
      name: /^Approve 1 Gate Approval Waiting$/,
    }) as HTMLButtonElement;
    const reject = within(article).getByRole("button", {
      name: /^Reject 1 Gate Approval Waiting$/,
    }) as HTMLButtonElement;
    const restoreBody = makeBodyFocusable();
    try {
      approve.focus();
      fireEvent.click(approve);
      await waitFor(() => expect(approve.disabled).toBe(true));
      await waitFor(() => expect(actions).toHaveLength(1));
      await waitFor(() => expect(rejectDecision).toBeDefined());
      document.body.focus();
      expect(document.activeElement).toBe(document.body);

      await act(async () => {
        rejectDecision?.(
          new ConnectError(
            "operation does not match the current step",
            Code.FailedPrecondition,
          ),
        );
      });

      await screen.findByText(/does not match the current step/);
      await waitFor(() => expect(reads).toBe(2));
      expect(reject.disabled).toBe(true);
      await waitFor(() => expect(document.activeElement).toBe(summary));
      expect(document.activeElement).not.toBe(document.body);
    } finally {
      restoreBody();
    }
  },
);

test("requires a new trigger choice when the selected event disappears", async () => {
  let workflow = {
    ...savedWorkflow("one", "Check"),
    eventName: "first",
  };
  const starts: {
    eventName: string;
    requestId: string;
    inputJson: string;
  }[] = [];
  mount(<Workflows organizationId="studio" />, {
    listWorkflows: () => ({ workflows: [workflow] }),
    listRuns: () => ({ runs: [] }),
    startRun: async (request) => {
      starts.push({
        eventName: request.eventName,
        requestId: request.requestId,
        inputJson: request.inputJson,
      });
      throw new ConnectError("delivery failed", Code.Internal);
    },
  });
  await screen.findByText(messages.noRuns);
  const trigger = () =>
    screen.getByLabelText(messages.triggers) as HTMLSelectElement;
  const start = () =>
    screen.getByRole("button", { name: messages.start }) as HTMLButtonElement;
  const change = async (eventName: string) => {
    // Another tab saves a newer revision of the workflow.
    workflow = create(WorkflowSchema, {
      ...workflow,
      eventName,
      revision: workflow.revision + 1,
    });
    const [client] = clients;
    await act(async () => {
      await client.invalidateQueries();
    });
  };

  enter(messages.runInput, '{"pending":true}');
  fireEvent.change(trigger(), { target: { value: "event" } });
  fireEvent.click(start());
  await waitFor(() => expect(starts).toHaveLength(1));
  await screen.findByText(/delivery failed/);
  expect(starts[0]).toMatchObject({
    eventName: "first",
    inputJson: '{"pending":true}',
  });

  // Removing the selected event requires an explicit new choice.
  await change("");
  await waitFor(() => expect(trigger().value).toBe(""));
  expect([...trigger().options].map((option) => option.value)).toEqual([
    "",
    "manual",
  ]);
  expect(start().disabled).toBe(true);
  // Resubmitting the unchanged input does not start a manual run.
  fireEvent.submit(start().closest("form")!);
  expect(starts).toHaveLength(1);

  // Another event never becomes the selected trigger automatically.
  await change("second");
  await waitFor(() =>
    expect(
      [...trigger().options].map((option) => option.textContent),
    ).toContain(messages.eventOption.replace("{name}", "second")),
  );
  expect(trigger().value).toBe("");
  expect(start().disabled).toBe(true);
  expect(field(messages.runInput)).toBe('{"pending":true}');
  fireEvent.submit(start().closest("form")!);
  expect(starts).toHaveLength(1);

  // An explicit choice sends the kept input as a new start for that trigger.
  fireEvent.change(trigger(), { target: { value: "event" } });
  expect(trigger().value).toBe("event");
  expect(screen.queryByText(/delivery failed/)).toBeNull();
  expect(start().disabled).toBe(false);
  fireEvent.click(start());
  await waitFor(() => expect(starts).toHaveLength(2));
  await screen.findByText(/delivery failed/);
  expect(starts[1]).toMatchObject({
    eventName: "second",
    inputJson: '{"pending":true}',
  });
  expect(starts[1].requestId).not.toBe(starts[0].requestId);

  // A manual start after a failed event delivery is a distinct request.
  fireEvent.change(trigger(), { target: { value: "manual" } });
  expect(trigger().value).toBe("manual");
  expect(screen.queryByText(/delivery failed/)).toBeNull();
  fireEvent.click(start());
  await waitFor(() => expect(starts).toHaveLength(3));
  await screen.findByText(/delivery failed/);
  expect(starts[2]).toMatchObject({
    eventName: "",
    inputJson: '{"pending":true}',
  });
  expect(starts[2].requestId).not.toBe(starts[1].requestId);
  expect(starts[2].requestId).not.toBe(starts[0].requestId);
});

test("does not deliver event data over 64 KiB of UTF-8", async () => {
  const actions: InterveneRequest[] = [];
  mount(<Timeline runId="run" />, {
    getRun: () => ({
      run: {
        runId: "run",
        status: Status.WAITING,
        steps: [
          {
            stepId: "wait",
            kind: Kind.EVENT,
            status: Status.WAITING,
            payloadJson: '{"event":"build"}',
          },
        ],
      },
    }),
    intervene: (request) => {
      actions.push(request);
      return {};
    },
  });
  const input = await screen.findByLabelText(messages.eventInput);
  const send = screen.getByRole("button", {
    name: messages.send,
  }) as HTMLButtonElement;
  // The quotes of a JSON string take two of the bytes.
  for (const value of [`"${"a".repeat(65534)}"`, `"${"é".repeat(32767)}"`]) {
    enter(messages.eventInput, value);
    expect(input.getAttribute("aria-invalid")).toBe("false");
    expect(input.getAttribute("aria-describedby")).toBeNull();
    expect(send.disabled).toBe(false);
    expect(screen.queryByText(messages.eventInputTooLarge)).toBeNull();
  }
  for (const value of [`"${"a".repeat(65535)}"`, `"${"é".repeat(32768)}"`]) {
    enter(messages.eventInput, value);
    expect(input.getAttribute("aria-invalid")).toBe("true");
    const error = screen.getByText(messages.eventInputTooLarge);
    expect(input.getAttribute("aria-describedby")).toBe(error.id);
    expect(send.disabled).toBe(true);
    fireEvent.click(send);
  }
  await act(async () => {});
  expect(actions).toHaveLength(0);
  // Valid data of an allowed size still goes through.
  enter(messages.eventInput, '{"ok":true}');
  fireEvent.click(send);
  await waitFor(() =>
    expect(actions).toEqual([
      expect.objectContaining({
        action: Action.EVENT,
        stepId: "wait",
        valueJson: '{"ok":true}',
      }),
    ]),
  );
});

test("renders unified sidebar context header and canvas-first PageHeader with workflow metadata", async () => {
  mount(
    <Workflows
      organizationId="studio"
      organizationName="Studio"
      organizationPath="/orgs/studio"
    />,
    {
      listWorkflows: () => ({
        workflows: [
          create(WorkflowSchema, {
            workflowId: "wf-1",
            name: "Nightly audit",
            mode: Mode.GOAL,
            intervalSeconds: 3600,
          }),
        ],
      }),
      listRuns: () => ({ runs: [] }),
    },
  );

  const header = await screen.findByRole("heading", {
    level: 1,
    name: "Nightly audit",
  });
  const pageHeader = header.closest(".dui-page-header") as HTMLElement;
  expect(pageHeader).not.toBeNull();
  expect(within(pageHeader).getByText(messages.goal)).toBeTruthy();
  expect(within(pageHeader).getByText(messages.schedule)).toBeTruthy();

  const sidebar = screen.getByRole("navigation", { name: messages.workflows });
  expect(sidebar.querySelector(".dui-sidebar-context-header")).not.toBeNull();
  expect(within(sidebar).getByText("SandFlow")).toBeTruthy();
  expect(within(sidebar).getByText("Studio · /orgs/studio")).toBeTruthy();
});

test.each([
  ["start", "another workflow", "wide"],
  ["start", "another workflow", "compact"],
  ["start", "Edit", "wide"],
  ["start", "Edit", "compact"],
  ["approve", "another workflow", "wide"],
  ["approve", "another workflow", "compact"],
  ["approve", "Edit", "wide"],
  ["approve", "Edit", "compact"],
] as const)(
  "reports a delayed %s failure after switching to %s on a %s viewport and returning",
  async (action, leave, viewport) => {
    if (viewport === "compact")
      stubMatchMedia((query) => query.includes("max-width: 900px"));
    let rejectAction: ((error: unknown) => void) | undefined;
    let calls = 0;
    const client = mount(<Workflows organizationId="studio" />, {
      listWorkflows: () => ({
        workflows: [
          savedWorkflow("one", "First"),
          savedWorkflow("two", "Second"),
        ],
      }),
      listRunnerProfiles: () => ({
        profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
      }),
      listRuns: ({ workflowId }) => ({
        runs: [
          {
            runId: workflowId === "one" ? "run-first" : "run-second",
            status: Status.WAITING,
          },
        ],
      }),
      getRun: ({ runId }) => ({
        run: {
          organizationId: "studio",
          runId,
          status: Status.WAITING,
          steps: [
            {
              stepId: "gate",
              kind: Kind.APPROVAL,
              name: `Gate ${runId}`,
              status: Status.WAITING,
            },
          ],
        },
      }),
      startRun: async () => {
        calls += 1;
        await new Promise<void>((_, reject) => {
          rejectAction = reject;
        });
        return {};
      },
      intervene: async () => {
        calls += 1;
        await new Promise<void>((_, reject) => {
          rejectAction = reject;
        });
        return {};
      },
    });
    await screen.findByText("Gate run-first");
    if (action === "start")
      fireEvent.click(screen.getByRole("button", { name: messages.start }));
    else
      fireEvent.click(
        screen.getByRole("button", {
          name: /^Approve 1 Gate run-first Approval Waiting$/,
        }),
      );
    await waitFor(() => expect(calls).toBe(1));
    await waitFor(() => expect(rejectAction).toBeDefined());
    if (leave === "another workflow") {
      fireEvent.click(screen.getByRole("button", { name: /^Second/ }));
      await screen.findByText("Gate run-second");
    } else {
      tab(messages.edit);
      await waitFor(() =>
        expect(
          screen
            .getByRole("button", { name: messages.edit })
            .getAttribute("aria-pressed"),
        ).toBe("true"),
      );
    }
    await act(async () => {
      rejectAction?.(
        new ConnectError("run action failed", Code.FailedPrecondition),
      );
    });
    await waitFor(() => expect(client.isMutating()).toBe(0));
    expect(screen.queryByRole("alert")).toBeNull();
    if (leave === "another workflow") {
      fireEvent.click(screen.getByRole("button", { name: /^First/ }));
      await screen.findAllByText("Gate run-first");
    } else {
      tab(messages.runs);
    }
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("run action failed");
  },
);

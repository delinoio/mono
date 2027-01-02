// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport, type ServiceImpl } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  Mode,
  Status,
  WorkflowService,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import SandFlow from "./embed.tsx";

// Catalog downloads fail while the network is down.
const network = rs.hoisted(() => ({
  offline: false,
  hold: null as { lang: string; promise: Promise<void> } | null,
}));
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang) => {
        if (network.offline) throw new TypeError("Failed to fetch");
        const hold = network.hold;
        if (hold?.lang === lang) await hold.promise;
        if (network.offline) throw new TypeError("Failed to fetch");
        return options.load(lang);
      },
    }),
}));

const clients = new Set<QueryClient>();

beforeEach(() => {
  localStorage.clear();
  network.offline = true;
  network.hold = null;
});

afterEach(() => {
  cleanup();
  for (const client of clients) client.clear();
  clients.clear();
  rs.restoreAllMocks();
  document.documentElement.lang = "en";
});

function embed(
  lang: string,
  service: Partial<ServiceImpl<typeof WorkflowService>> = {},
) {
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({ profiles: [] }),
      ...service,
    }),
  );
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  clients.add(client);
  return (
    <TransportProvider transport={transport}>
      <QueryClientProvider client={client}>
        <SandFlow organizationId="studio" lang={lang} />
      </QueryClientProvider>
    </TransportProvider>
  );
}

const workflowId = "0193a000-0000-7000-8000-000000001001";
const runId = "0193a000-0000-7000-8000-000000002001";
const workflow = {
  workflowId,
  name: "Release check",
  mode: Mode.GOAL,
  organizationId: "studio",
  source: "Check the branch",
  runnerProfileId: "linux",
  revision: 1,
};
const run = {
  runId,
  workflowId,
  status: Status.SUCCEEDED,
  organizationId: "studio",
};
const service: Partial<ServiceImpl<typeof WorkflowService>> = {
  listWorkflows: () => ({ workflows: [workflow] }),
  listRunnerProfiles: () => ({
    profiles: [{ runnerProfileId: "linux", name: "Linux dev" }],
  }),
  listRuns: () => ({ runs: [run] }),
  getRun: ({ runId: id }) => ({ run: id === runId ? run : undefined }),
};

function page(lang: string) {
  return (
    <>
      <button type="button">Switch product</button>
      {embed(lang, service)}
    </>
  );
}

function nearestLanguage(element: Element) {
  return element.closest("[lang]")?.getAttribute("lang") ?? null;
}

test("a failed SandFlow translation keeps the English workflow controls and can be retried", async () => {
  rs.spyOn(console, "error").mockImplementation(() => {});
  const view = render(embed("en"));
  await screen.findByText("Workflows");
  expect(screen.getByRole("button", { name: "+ New" })).toBeTruthy();

  view.rerender(embed("ko"));
  expect(
    await screen.findByText("The language could not be loaded.", {
      exact: false,
    }),
  ).toBeTruthy();
  expect(screen.getByText("Workflows")).toBeTruthy();
  expect(screen.getByRole("button", { name: "+ New" })).toBeTruthy();
  expect(document.documentElement.lang).toBe("en");

  network.offline = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(document.documentElement.lang).toBe("ko"));
  await waitFor(() =>
    expect(
      screen.queryByText("The language could not be loaded.", { exact: false }),
    ).toBeNull(),
  );
  expect(screen.getByText("워크플로")).toBeTruthy();
  expect(screen.getByRole("button", { name: "+ 새로 만들기" })).toBeTruthy();
});

for (const lang of ["ko", "fr"]) {
  test(`shows loading while the initial ${lang} catalog is pending`, async () => {
    rs.spyOn(console, "error").mockImplementation(() => {});
    localStorage.setItem(
      "delino.language.selection",
      JSON.stringify({ lang, generation: 1 }),
    );
    let release: () => void = () => {};
    // Workaround: the console tsconfig lib is ES2023, which lacks
    // Promise.withResolvers. Remove this wrapper when the lib includes ES2024.
    network.hold = {
      lang,
      promise: new Promise<void>((resolve) => {
        release = resolve;
      }),
    };
    network.offline = false;
    render(page(lang));

    const status = await screen.findByRole("status", { name: "Loading…" });
    expect(status.getAttribute("aria-busy")).toBe("true");
    expect(screen.queryByText("Workflows")).toBeNull();

    network.offline = true;
    network.hold = null;
    release();
    expect(
      await screen.findByText("The language could not be loaded.", {
        exact: false,
      }),
    ).toBeTruthy();
    expect(screen.getByText("Workflows")).toBeTruthy();
    expect(screen.getByRole("button", { name: "+ New" })).toBeTruthy();
    expect(screen.queryByRole("status", { name: "Loading…" })).toBeNull();
  });
}

for (const { lang, newWorkflow } of [
  { lang: "ko", newWorkflow: "새 워크플로" },
  { lang: "es", newWorkflow: "Nuevo flujo de trabajo" },
] as const) {
  test(`re-selecting ${lang} retries a failed SandFlow translation and keeps the draft`, async () => {
    rs.spyOn(console, "error").mockImplementation(() => {});
    document.documentElement.lang = "en";
    const view = render(embed("en"));
    fireEvent.change(await screen.findByLabelText("Workflow name"), {
      target: { value: "Draft check" },
    });

    // The Console shell translates while only the SandFlow catalog fails.
    document.documentElement.lang = lang;
    view.rerender(embed(lang));
    await screen.findByText("The language could not be loaded.", {
      exact: false,
    });
    expect(screen.getByText("New workflow")).toBeTruthy();
    expect(screen.getByDisplayValue("Draft check")).toBeTruthy();

    // Restore the download and choose the same language again in Console.
    network.offline = false;
    view.rerender(embed(lang));
    await screen.findByText(newWorkflow);
    expect(screen.getByDisplayValue("Draft check")).toBeTruthy();
    await waitFor(() =>
      expect(
        screen.queryByText("The language could not be loaded.", {
          exact: false,
        }),
      ).toBeNull(),
    );

    // Switching away and back still applies the language and keeps the draft.
    document.documentElement.lang = "en";
    view.rerender(embed("en"));
    await screen.findByText("New workflow");
    expect(screen.getByDisplayValue("Draft check")).toBeTruthy();
    document.documentElement.lang = lang;
    view.rerender(embed(lang));
    await screen.findByText(newWorkflow);
    expect(screen.getByDisplayValue("Draft check")).toBeTruthy();
  });
}

for (const {
  lang,
  tabs: [runsLabel, editLabel, memoryLabel],
} of [
  { lang: "ko", tabs: ["실행 기록", "편집", "메모리"] },
  { lang: "es", tabs: ["Ejecuciones", "Editar", "Memoria"] },
] as const) {
  test(`keeps the SandFlow language declaration while the Console switches to ${lang}`, async () => {
    rs.spyOn(console, "error").mockImplementation(() => {});
    document.documentElement.lang = "en";
    const view = render(page("en"));
    const englishTabs = ["Runs", "Edit", "Memory"];
    for (const name of englishTabs) {
      expect(nearestLanguage(await screen.findByRole("button", { name }))).toBe(
        "en",
      );
    }

    // The Console shell translates while only the SandFlow catalog fails.
    document.documentElement.lang = lang;
    view.rerender(page(lang));
    const failed = await screen.findByText(
      "The language could not be loaded.",
      { exact: false },
    );
    expect(nearestLanguage(failed)).toBe("en");
    for (const name of englishTabs) {
      expect(nearestLanguage(screen.getByRole("button", { name }))).toBe("en");
    }
    expect(
      nearestLanguage(screen.getByRole("button", { name: "Switch product" })),
    ).toBe(lang);

    network.offline = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await screen.findByRole("button", { name: runsLabel });
    expect(
      nearestLanguage(screen.getByRole("button", { name: runsLabel })),
    ).toBe(lang);
    expect(screen.getByRole("button", { name: editLabel })).toBeTruthy();
    expect(screen.getByRole("button", { name: memoryLabel })).toBeTruthy();
    await waitFor(() =>
      expect(
        screen.queryByText("The language could not be loaded.", {
          exact: false,
        }),
      ).toBeNull(),
    );

    // Switch through English and back to the selected language.
    document.documentElement.lang = "en";
    view.rerender(page("en"));
    await waitFor(() =>
      expect(
        nearestLanguage(screen.getByRole("button", { name: "Runs" })),
      ).toBe("en"),
    );
    expect(document.documentElement.lang).toBe("en");
    expect(
      nearestLanguage(screen.getByRole("button", { name: "Switch product" })),
    ).toBe("en");

    document.documentElement.lang = lang;
    view.rerender(page(lang));
    await waitFor(() =>
      expect(
        nearestLanguage(screen.getByRole("button", { name: runsLabel })),
      ).toBe(lang),
    );
    expect(document.documentElement.lang).toBe(lang);
    expect(
      nearestLanguage(screen.getByRole("button", { name: "Switch product" })),
    ).toBe(lang);
  });
}

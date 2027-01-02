// SPDX-License-Identifier: Apache-2.0
// The active view tab and the selected run row change only their foreground
// and subtle fill. Forced colors replace both with the idle button colors, so
// the selected state disappears when focus and pointer leave the control. The
// stylesheet keeps a Highlight fill and label in forced colors; these tests
// check those rules and the selected markup on wide and compact viewports.
import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { createRouterTransport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  Kind,
  Mode,
  Status,
  WorkflowSchema,
  WorkflowService,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { afterEach, expect, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { I18nProvider } from "./i18n.ts";
import { Workflows } from "./Workflows.tsx";
import messages from "../i18n/messages/en.json";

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

function stubCompactViewport() {
  window.matchMedia = ((query: string) =>
    ({
      matches: query.includes("max-width: 900px"),
      media: query,
      onchange: null,
      addListener() {},
      removeListener() {},
      addEventListener() {},
      removeEventListener() {},
      dispatchEvent: () => false,
    }) as MediaQueryList) as typeof window.matchMedia;
}

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

function normalizeSelector(value: string): string {
  return value
    .replace(/\s+/g, " ")
    .trim()
    .replace(/\(\s+/g, "(")
    .replace(/\s+\)/g, ")");
}

function splitSelectors(header: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let current = "";
  for (const ch of header) {
    if (ch === "(") depth += 1;
    else if (ch === ")") depth -= 1;
    if (ch === "," && depth === 0) {
      out.push(normalizeSelector(current));
      current = "";
      continue;
    }
    current += ch;
  }
  if (current.trim()) out.push(normalizeSelector(current));
  return out;
}

function forcedColorsStyles(): string {
  const marker = "@media (forced-colors: active)";
  const start = css.indexOf(marker);
  expect(start).toBeGreaterThan(-1);
  const open = css.indexOf("{", start);
  let depth = 0;
  for (let index = open; index < css.length; index += 1) {
    if (css[index] === "{") depth += 1;
    else if (css[index] === "}") {
      depth -= 1;
      if (depth === 0) return css.slice(open + 1, index);
    }
  }
  throw new Error("unclosed forced-colors block");
}

function ruleDeclarations(source: string, selector: string): string {
  for (const match of source.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if (splitSelectors(match[1]!).includes(selector)) return match[2]!;
  }
  throw new Error(`missing rule for ${selector}`);
}

const SELECTED_RUN =
  '.sandflow-root button:not(.dui-button):not(.sandflow-workflow-btn)[aria-current="true"]';
const SELECTED_CONTROLS = [
  SELECTED_RUN,
  '.sandflow-root button:not(.dui-button):not(.sandflow-workflow-btn)[aria-pressed="true"]',
];

test("keeps the active view and selected run visible in forced colors", () => {
  const forced = forcedColorsStyles();
  for (const selector of SELECTED_CONTROLS) {
    const rule = ruleDeclarations(forced, selector);
    expect(rule, selector).toContain("forced-color-adjust: none;");
    expect(rule, selector).toContain("background: Highlight;");
    expect(rule, selector).toContain("color: HighlightText;");
    expect(rule, selector).toContain("box-shadow: none;");
    const focus = ruleDeclarations(forced, `${selector}:focus-visible`);
    expect(focus, `${selector}:focus-visible`).toContain(
      "outline-color: CanvasText;",
    );
  }
  const timestamp = ruleDeclarations(forced, `${SELECTED_RUN} small`);
  expect(timestamp, "selected run timestamp").toContain(
    "color: HighlightText;",
  );
  const badge = ruleDeclarations(forced, `${SELECTED_RUN} .state`);
  expect(badge, "selected run status badge").toContain("background: Canvas;");
  expect(badge, "selected run status badge").toContain("color: CanvasText;");
  // Light and dark colors keep the ordinary active cue.
  expect(css).toContain("background: var(--dui-color-accent-subtle);");
  expect(css).toContain("color: var(--dui-color-accent-text);");
});

test.each(["wide", "compact"])(
  "keeps the Runs view and selected run marked after focus leaves them on a %s viewport",
  async (viewport) => {
    const compact = viewport === "compact";
    if (compact) stubCompactViewport();
    const createdAt = timestampFromMs(1_700_000_000_000);
    const runIds = [
      "0193a000-0000-7000-8000-000000000080",
      "0193a000-0000-7000-8000-000000000081",
    ] as const;
    const workflow = create(WorkflowSchema, {
      workflowId: "one",
      name: "Check",
      revision: 1,
      mode: Mode.GOAL,
      organizationId: "studio",
      runnerProfileId: "linux",
    });
    const transport = createRouterTransport((router) =>
      router.service(WorkflowService, {
        listWorkflows: () => ({ workflows: [workflow] }),
        listRuns: () => ({
          runs: runIds.map((runId) => ({
            runId,
            status: Status.SUCCEEDED,
            createdAt,
          })),
        }),
        getRun: ({ runId }) => ({
          run: {
            runId,
            status: Status.SUCCEEDED,
            createdAt,
            outputJson: JSON.stringify("result of " + runId),
            steps: [
              {
                stepId: "build",
                name: "Build",
                kind: Kind.COMMAND,
                status: Status.SUCCEEDED,
              },
            ],
          },
        }),
      }),
    );
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: Infinity } },
    });
    clients.add(client);
    render(
      <I18nProvider initial={{ lang: "en", messages }}>
        <TransportProvider transport={transport}>
          <QueryClientProvider client={client}>
            <Workflows organizationId="studio" />
          </QueryClientProvider>
        </TransportProvider>
      </I18nProvider>,
    );

    const timeline = await screen.findByRole("region", {
      name: messages.timeline,
    });
    await within(timeline).findByText("Build");
    await within(timeline).findByText('"result of ' + runIds[0] + '"');

    const tabs = {
      edit: screen.getByRole("button", { name: messages.edit }),
      memory: screen.getByRole("button", { name: messages.memory }),
      runs: screen.getByRole("button", { name: messages.runs }),
    };
    const historyRows = compact
      ? []
      : Array.from(
          document.querySelectorAll<HTMLButtonElement>(
            ".history aside.choices button[title]",
          ),
        );
    if (!compact) {
      expect(historyRows[0]!.querySelector("small")).not.toBeNull();
      expect(historyRows[0]!.querySelector(".state")).not.toBeNull();
    }
    const picker = compact
      ? (screen.getByLabelText(messages.runs) as HTMLSelectElement)
      : undefined;

    const expectSelection = () => {
      expect(tabs.runs.getAttribute("aria-pressed")).toBe("true");
      expect(tabs.edit.getAttribute("aria-pressed")).toBe("false");
      expect(tabs.memory.getAttribute("aria-pressed")).toBe("false");
      if (picker) {
        expect(picker.value).toBe(runIds[0]);
        expect(Array.from(picker.options, (option) => option.value)).toEqual([
          ...runIds,
        ]);
      } else {
        expect(historyRows).toHaveLength(2);
        expect(historyRows.map((row) => row.title)).toEqual([...runIds]);
        expect(
          historyRows.map((row) => row.getAttribute("aria-current")),
        ).toEqual(["true", "false"]);
      }
    };
    await waitFor(expectSelection);
    expectSelection();

    // Move keyboard focus and the pointer off the view and run controls.
    const otherControl = screen.getByLabelText(
      messages.runInput,
    ) as HTMLElement;
    await act(async () => {
      otherControl.focus();
      for (const control of [
        tabs.runs,
        ...(historyRows.length ? [historyRows[0]!] : []),
        ...(picker ? [picker] : []),
      ]) {
        fireEvent.mouseLeave(control);
        fireEvent.blur(control);
      }
    });
    expect(document.activeElement).toBe(otherControl);
    expectSelection();
  },
);

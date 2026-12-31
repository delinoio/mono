// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { clone } from "@bufbuild/protobuf";
import { createClient, type Transport } from "@connectrpc/connect";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  type ListTemplatesResponse,
  SnapshotService,
  TemplateSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { shortIdText } from "./components/ui.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  window.sessionStorage.clear();
});

async function press(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

/**
 * Creates one template per name, or lists the templates with `fixedIds` when
 * given, opens the create sandbox dialog and records the source of each
 * `CreateSandbox` request.
 */
async function openFormWithTemplates(
  names: string[],
  fixedIds?: readonly string[],
) {
  const mock = createMockTransport();
  const sources: unknown[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "CreateSandbox") {
        sources.push((rest[3] as CreateSandboxRequest).source);
      }
      const response = await mock.unary(method, ...rest);
      if (method.name === "ListTemplates" && fixedIds) {
        const page = response.message as ListTemplatesResponse;
        const base = page.templates[0]!;
        page.templates = fixedIds.map((templateId, index) => {
          const template = clone(TemplateSchema, base);
          template.templateId = templateId;
          template.name = names[index]!;
          return template;
        });
      }
      return response;
    },
  };
  const client = createClient(SnapshotService, transport);
  const ids: string[] = [];
  if (fixedIds) {
    ids.push(...fixedIds);
  } else {
    for (const name of names) {
      ids.push(
        (
          await client.createTemplate({
            organizationId: MOCK_IDS.acme,
            snapshotId: MOCK_IDS.snapshot,
            name,
          })
        ).template!.templateId,
      );
    }
  }
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
  await press(await screen.findByRole("button", { name: "Create sandbox" }));
  const dialog = await screen.findByRole("dialog", {
    name: "Create a sandbox",
  });
  const trigger = within(dialog).getByRole("combobox", { name: "Source" });
  return { dialog, trigger, ids, sources };
}

/** Selects the option with this accessible name and returns the trigger text. */
async function choose(trigger: HTMLElement, name: string) {
  await press(trigger);
  const option = screen.getByRole("option", { name });
  // The visible text is the accessible name.
  expect(option.textContent).toBe(name);
  await press(option);
  return trigger.textContent;
}

async function submit(dialog: HTMLElement) {
  await press(within(dialog).getByRole("button", { name: "Create" }));
}

describe("source picker templates whose names look the same", () => {
  test.each([0, 1])(
    "identifies template %i in the list and the trigger and sends its id",
    async (selected) => {
      // The names differ only in the length of the space run, which the
      // option and the trigger collapse.
      const names = ["Base image", "Base  image"];
      const { dialog, trigger, ids, sources } =
        await openFormWithTemplates(names);
      const labels = ids.map(
        (id, i) => `Template ${shortIdText(id)}: ${names[i]!}`,
      );
      expect(new Set(labels.map((l) => l.replace(/\s+/g, " "))).size).toBe(2);

      await press(trigger);
      for (const label of labels) {
        // Accessible names collapse the space run, as the rendered text does.
        expect(
          screen.getByRole("option", { name: label.replace(/\s+/g, " ") })
            .textContent,
        ).toBe(label);
      }
      await press(
        screen.getByRole("option", {
          name: labels[selected]!.replace(/\s+/g, " "),
        }),
      );
      expect(trigger.textContent).toBe(labels[selected]!);

      await submit(dialog);
      expect(sources).toEqual([
        { source: { case: "templateId", value: ids[selected]! } },
      ]);
    },
  );

  test("keeps the distinguishing ID suffix visible when two abbreviations match", async () => {
    const ids = [
      "01999aaa-bbbb-7ccc-8ddd-000000210000",
      "01999aaa-bbbb-7ccc-8ddd-000000220000",
    ] as const;
    const names = ["Example Name", "Example  Name"];
    const { dialog, trigger, sources } = await openFormWithTemplates(
      names,
      ids,
    );
    expect(shortIdText(ids[0])).toBe(shortIdText(ids[1]));

    const labels = [
      "Template …10000: Example Name",
      "Template …20000: Example  Name",
    ];
    const closed: string[] = [];
    for (const label of labels) {
      await press(trigger);
      const option = screen.getByRole("option", {
        name: label.replace(/\s+/g, " "),
      });
      expect(option.textContent).toBe(label);
      await press(option);
      closed.push(trigger.textContent!);
    }
    expect(closed).toEqual(labels);
    // The one-line trigger cuts the end with an ellipsis, so the
    // distinguishing digits must appear near its start.
    expect(closed[0]!.search(/10000/)).toBeLessThan(20);
    expect(closed[1]!.search(/20000/)).toBeLessThan(20);

    await submit(dialog);
    expect(sources).toEqual([
      { source: { case: "templateId", value: ids[1] } },
    ]);
  });

  test("keeps the usual labels of distinct names, base images and snapshots", async () => {
    const { dialog, trigger, ids, sources } = await openFormWithTemplates([
      "Base image",
      "Other image",
    ]);
    expect(await choose(trigger, "Linux base image")).toBe("Linux base image");
    expect(await choose(trigger, "Template: Base image")).toBe(
      "Template: Base image",
    );
    await press(trigger);
    const snapshot = screen.getByRole("option", { name: /^Snapshot / });
    const snapshotText = snapshot.textContent;
    await press(snapshot);
    expect(trigger.textContent).toBe(snapshotText);
    expect(await choose(trigger, "Template: Other image")).toBe(
      "Template: Other image",
    );
    await submit(dialog);
    expect(sources).toEqual([
      { source: { case: "templateId", value: ids[1]! } },
    ]);
  });
});

// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import type {
  ListSnapshotsResponse,
  ListTemplatesResponse,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { focusManager } from "@tanstack/react-query";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { onFixtureTeardown, renderConsole } from "./test-support.tsx";

const CONTINUATION = "refreshed-next-page";
const WAITING =
  "Wait for the selected source to load or choose another source.";
const UNAVAILABLE =
  "The selected source is unavailable. Choose another source.";

afterEach(() => focusManager.setFocused(undefined));

async function focusWindow() {
  await act(async () => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

enum Inventory {
  Original,
  Paged,
  Empty,
}

function holdContinuation() {
  let release!: () => void;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  onFixtureTeardown(release);
  return { pending, release };
}

function sourceInventory(method: "ListTemplates" | "ListSnapshots") {
  const mock = createMockTransport();
  const requests: string[] = [];
  const creates: CreateSandboxRequest[] = [];
  const firstContinuation = holdContinuation();
  const retryContinuation = holdContinuation();
  let inventory = Inventory.Original;
  let continuationCalls = 0;
  const transport: Transport = {
    ...mock,
    async unary(rpc, signal, timeout, header, input, contextValues) {
      if (rpc.name === "CreateSandbox") {
        creates.push(input as CreateSandboxRequest);
      }
      const { pageToken } = input as { pageToken: string };
      const response = await mock.unary(
        rpc,
        signal,
        timeout,
        header,
        rpc.name === method && pageToken === CONTINUATION
          ? { ...input, pageToken: "" }
          : input,
        contextValues,
      );
      if (rpc.name !== method) return response;

      requests.push(pageToken);
      if (pageToken === CONTINUATION) {
        continuationCalls += 1;
        if (continuationCalls === 1) {
          await firstContinuation.pending;
          throw new ConnectError("Continuation failed", Code.Internal);
        }
        await retryContinuation.pending;
        return response;
      }
      if (inventory === Inventory.Original) return response;

      const ids = Array.from(
        { length: 200 },
        (_, index) =>
          `0193a000-0000-7000-8000-${String(index).padStart(12, "0")}`,
      );
      const rows =
        method === "ListTemplates"
          ? {
              templates:
                inventory === Inventory.Empty
                  ? []
                  : ids.map((templateId, index) => ({
                      ...(response.message as ListTemplatesResponse)
                        .templates[0]!,
                      templateId,
                      name: `Another template ${index}`,
                    })),
            }
          : {
              snapshots:
                inventory === Inventory.Empty
                  ? []
                  : ids.map((snapshotId) => ({
                      ...(response.message as ListSnapshotsResponse)
                        .snapshots[0]!,
                      snapshotId,
                    })),
            };
      return {
        ...response,
        message: {
          ...response.message,
          ...rows,
          nextPageToken: inventory === Inventory.Paged ? CONTINUATION : "",
        },
      };
    },
  };
  return {
    transport,
    requests,
    creates,
    firstContinuation,
    retryContinuation,
    setInventory: (next: Inventory) => {
      inventory = next;
    },
  };
}

test.each([
  {
    method: "ListTemplates",
    optionName: /^Template: /,
    retryName: "Try again loading templates",
  },
  {
    method: "ListSnapshots",
    optionName: /^Snapshot /,
    retryName: "Try again loading snapshots",
  },
] as const)(
  "keeps the selected source across $method refresh and retry",
  async ({ method, optionName, retryName }) => {
    const fixture = sourceInventory(method);
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: fixture.transport,
    });
    await click(await screen.findByRole("button", { name: "Create sandbox" }));
    const dialog = within(
      await screen.findByRole("dialog", { name: "Create a sandbox" }),
    );
    const source = await dialog.findByRole("combobox", { name: "Source" });
    const create = dialog.getByRole<HTMLButtonElement>("button", {
      name: "Create",
    });
    const labels = dialog.getByRole<HTMLTextAreaElement>("textbox", {
      name: "Labels",
    });
    await click(source);
    const option = await screen.findByRole("option", { name: optionName });
    const originalLabel = option.textContent;
    await click(option);
    await act(async () => {
      fireEvent.input(labels, { target: { value: "team=QA" } });
    });
    expect(labels.value).toBe("team=QA");
    expect(source.textContent).toBe(originalLabel);
    expect(create.disabled).toBe(false);

    fixture.setInventory(Inventory.Paged);
    fixture.requests.length = 0;
    await focusWindow();
    await waitFor(() => expect(fixture.requests).toEqual(["", CONTINUATION]));
    expect(source.textContent).toBe(originalLabel);
    expect(dialog.getByText(WAITING)).toBeDefined();
    expect(create.disabled).toBe(true);
    fireEvent.submit(create.closest("form")!);
    expect(fixture.creates).toHaveLength(0);

    await act(async () => fixture.firstContinuation.release());
    const retry = await dialog.findByRole("button", { name: retryName });
    expect(source.textContent).toBe(originalLabel);
    expect(dialog.getByText(WAITING)).toBeDefined();
    expect(create.disabled).toBe(true);
    await click(retry);
    await waitFor(() =>
      expect(fixture.requests).toEqual(["", CONTINUATION, CONTINUATION]),
    );
    expect(source.textContent).toBe(originalLabel);
    expect(dialog.getByText(WAITING)).toBeDefined();
    expect(create.disabled).toBe(true);

    await act(async () => fixture.retryContinuation.release());
    await waitFor(() => expect(create.disabled).toBe(false));
    expect(source.textContent).toBe(originalLabel);
    expect(dialog.queryByText(WAITING)).toBeNull();

    fixture.setInventory(Inventory.Empty);
    await focusWindow();
    await dialog.findByText(UNAVAILABLE);
    expect(source.textContent).toBe("Choose a source");
    expect(source.getAttribute("aria-invalid")).toBe("true");
    expect(create.disabled).toBe(true);
    expect(labels.value).toBe("team=QA");
    expect(fixture.creates).toHaveLength(0);

    fixture.setInventory(Inventory.Original);
    fixture.requests.length = 0;
    await focusWindow();
    await waitFor(() => expect(fixture.requests).toEqual([""]));
    await click(source);
    const restoredOption = await screen.findByRole("option", {
      name: optionName,
    });
    expect(source.textContent).toBe("Choose a source");
    await click(restoredOption);
    expect(source.textContent).toBe(originalLabel);
    expect(dialog.queryByText(UNAVAILABLE)).toBeNull();
    expect(create.disabled).toBe(false);
  },
  60_000,
);

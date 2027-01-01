// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  type ListSnapshotsResponse,
  SnapshotSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

const LAST_SNAPSHOT_ID = "0193a000-0000-7000-8000-0000000000b2";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  window.sessionStorage.clear();
});

describe("source picker template continuation", () => {
  test("keeps the highlighted snapshot visible when a template page arrives", async () => {
    const mock = createMockTransport({ extraTemplates: 399 });
    const requests: CreateSandboxRequest[] = [];
    let requestedSecondPage = false;
    let releaseSecondPage: (() => void) | undefined;
    // Workaround: the console tsconfig lib lacks Promise.withResolvers.
    // Remove this wrapper when the lib target includes ES2024.
    const secondPage = new Promise<void>((resolve) => {
      releaseSecondPage = resolve;
    });
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
          throw new ConnectError("Rejected in the test", Code.InvalidArgument);
        }
        if (method.name === "ListSnapshots") {
          const response = await mock.unary(method, ...rest);
          const page = response.message as ListSnapshotsResponse;
          const first = page.snapshots[0]!;
          const second = clone(SnapshotSchema, first);
          second.snapshotId = LAST_SNAPSHOT_ID;
          page.snapshots = [first, second];
          page.nextPageToken = "";
          return response;
        }
        if (method.name === "ListTemplates") {
          const { pageToken = "" } = rest[3] as { pageToken?: string };
          if (pageToken !== "") {
            requestedSecondPage = true;
            await secondPage;
          }
        }
        return mock.unary(method, ...rest);
      },
    };

    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }),
      );
    });
    const dialog = await screen.findByRole("dialog", {
      name: "Create a sandbox",
    });
    const trigger = await within(dialog).findByRole("combobox", {
      name: "Source",
    });
    await waitFor(() => expect(requestedSecondPage).toBe(true));

    await act(async () => {
      trigger.focus();
      fireEvent.click(trigger);
    });
    await settle(30);
    expect(await screen.findByRole("listbox")).toBeTruthy();
    expect(screen.getAllByRole("option")).toHaveLength(205);
    const initial = document.activeElement as HTMLElement;
    expect(initial.getAttribute("role")).toBe("option");

    await act(async () => {
      fireEvent.keyDown(initial, { key: "End" });
    });
    const highlighted = document.activeElement as HTMLElement;
    const snapshots = screen.getAllByRole("option", { name: /^Snapshot / });
    expect(highlighted).toBe(snapshots.at(-1));
    expect(highlighted.textContent).toContain("00b2");
    expect(highlighted.getAttribute("data-highlighted")).toBe("");
    const highlightedText = highlighted.textContent;

    const scrolls: { target: Element; options?: ScrollIntoViewOptions }[] = [];
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (
      options?: ScrollIntoViewOptions,
    ) {
      scrolls.push({ target: this, options });
    };
    try {
      await act(async () => {
        releaseSecondPage?.();
      });
      await waitFor(() =>
        expect(screen.getAllByRole("option")).toHaveLength(405),
      );
      await settle(30);
      expect(document.activeElement).toBe(highlighted);
      expect(highlighted.getAttribute("data-highlighted")).toBe("");
      expect(scrolls).toContainEqual({
        target: highlighted,
        options: { block: "nearest" },
      });

      await act(async () => {
        fireEvent.keyDown(highlighted, { key: "Enter" });
      });
      await settle(30);
      expect(trigger.textContent).toBe(highlightedText);

      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
      });
      await waitFor(() => expect(requests).toHaveLength(1));
      expect(requests[0]?.source).toEqual({
        source: { case: "snapshotId", value: LAST_SNAPSHOT_ID },
      });
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView;
    }
  });
});

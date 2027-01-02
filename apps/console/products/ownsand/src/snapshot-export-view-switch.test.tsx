// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { SnapshotExportState } from "@delino/ownsand-protos/v1/common_pb";
import type {
  ExportSnapshotResponse,
  ListSnapshotsRequest,
  ListSnapshotsResponse,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
  TEST_SETUP_MS,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * Wraps the mock so ExportSnapshot returns the snapshot as EXPORTING and every
 * later first page of ListSnapshots reports EXPORTING for that snapshot.
 */
function exportReportingTransport(): Transport {
  const mock = createMockTransport();
  const state = { exportStarted: false };
  return {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === "ExportSnapshot") {
        const response = await mock.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        state.exportStarted = true;
        const message = response.message as unknown as ExportSnapshotResponse;
        if (message.snapshot !== undefined) {
          message.snapshot.exportState = SnapshotExportState.EXPORTING;
        }
        return response;
      }
      const response = await mock.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
      if (
        method.name === "ListSnapshots" &&
        state.exportStarted &&
        (input as ListSnapshotsRequest).pageToken === ""
      ) {
        const page = response.message as unknown as ListSnapshotsResponse;
        for (const snapshot of page.snapshots) {
          if (snapshot.snapshotId === MOCK_IDS.snapshot) {
            snapshot.exportState = SnapshotExportState.EXPORTING;
          }
        }
      }
      return response;
    },
  };
}

describe("a snapshot export pending across a view switch", () => {
  test(
    "keeps the same snapshot protected until its request finishes",
    async () => {
      const held = holdingTransport(
        ["ExportSnapshot"],
        () => true,
        exportReportingTransport(),
      );
      onFixtureTeardown(held.releaseAll);
      renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
        transport: held.transport,
      });

      const list = await screen.findByRole("list", { name: "Snapshots" }, WAIT);
      const row = within(list).getByRole("listitem");
      expect(within(row).getByText("Only on its device")).toBeTruthy();
      const exportName = `Export snapshot ${shortIdText(MOCK_IDS.snapshot)}`;
      const exportStarted = `Export started for snapshot ${shortIdText(MOCK_IDS.snapshot)}.`;
      const exportButton = within(row).getByRole("button", {
        name: exportName,
      });

      // Enter on a native button produces a click event. Two activations
      // arrive before the first request renders its pending state.
      await act(async () => {
        fireEvent.click(exportButton);
        fireEvent.click(exportButton);
      });
      await waitFor(
        () => expect(held.calls.ExportSnapshot).toHaveLength(1),
        WAIT,
      );
      await settle(100);
      expect(held.seen.ExportSnapshot).toBe(1);
      expect(exportButton.getAttribute("aria-disabled")).toBe("true");
      expect(screen.queryByText(exportStarted)).toBeNull();

      await act(async () => {
        fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
      });
      const templateList = await screen.findByRole(
        "list",
        { name: "Templates" },
        WAIT,
      );
      expect(within(templateList).getByText("node-24-toolchain")).toBeTruthy();

      await act(async () => {
        fireEvent.click(screen.getByRole("radio", { name: /^Snapshots \(/ }));
      });
      const returnedList = await screen.findByRole(
        "list",
        { name: "Snapshots" },
        WAIT,
      );
      const returnedRow = within(returnedList).getByRole("listitem");
      const returnedExport = within(returnedRow).getByRole("button", {
        name: exportName,
      });
      await waitFor(
        () => expect(returnedExport.getAttribute("aria-disabled")).toBe("true"),
        WAIT,
      );
      expect(returnedExport.getAttribute("aria-busy")).toBe("true");

      await act(async () => {
        fireEvent.click(returnedExport);
      });
      await settle(100);
      expect(held.seen.ExportSnapshot).toBe(1);
      expect(held.calls.ExportSnapshot).toHaveLength(1);
      expect(screen.queryByText(exportStarted)).toBeNull();

      await act(async () => {
        held.calls.ExportSnapshot![0]!.settle();
      });
      await waitFor(
        () => expect(within(returnedRow).getByText("Exporting")).toBeTruthy(),
        WAIT,
      );
      expect(await screen.findAllByText(exportStarted, {}, WAIT)).toHaveLength(
        1,
      );
      expect(
        within(returnedRow).queryByRole("button", { name: exportName }),
      ).toBeNull();
      expect(held.seen.ExportSnapshot).toBe(1);
    },
    TEST_SETUP_MS + 3 * WAIT.timeout,
  );
});

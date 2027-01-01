// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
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
import { POLL_INTERVAL_MS } from "./api.ts";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const TEST_TIMEOUT_MS = 60_000;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
  toast.dismiss();
});

/**
 * The seeded Acme organization has one READY snapshot that is only on its
 * device and one template. ExportSnapshot returns the snapshot in
 * `responseExportState`, and every later first page of ListSnapshots reports
 * the state in `readExportState`. The first post-export first page fails with
 * `internal` when `failFirstReadback` is set.
 */
function exportTransport(
  failFirstReadback: boolean,
  responseExportState: SnapshotExportState = SnapshotExportState.EXPORTING,
) {
  const mock = createMockTransport();
  const state = {
    listReads: 0,
    postExportReads: 0,
    failFirstReadback,
    exportStarted: false,
    readExportState: SnapshotExportState.EXPORTING,
  };
  const transport: Transport = {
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
          message.snapshot.exportState = responseExportState;
        }
        return response;
      }
      if (method.name === "ListSnapshots") {
        const request = input as ListSnapshotsRequest;
        if (request.pageToken === "") {
          state.listReads += 1;
          if (state.exportStarted) {
            state.postExportReads += 1;
            if (state.failFirstReadback && state.postExportReads === 1) {
              throw new ConnectError(
                "the snapshot refresh failed",
                Code.Internal,
              );
            }
          }
        }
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
            snapshot.exportState = state.readExportState;
          }
        }
      }
      return response;
    },
  };
  return { transport, state };
}

function snapshotRow(): HTMLElement {
  const list = screen.getByRole("list", { name: "Snapshots" });
  return within(list).getByRole("listitem");
}

async function runExportTracking(failFirstReadback: boolean) {
  const { transport, state } = exportTransport(failFirstReadback);
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
  await screen.findByRole("list", { name: "Snapshots" }, WAIT);
  const row = snapshotRow();
  expect(within(row).getByText("Only on its device")).toBeTruthy();

  await act(async () => {
    fireEvent.click(
      within(row).getByRole("button", {
        name: `Export snapshot ${shortIdText(MOCK_IDS.snapshot)}`,
      }),
    );
  });
  await waitFor(() => expect(state.postExportReads).toBe(1), WAIT);
  expect(
    (
      await screen.findAllByText(
        `Export started for snapshot ${shortIdText(MOCK_IDS.snapshot)}.`,
        {},
        WAIT,
      )
    ).length,
  ).toBeGreaterThan(0);
  if (failFirstReadback) {
    await screen.findByText(/The last refresh failed/, {}, WAIT);
  }
  // The confirmed export stays visible and unavailable after the failed
  // readback, like it does after a successful one.
  await waitFor(
    () => expect(within(row).getByText("Exporting")).toBeTruthy(),
    WAIT,
  );
  expect(
    within(row).queryByRole("button", { name: /^Export snapshot/ }),
  ).toBeNull();
  const readsAfterReadback = state.listReads;

  // The poll reads the exporting snapshot once before it settles.
  await act(async () => {
    await rs.advanceTimersByTimeAsync(POLL_INTERVAL_MS + 900);
  });
  expect(state.listReads).toBe(readsAfterReadback + 1);
  await waitFor(
    () => expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    WAIT,
  );
  expect(within(row).getByText("Exporting")).toBeTruthy();
  expect(
    within(row).queryByRole("button", { name: /^Export snapshot/ }),
  ).toBeNull();

  // The next poll reads the settled export and stops polling.
  state.readExportState = SnapshotExportState.EXPORTED;
  await act(async () => {
    await rs.advanceTimersByTimeAsync(POLL_INTERVAL_MS + 900);
  });
  expect(state.listReads).toBe(readsAfterReadback + 2);
  await waitFor(
    () => expect(within(row).getByText("Exported")).toBeTruthy(),
    WAIT,
  );
  expect(
    within(row).queryByRole("button", { name: /^Export snapshot/ }),
  ).toBeNull();
  await act(async () => {
    await rs.advanceTimersByTimeAsync(2 * POLL_INTERVAL_MS + 900);
  });
  expect(state.listReads).toBe(readsAfterReadback + 2);
  return state.listReads;
}

describe("an export of a snapshot that is already exported", () => {
  test(
    "reports that the export is already complete",
    async () => {
      const { transport, state } = exportTransport(
        false,
        SnapshotExportState.EXPORTED,
      );
      state.readExportState = SnapshotExportState.EXPORTED;
      renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
      await screen.findByRole("list", { name: "Snapshots" }, WAIT);
      const row = snapshotRow();
      expect(within(row).getByText("Only on its device")).toBeTruthy();

      await act(async () => {
        fireEvent.click(
          within(row).getByRole("button", {
            name: `Export snapshot ${shortIdText(MOCK_IDS.snapshot)}`,
          }),
        );
      });
      expect(
        await screen.findAllByText(
          `Export already complete for snapshot ${shortIdText(MOCK_IDS.snapshot)}.`,
          {},
          WAIT,
        ),
      ).toHaveLength(1);
      expect(
        screen.queryByText(
          `Export started for snapshot ${shortIdText(MOCK_IDS.snapshot)}.`,
        ),
      ).toBeNull();
      await waitFor(
        () => expect(within(row).getByText("Exported")).toBeTruthy(),
        WAIT,
      );
      expect(
        within(row).queryByRole("button", { name: /^Export snapshot/ }),
      ).toBeNull();
    },
    TEST_TIMEOUT_MS,
  );
});

describe("a confirmed snapshot export whose list refresh fails", () => {
  test(
    "keeps the confirmed state and polls until the export settles",
    async () => {
      rs.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      const controlReads = await runExportTracking(false);
      cleanup();
      toast.dismiss();
      const failedReads = await runExportTracking(true);
      // The initial read, the readback and the poll for each state.
      expect(controlReads).toBe(4);
      expect(failedReads).toBe(controlReads);
    },
    TEST_TIMEOUT_MS,
  );
});

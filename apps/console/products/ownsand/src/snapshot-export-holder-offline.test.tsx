// SPDX-License-Identifier: Apache-2.0
// A snapshot whose holder has no live agent channel cannot be exported until
// that device reconnects. The console reports that requirement instead of a
// general OwnSand service outage, while another snapshot in the same list can
// still export.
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
  ExportSnapshotRequest,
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
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SECOND_SNAPSHOT_ID = "0193a000-0000-7000-8000-0000000000b2";
const SNAPSHOT_IDS = [MOCK_IDS.snapshot, SECOND_SNAPSHOT_ID] as const;
const HOLDER_UNAVAILABLE =
  "no device that holds the snapshot has a live agent channel";
const SERVICE_OUTAGE =
  "OwnSand is not available right now. Try again in a moment.";
const RECONNECT_GUIDANCE =
  "A device with a copy of this snapshot needs to reconnect before it can be exported. Reconnect the device, then try again.";

rs.setConfig({ testTimeout: 30_000 });

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * Two READY local snapshots on different devices. ExportSnapshot fails for
 * `failingId` with the control plane's unavailable response when no holder
 * has a live agent channel, and returns EXPORTING for the other snapshot.
 * The next inventory read reports the successful snapshot as EXPORTED.
 */
function holderOfflineTransport(failingId: string): Transport {
  const base = createMockTransport({ extraSnapshotIds: [SECOND_SNAPSHOT_ID] });
  let exportedId: string | undefined;
  const holderDevice = (snapshotId: string) =>
    snapshotId === MOCK_IDS.snapshot ? MOCK_IDS.buildBox : MOCK_IDS.studioMac;
  return {
    ...base,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === "ExportSnapshot") {
        const request = input as ExportSnapshotRequest;
        if (request.snapshotId === failingId) {
          throw new ConnectError(HOLDER_UNAVAILABLE, Code.Unavailable);
        }
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        exportedId = request.snapshotId;
        const message = response.message as unknown as ExportSnapshotResponse;
        if (message.snapshot !== undefined) {
          message.snapshot.exportState = SnapshotExportState.EXPORTING;
        }
        return response;
      }
      const response = await base.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
      if (
        method.name === "ListSnapshots" &&
        (input as ListSnapshotsRequest).pageToken === ""
      ) {
        const page = response.message as unknown as ListSnapshotsResponse;
        for (const snapshot of page.snapshots) {
          snapshot.deviceId = holderDevice(snapshot.snapshotId);
          if (snapshot.snapshotId === exportedId) {
            snapshot.exportState = SnapshotExportState.EXPORTED;
          }
        }
      }
      return response;
    },
  };
}

function rowFor(snapshotId: string): HTMLElement {
  const row = within(screen.getByRole("list", { name: "Snapshots" }))
    .getByText(shortIdText(snapshotId))
    .closest("li");
  if (row === null) throw new Error(`Missing row for snapshot ${snapshotId}`);
  return row;
}

async function runCase(failingId: string) {
  const successId = SNAPSHOT_IDS.find((id) => id !== failingId)!;
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
    transport: holderOfflineTransport(failingId),
  });
  const list = await screen.findByRole("list", { name: "Snapshots" }, WAIT);
  await waitFor(
    () => expect(within(list).getAllByRole("listitem")).toHaveLength(2),
    WAIT,
  );
  expect(within(rowFor(MOCK_IDS.snapshot)).getByText("Ready")).toBeTruthy();
  expect(within(rowFor(SECOND_SNAPSHOT_ID)).getByText("Ready")).toBeTruthy();

  for (const snapshotId of SNAPSHOT_IDS) {
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", {
          name: `Export snapshot ${shortIdText(snapshotId)}`,
        }),
      );
    });
  }

  const started = `Export started for snapshot ${shortIdText(successId)}.`;
  const failed = `Export failed for snapshot ${shortIdText(failingId)}. ${RECONNECT_GUIDANCE}`;
  expect(
    (await screen.findAllByText(started, {}, WAIT)).length,
  ).toBeGreaterThan(0);
  expect((await screen.findAllByText(failed, {}, WAIT)).length).toBeGreaterThan(
    0,
  );
  expect(
    screen.queryByText(
      `Export failed for snapshot ${shortIdText(failingId)}. ${SERVICE_OUTAGE}`,
    ),
  ).toBeNull();

  await waitFor(
    () => expect(within(rowFor(successId)).getByText("Exported")).toBeTruthy(),
    WAIT,
  );
  expect(within(rowFor(failingId)).getByText("Ready")).toBeTruthy();
  expect(
    within(rowFor(failingId)).getByText("Only on its device"),
  ).toBeTruthy();
  expect(
    within(rowFor(failingId))
      .getByRole("button", {
        name: `Export snapshot ${shortIdText(failingId)}`,
      })
      .getAttribute("aria-disabled"),
  ).not.toBe("true");
  expect(within(rowFor(failingId)).queryByText("Exported")).toBeNull();
}

describe("snapshot export with an offline holder", () => {
  test.each(SNAPSHOT_IDS)(
    "asks the holder of %s to reconnect instead of reporting an outage",
    async (failingId) => {
      await runCase(failingId);
    },
  );
});

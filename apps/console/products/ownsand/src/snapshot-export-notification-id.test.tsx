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
  ExportSnapshotRequest,
  ExportSnapshotResponse,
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
  type HeldCall,
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SECOND_SNAPSHOT_ID = "0193a000-0000-7000-8000-0000000000b2";
const SNAPSHOT_IDS = [MOCK_IDS.snapshot, SECOND_SNAPSHOT_ID] as const;
const UNAVAILABLE =
  "OwnSand is not available right now. Try again in a moment.";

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
 * Two READY local snapshots. ExportSnapshot confirms each export as EXPORTING,
 * while the later ListSnapshots read reports the state of the mock.
 */
function exportingTransport(): Transport {
  const mock = createMockTransport({ extraSnapshotIds: [SECOND_SNAPSHOT_ID] });
  return {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      const response = await mock.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
      if (method.name === "ExportSnapshot") {
        const message = response.message as unknown as ExportSnapshotResponse;
        if (message.snapshot !== undefined) {
          message.snapshot.exportState = SnapshotExportState.EXPORTING;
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

async function settleCall(call: HeldCall, error?: Error) {
  await act(async () => {
    call.settle(error);
    await new Promise((resolve) => setTimeout(resolve, 30));
  });
}

async function runCase(successId: string) {
  const failedId = SNAPSHOT_IDS.find((id) => id !== successId)!;
  let holdListReads = false;
  const held = holdingTransport(
    ["ExportSnapshot", "ListSnapshots"],
    (method) =>
      method === "ExportSnapshot" ||
      (method === "ListSnapshots" && holdListReads),
    exportingTransport(),
  );
  onFixtureTeardown(held.releaseAll);
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
    transport: held.transport,
  });
  await screen.findByRole("list", { name: "Snapshots" }, WAIT);
  await settle(60);
  expect(
    within(screen.getByRole("list", { name: "Snapshots" })).getAllByRole(
      "listitem",
    ),
  ).toHaveLength(2);

  for (const snapshotId of SNAPSHOT_IDS) {
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", {
          name: `Export snapshot ${shortIdText(snapshotId)}`,
        }),
      );
    });
  }
  await waitFor(() => expect(held.calls.ExportSnapshot).toHaveLength(2), WAIT);
  const callFor = (snapshotId: string) =>
    held.calls.ExportSnapshot!.find(
      (call) => (call.input as ExportSnapshotRequest).snapshotId === snapshotId,
    )!;

  holdListReads = true;
  await settleCall(
    callFor(failedId),
    new ConnectError("no agent", Code.Unavailable),
  );
  await settleCall(callFor(successId));

  const started = `Export started for snapshot ${shortIdText(successId)}.`;
  const failed = `Export failed for snapshot ${shortIdText(failedId)}. ${UNAVAILABLE}`;
  expect(
    (await screen.findAllByText(started, {}, WAIT)).length,
  ).toBeGreaterThan(0);
  expect((await screen.findAllByText(failed, {}, WAIT)).length).toBeGreaterThan(
    0,
  );
  expect(
    screen.queryByText(`Export started for snapshot ${shortIdText(failedId)}.`),
  ).toBeNull();
  expect(
    screen.queryByText(
      `Export failed for snapshot ${shortIdText(successId)}. ${UNAVAILABLE}`,
    ),
  ).toBeNull();

  await waitFor(() => expect(held.calls.ListSnapshots).toHaveLength(1), WAIT);
  await waitFor(
    () => expect(within(rowFor(successId)).getByText("Exporting")).toBeTruthy(),
    WAIT,
  );
  expect(
    within(rowFor(successId)).queryByRole("button", {
      name: /^Export snapshot/,
    }),
  ).toBeNull();
  expect(within(rowFor(failedId)).getByText("Ready")).toBeTruthy();
  expect(within(rowFor(failedId)).getByText("Only on its device")).toBeTruthy();
  expect(
    within(rowFor(failedId))
      .getByRole("button", {
        name: `Export snapshot ${shortIdText(failedId)}`,
      })
      .getAttribute("aria-disabled"),
  ).not.toBe("true");

  await settleCall(held.calls.ListSnapshots![0]!);
  await waitFor(
    () => expect(within(rowFor(successId)).getByText("Exported")).toBeTruthy(),
    WAIT,
  );
  expect(within(rowFor(failedId)).getByText("Ready")).toBeTruthy();
  expect(within(rowFor(failedId)).getByText("Only on its device")).toBeTruthy();
  expect(
    within(rowFor(failedId)).getByRole("button", {
      name: `Export snapshot ${shortIdText(failedId)}`,
    }),
  ).toBeTruthy();
}

describe("concurrent snapshot export notifications", () => {
  test.each(SNAPSHOT_IDS)(
    "names each snapshot when %s succeeds",
    async (successId) => {
      await runCase(successId);
    },
  );
});

// SPDX-License-Identifier: Apache-2.0
// Ended request history can include historical requests of a retired workload
// kind (agent sessions), so the Requests description must account for them.
// The Kind filter keeps only current workload kinds and reads a historical
// kind in the address as no filter.
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  Priority,
  RequestEndReason,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import type { ListRequestsRequest } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { screen } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  expectOptionNames,
  renderConsole,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

const HISTORICAL_AGENT_SESSION = "0193b000-0000-7000-8000-0000000000e8";
const ENDED_JOB = "0193b000-0000-7000-8000-0000000000e7";
const at = timestampFromMs(Date.UTC(2026, 11, 24, 9, 30));
const DESCRIPTION =
  "The list shows GitHub Actions jobs and dev sessions, plus historical requests from retired workload kinds. Active requests are sorted by priority, highest first, then by queue time, oldest first. When shown, ended requests follow, most recently ended first. A request that changes while more pages load, including one that ends, keeps its loaded position until the list reloads.";

function historicalTransport(): {
  transport: Transport;
  listed: ListRequestsRequest[];
} {
  const mock = createMockTransport({
    workFixtures: [
      {
        organizationId: MOCK_IDS.acme,
        requests: [
          {
            requestId: HISTORICAL_AGENT_SESSION,
            runnerProfileId: MOCK_IDS.linuxProfile,
            // Historical agent session requests remain in ended history with
            // the retired workload kind value.
            kind: 2 as WorkloadKind,
            sourceKey: "historical-vendor-request-41",
            state: RequestState.ENDED,
            endReason: RequestEndReason.COMPLETED,
            priority: Priority.NORMAL,
            queuedAt: at,
            endedAt: at,
          },
          {
            requestId: ENDED_JOB,
            runnerProfileId: MOCK_IDS.linuxProfile,
            kind: WorkloadKind.GITHUB_JOB,
            sourceKey: "30999997",
            state: RequestState.ENDED,
            endReason: RequestEndReason.COMPLETED,
            priority: Priority.HIGH,
            queuedAt: at,
            endedAt: at,
          },
        ],
      },
    ],
  });
  const listed: ListRequestsRequest[] = [];
  const transport: Transport = {
    ...mock,
    unary(method, ...args) {
      if (method.name === "ListRequests") {
        listed.push(args[3] as ListRequestsRequest);
      }
      return mock.unary(method, ...args);
    },
  };
  return { transport, listed };
}

describe("Requests description for historical agent sessions", () => {
  test("accounts for historical rows and offers only current kind choices", async () => {
    const { transport, listed } = historicalTransport();
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests?ended=1&kind=2`, {
      transport,
    });

    await screen.findByRole("table", { name: "Requests" });
    expect(screen.getByText(DESCRIPTION)).toBeTruthy();
    expect(screen.getByRole("row", { name: /0193b000…00e8/ })).toBeTruthy();
    expect(screen.getByRole("row", { name: /0193b000…00e7/ })).toBeTruthy();

    const kind = screen.getByRole("combobox", { name: "Kind" });
    expect(kind.textContent).toContain("All kinds");
    await click(kind);
    expectOptionNames(await screen.findAllByRole("option"), [
      "All kinds",
      "GitHub job",
      "Dev session",
    ]);

    // A kind that the page does not offer reads as no filter, so the wire
    // request stays valid for the server's defined WorkloadKind values.
    expect(listed.at(-1)).toMatchObject({
      kind: WorkloadKind.UNSPECIFIED,
      includeEnded: true,
    });
  });
});

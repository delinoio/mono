// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Priority,
  RequestEndReason,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

export const REQUEST_HISTORY_ORDER_FIXTURE =
  "sandrun-e2e-request-history-order";
export const NEWER_ENDED_REQUEST_ID = "0193b000-0000-7000-8000-0000000000f1";
export const NEWER_ENDED_REQUEST_SOURCE = "acme-robotics/site · lint";

/**
 * Adds a second ended request to the Acme organization that ended after the
 * seeded deploy request, so the history table has two ended rows whose order
 * depends on the end time. The shared seed stays unchanged.
 */
export function requestHistoryOrderFixtures(): MockTransportOptions["workFixtures"] {
  const now = Date.now();
  return [
    {
      organizationId: MOCK_IDS.acme,
      requests: [
        {
          requestId: NEWER_ENDED_REQUEST_ID,
          runnerProfileId: MOCK_IDS.linuxProfile,
          kind: WorkloadKind.GITHUB_JOB,
          sourceKey: "30999998",
          state: RequestState.ENDED,
          endReason: RequestEndReason.COMPLETED,
          priority: Priority.HIGH,
          queuedAt: timestampFromMs(now - 3_600_000),
          startedAt: timestampFromMs(now - 3_500_000),
          endedAt: timestampFromMs(now - 3_000_000),
          githubJob: {
            githubInstallationId: 41_000_001n,
            repositoryFullName: "acme-robotics/site",
            githubWorkflowRunId: 76_001n,
            jobName: "lint",
            githubJobId: 30_999_998n,
          },
        },
      ],
    },
  ];
}

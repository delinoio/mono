// SPDX-License-Identifier: Apache-2.0
import {
  GuestOs,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

/**
 * Session storage key that adds one active runner of the `linux-check` profile
 * to the Acme runners. The seeded active runners all use `linux-build`, so a
 * Runners table that ignores the profile filter would otherwise look like a
 * filtered one. The value is only a marker.
 */
export const CONTRASTING_RUNNER_FIXTURE = "sandrun-e2e-contrasting-runner";

export function contrastingRunnerFixtures(): MockTransportOptions["workFixtures"] {
  return [
    {
      organizationId: MOCK_IDS.acme,
      runners: [
        {
          runnerId: "0193b000-0000-7000-8000-0000000000f4",
          runnerProfileId: MOCK_IDS.linuxDevProfile,
          kind: WorkloadKind.DEV_SESSION,
          state: RunnerState.WARM,
          guestOs: GuestOs.LINUX,
          ownsandDeviceId: MOCK_IDS.linuxDevice,
        },
      ],
    },
  ];
}

// SPDX-License-Identifier: Apache-2.0
import { timestampNow } from "@bufbuild/protobuf/wkt";
import {
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  DeviceState,
  GuestOs,
  RequestState,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  MOCK_IDS,
  MOCK_USER,
  type MockTransportOptions,
} from "../src/mock/mock-api.ts";

export const DEV_SESSION_OFFLINE_FIXTURE = "sandrun-e2e-dev-session-offline";
export const OFFLINE_SESSION_LABEL = "offline session";
const DEV_SESSION_ID = "0193b000-0000-7000-8000-0000000000e9";

/**
 * Serves one RESUME_QUEUED dev session on an OFFLINE device for Acme, so the
 * narrow dev session card shows its state and offline badges together.
 */
export function devSessionOfflineFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  options?: MockTransportOptions,
): Transport {
  const mock = createMock({
    ...options,
    workFixtures: [
      ...(options?.workFixtures ?? []),
      {
        organizationId: MOCK_IDS.acme,
        devSessions: [
          {
            devSessionId: DEV_SESSION_ID,
            runnerProfileId: MOCK_IDS.devProfile,
            runnerProfileName: "windows-dev",
            ownerUserId: MOCK_USER,
            label: OFFLINE_SESSION_LABEL,
            guestOs: GuestOs.WINDOWS,
            state: RequestState.RESUME_QUEUED,
            deviceState: DeviceState.OFFLINE,
            queuedAt: timestampNow(),
          },
        ],
      },
    ],
  });
  const sessions = createClient(DevSessionService, mock);
  const fixture = createRouterTransport((router) => {
    router.rpc(
      DevSessionService.method.listDevSessions,
      async (request, { signal }) => {
        const response = await sessions.listDevSessions(request, { signal });
        if (request.organizationId !== MOCK_IDS.acme) return response;
        return {
          ...response,
          devSessions: response.devSessions.filter(
            (session) => session.devSessionId === DEV_SESSION_ID,
          ),
        };
      },
    );
  });
  return {
    ...mock,
    unary: (method, ...args) =>
      (method.name === DevSessionService.method.listDevSessions.name
        ? fixture
        : mock
      ).unary(method, ...args),
  };
}

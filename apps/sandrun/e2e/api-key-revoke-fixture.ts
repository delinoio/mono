// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS, MOCK_USER } from "../src/mock/mock-api.ts";

export const API_KEY_REVOKE_FIXTURE = "sandrun-e2e-api-key-revoke";
export const API_KEY_FIXTURE_TIME = Date.UTC(2025, 0, 2);
export const DISTINCT_KEY_ID = "0193b000-0000-7000-8000-000000000092";
export const EXPIRED_KEY_ID = "0193b000-0000-7000-8000-000000000093";
export const SHARED_PREFIX_KEY_ID = "0193b000-0000-7000-8000-000000000094";

export const apiKeyRevokeFixtures = [
  { apiKeyId: DISTINCT_KEY_ID, displayPrefix: "sandrun_2aBc" },
  {
    apiKeyId: EXPIRED_KEY_ID,
    displayPrefix: "sandrun_9xYz",
    expiresAt: timestampFromMs(API_KEY_FIXTURE_TIME),
  },
  { apiKeyId: SHARED_PREFIX_KEY_ID, displayPrefix: "sandrun_9xYz" },
  {
    apiKeyId: "0193b000-0000-7000-8000-000000000095",
    name: "old-deploy",
    displayPrefix: "sandrun_0mNo",
    state: ApiKeyState.REVOKED,
    revokedAt: timestampFromMs(API_KEY_FIXTURE_TIME),
  },
].map((key) => ({
  name: "deploy-bot",
  state: ApiKeyState.ACTIVE,
  organizationId: MOCK_IDS.acme,
  userId: MOCK_USER,
  createdAt: timestampFromMs(Date.UTC(2025, 0, 1)),
  ...key,
}));

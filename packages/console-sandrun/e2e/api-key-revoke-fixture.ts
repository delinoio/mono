// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  type ListApiKeysResponse,
  ApiKeySchema,
} from "@delino/sandrun-protos/v1/api_key_pb";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS, MOCK_USER } from "../src/mock/mock-api.ts";

export const API_KEY_REVOKE_FIXTURE = "sandrun-e2e-api-key-revoke";
export const API_KEY_FIXTURE_TIME = Date.UTC(2025, 0, 2);
export const DISTINCT_KEY_ID = "0193b000-0000-7000-8000-000000000092";
export const EXPIRED_KEY_ID = "0193b000-0000-7000-8000-000000000093";
export const SHARED_PREFIX_KEY_ID = "0193b000-0000-7000-8000-000000000094";
/**
 * Session storage key that arms a colliding key. While it holds `armed`,
 * every API key list read also returns a key that shares the name and display
 * prefix of the distinct key, so a refresh adds a collision to the loaded
 * keys without a change to the mock's backing store.
 */
export const API_KEY_COLLISION_FIXTURE = "sandrun-e2e-api-key-collision";
export const COLLIDING_KEY_ID = "0193b000-0000-7000-8000-000000000096";

// The directory supplies the organization ID when it creates the backend.
export function apiKeyRevokeFixtures() {
  return [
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
}

/** The key that the armed collision fixture adds to each list response. */
function apiKeyCollisionFixture() {
  return { ...apiKeyRevokeFixtures()[0], apiKeyId: COLLIDING_KEY_ID };
}

/**
 * Adds the colliding key to every API key list response while the test arms
 * `API_KEY_COLLISION_FIXTURE`. The key exists only in the response: a revoke
 * request for another key still reaches the mock's backing store.
 */
export function withApiKeyCollision(base: Transport): Transport {
  return {
    ...base,
    async unary(method, ...args) {
      const response = await base.unary(method, ...args);
      if (
        method.name !== "ListApiKeys" ||
        sessionStorage.getItem(API_KEY_COLLISION_FIXTURE) !== "armed"
      ) {
        return response;
      }
      const { userId: _userId, ...init } = apiKeyCollisionFixture();
      const message = response.message as ListApiKeysResponse;
      message.apiKeys = [...message.apiKeys, create(ApiKeySchema, init)];
      return response;
    },
  };
}

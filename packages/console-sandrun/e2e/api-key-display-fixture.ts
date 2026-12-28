// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS, MOCK_USER } from "../src/mock/mock-api.ts";

/**
 * Session storage key that seeds personal API keys for the display cases: two
 * keys whose names differ only by interior whitespace, and a key that expires
 * a few seconds after the page loads.
 */
export const API_KEY_DISPLAY_FIXTURE = "sandrun-e2e-api-key-display";
export const SPACED_KEY_IDS = [
  "0193b000-0000-7000-8000-0000000000c1",
  "0193b000-0000-7000-8000-0000000000c2",
] as const;
export const SHORT_LIVED_KEY_NAME = "short-lived";
/** Time from the creation of the mock to the expiry of the short-lived key. */
export const SHORT_LIVED_KEY_TTL_MS = 4_000;

export function apiKeyDisplayFixtures() {
  const createdAt = timestampFromMs(Date.now() - 60_000);
  return [
    {
      apiKeyId: SPACED_KEY_IDS[0],
      name: "Two spaces",
      displayPrefix: "sandrun_2sp1",
    },
    {
      apiKeyId: SPACED_KEY_IDS[1],
      name: "Two  spaces",
      displayPrefix: "sandrun_2sp1",
    },
    {
      apiKeyId: "0193b000-0000-7000-8000-0000000000c3",
      name: SHORT_LIVED_KEY_NAME,
      displayPrefix: "sandrun_shrt",
      expiresAt: timestampFromMs(Date.now() + SHORT_LIVED_KEY_TTL_MS),
    },
  ].map((key) => ({
    state: ApiKeyState.ACTIVE,
    organizationId: MOCK_IDS.acme,
    userId: MOCK_USER,
    createdAt,
    ...key,
  }));
}

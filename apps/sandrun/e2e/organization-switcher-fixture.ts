// SPDX-License-Identifier: Apache-2.0
import { MOCK_IDS } from "../src/mock/mock-api.ts";

/**
 * Spellings of the seeded Acme organization ID. The ID has two hexadecimal
 * letters, so the mixed-case spelling differs from both the lowercase and the
 * uppercase one. The mock accepts every spelling, as the production API does.
 */
export const ACME_UUID_SPELLINGS = {
  lowercase: MOCK_IDS.acme,
  mixed: "0193B00c-0000-7000-8000-000000000001",
  uppercase: MOCK_IDS.acme.toUpperCase(),
};

// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";

// Devin calls its agent runtime an "Outpost". The Japanese and Korean catalogs
// keep that product term in Latin script, as the credential kind label already
// does, instead of transliterating it into kana or hangul.
const OUTPOST_KEYS = [
  "integrations.agent.credential.outpostToken",
  "integrations.agent.devinOutpost",
  "integrations.agent.credential.outpostTokenShow",
  "integrations.agent.credential.outpostTokenRequired",
  "integrations.agent.devinOutpostRequired",
] as const;

const CATALOGS: ReadonlyArray<readonly [string, Record<string, string>]> = [
  ["ja", ja],
  ["ko", ko],
];

describe("Outpost terminology in translated catalogs", () => {
  for (const [language, catalog] of CATALOGS) {
    test(`${language} keeps the Outpost product term in Latin script`, () => {
      for (const key of OUTPOST_KEYS) {
        expect(catalog[key]).toContain("Outpost");
      }
      expect(catalog["integrations.agent.credential.outpostToken"]).toBe(
        catalog["enum.credential.outpostToken"],
      );
    });
  }
});

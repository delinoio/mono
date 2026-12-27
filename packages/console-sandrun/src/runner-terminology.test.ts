// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import ptBR from "../i18n/messages/pt-BR.json";

// The Brazilian Portuguese catalog names a runner "executor" in the navigation
// and the runner views. The warnings for organization deletion name the same
// resources, so they use the same word.
const DELETION_WARNINGS = [
  "settings.delete.description",
  "settings.deleteDialog.description",
] as const;

describe("runner terminology in the pt-BR catalog", () => {
  test("organization deletion warnings call runners executors", () => {
    expect(ptBR["runners.title"]).toBe("Executores");
    for (const key of DELETION_WARNINGS) {
      expect(ptBR[key]).toContain("executores");
      expect(ptBR[key]).not.toMatch(/runners?\b/i);
    }
  });
});

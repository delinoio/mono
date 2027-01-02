// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  type ListRunnerProfilesResponse,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { screen } from "@testing-library/react";
import { loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

/**
 * Returns the seeded mock organization, roster and GitHub installation with
 * three Linux runner profiles whose warm counts are 0, 1 and 2.
 */
function warmProfilesTransport(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name === RunnerProfileService.method.listRunnerProfiles.name) {
        const message = response.message as ListRunnerProfilesResponse;
        const base = message.profiles.find(
          (profile) => profile.runnerProfileId === MOCK_IDS.linuxProfile,
        );
        if (base === undefined) throw new Error("missing seeded Linux profile");
        const ids = [
          MOCK_IDS.linuxProfile,
          MOCK_IDS.linuxDevProfile,
          MOCK_IDS.devProfile,
        ];
        message.profiles = [0, 1, 2].map((warmCount, index) => ({
          ...base,
          runnerProfileId: ids[index]!,
          name: `linux-warm-${warmCount}`,
          warmCount,
        }));
      }
      return response;
    },
  };
}

const LOCALES = [
  {
    label: "English",
    requested: ["en-US"],
    warm: ["0 warm", "1 warm", "2 warm"],
  },
  {
    label: "Spanish",
    requested: ["es-ES"],
    warm: ["0 precalentados", "1 precalentado", "2 precalentados"],
  },
  {
    label: "French",
    requested: ["fr-FR"],
    warm: ["0 préchauffé", "1 préchauffé", "2 préchauffés"],
  },
  {
    label: "Brazilian Portuguese",
    requested: ["pt-BR"],
    warm: ["0 pré-aquecido", "1 pré-aquecido", "2 pré-aquecidos"],
  },
] as const;

describe("runner profile warm count language", () => {
  test.each(LOCALES)(
    "selects the singular and plural warm runner label in $label",
    async ({ requested, warm }) => {
      const documentLang = document.documentElement.lang;
      const initial = await loadInitialLanguage([...requested]);
      try {
        renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
          transport: warmProfilesTransport(),
          i18n: { initial, onState: () => {} },
        });

        for (const [index, expected] of warm.entries()) {
          const title = await screen.findByText(
            new RegExp(`linux-warm-${index}(?!\\d)`),
          );
          const summary = title
            .closest("li")!
            .querySelector(".profile-spec-summary")!
            .textContent!.split(" · ");
          expect(summary, `warm summary of profile ${index}`).toContain(
            expected,
          );
        }
      } finally {
        document.documentElement.lang = documentLang;
      }
    },
  );
});

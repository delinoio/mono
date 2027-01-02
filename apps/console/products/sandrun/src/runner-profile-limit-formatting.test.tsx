// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  type,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("runner profile limit formatting", () => {
  test.each(["en", "ko", "ja", "zh-Hans", "es", "fr", "de", "pt-BR"])(
    "formats the runner profile limits in %s",
    async (lang) => {
      const messages = (await import(`../i18n/messages/${lang}.json`))
        .default as Record<string, string>;
      const numberFormat = new Intl.NumberFormat(lang);
      const documentLang = document.documentElement.lang;
      const initial = await loadInitialLanguage([lang]);
      try {
        renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
          transport: createMockTransport(),
          i18n: { initial, onState: () => {} },
        });
        const edit = await screen.findByRole("button", {
          name: messages["profiles.action.edit"]!.replace(
            "{name}",
            "linux-check",
          ),
        });
        await click(edit);
        const dialog = await screen.findByRole("dialog", {
          name: messages["profiles.dialog.editTitle"]!.replace(
            "{name}",
            "linux-check",
          ),
        });
        const form = within(dialog);
        const vcpus = form.getByLabelText<HTMLInputElement>(
          messages["profiles.dialog.vcpus"]!,
        );
        const idleTtl = form.getByLabelText<HTMLInputElement>(
          messages["profiles.dialog.idleTtl"]!,
        );
        const maxTtl = form.getByLabelText<HTMLInputElement>(
          messages["profiles.dialog.maxTtl"]!,
        );
        const queueWait = form.getByLabelText<HTMLInputElement>(
          messages["profiles.dialog.maxQueueWait"]!,
        );
        const submit = form.getByRole("button", {
          name: messages["common.saveChanges"]!,
        });

        const expectLimitError = (key: string, value: number) => {
          const template = messages[key]!;
          expect(template).toContain("{max}");
          expect(
            form.getByText(
              template
                .replace("{max}", numberFormat.format(value))
                .replace(/\s+/g, " "),
            ),
          ).toBeTruthy();
        };

        await type(maxTtl, "200");
        await click(submit);
        expectLimitError("profiles.form.maxTtlTooLong", 168);

        await type(vcpus, "1025");
        await type(idleTtl, "10081");
        await type(maxTtl, "");
        await type(queueWait, "1441");
        await click(submit);
        expectLimitError("profiles.form.idleTtlTooLongWithoutMaxTtl", 10080);
        expectLimitError("profiles.form.maxQueueWaitTooLong", 1440);
        expectLimitError("profiles.form.vcpuRange", 1024);
      } finally {
        document.documentElement.lang = documentLang;
      }
    },
  );
});

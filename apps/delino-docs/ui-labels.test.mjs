// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

// Labels that translated guides quote from Delino Accounts and from the
// OwnSand pages of Delino Console. Readers search the screen for these words.
const quoted = {
  "accounts-billing": {
    ko: ["결제 및 사용량", "이 조직은 사용이 제한되었습니다"],
    ja: ["請求と使用量", "この組織は一部の操作が制限されています"],
    "zh-Hans": ["账单", "开通订阅", "计费与用量", "此组织已受限"],
    fr: ["S’abonner", "Facturation et consommation"],
    de: ["Abonnement abschließen", "Abrechnung & Nutzung"],
  },
  "accounts-billing/account": { ko: ["위험 구역"] },
  "accounts-billing/members": {
    ko: ["멤버 제거"],
    de: ["Verknüpfung der Dienste aufheben"],
  },
  "getting-started/downloads": {
    es: ["Política de versión del agente"],
    de: ["Richtlinie für die Agent-Version"],
  },
};

for (const [path, languages] of Object.entries(quoted)) {
  for (const [lang, labels] of Object.entries(languages)) {
    test(`${lang} ${path} quotes the labels that the apps show`, async () => {
      const page = await readFile(
        new URL(`./docs/${lang}/guide/${path}.md`, import.meta.url),
        "utf8",
      );
      for (const label of labels) {
        assert.ok(page.includes(`**${label}**`), `Missing **${label}**`);
      }
    });
  }
}

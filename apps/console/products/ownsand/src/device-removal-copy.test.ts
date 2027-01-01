// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";

const DESCRIPTION_KEY = "device.remove.description";
const DIALOG_KEY = "device.remove.dialogDescription";

// The control plane keeps the removal tombstone for 1 year. An agent that is
// offline at removal receives the cleanup notice only if it reconnects before
// the tombstone expires; afterwards an operator must reset it locally.
// Removal also immediately deletes unexported snapshots with no remaining copy
// and the templates that reference them, even while the device is offline.
const CASES: {
  locale: string;
  catalog: Record<string, string>;
  // Fragments for the credentials and sandboxes statements and the deadline.
  fragments: string[];
  // Fragments for the immediate snapshot and template loss, offline or not.
  lossFragments: string[];
}[] = [
  {
    locale: "en",
    catalog: en,
    fragments: ["credentials", "sandboxes", "1 year"],
    lossFragments: ["snapshots", "templates", "immediately", "offline"],
  },
  {
    locale: "ko",
    catalog: ko,
    fragments: ["자격 증명", "샌드박스", "1년"],
    lossFragments: ["스냅샷", "템플릿", "즉시", "오프라인"],
  },
  {
    locale: "ja",
    catalog: ja,
    fragments: ["認証情報", "サンドボックス", "1年"],
    lossFragments: ["スナップショット", "テンプレート", "直ちに", "オフライン"],
  },
  {
    locale: "zh-Hans",
    catalog: zhHans,
    fragments: ["凭据", "沙箱", "1 年"],
    lossFragments: ["快照", "模板", "立即", "离线"],
  },
  {
    locale: "es",
    catalog: es,
    fragments: ["credenciales", "sandboxes", "1 año"],
    lossFragments: ["instantáneas", "plantillas", "inmediato", "sin conexión"],
  },
  {
    locale: "fr",
    catalog: fr,
    fragments: ["identifiants", "bacs à sable", "l’année"],
    lossFragments: ["instantanés", "modèles", "immédiatement", "hors ligne"],
  },
  {
    locale: "de",
    catalog: de,
    fragments: ["Zugangsdaten", "Sandboxes", "1 Jahr"],
    lossFragments: ["Snapshots", "Vorlagen", "sofort", "offline"],
  },
  {
    locale: "pt-BR",
    catalog: ptBR,
    fragments: ["credenciais", "sandboxes", "1 ano"],
    lossFragments: ["snapshots", "modelos", "imediatamente", "offline"],
  },
];

describe("device removal description", () => {
  for (const { locale, catalog, fragments, lossFragments } of CASES) {
    test(`${locale} names the deadline, the local reset and the immediate snapshot loss`, () => {
      const description = catalog[DESCRIPTION_KEY];
      expect(description).toContain("ownsand-agent reset --yes");
      for (const fragment of [...fragments, ...lossFragments]) {
        expect(description).toContain(fragment);
      }
    });
  }
});

describe("device removal confirmation", () => {
  for (const { locale, catalog, lossFragments } of CASES) {
    test(`${locale} warns about the immediate snapshot and template loss`, () => {
      const description = catalog[DIALOG_KEY];
      for (const fragment of lossFragments) {
        expect(description).toContain(fragment);
      }
    });
  }
});

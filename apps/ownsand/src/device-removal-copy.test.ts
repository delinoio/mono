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

const KEY = "device.remove.description";

// The control plane keeps the removal tombstone for 1 year. An agent that is
// offline at removal receives the cleanup notice only if it reconnects before
// the tombstone expires; afterwards an operator must reset it locally.
const CASES: {
  locale: string;
  catalog: Record<string, string>;
  // Fragments for the credentials and sandboxes statements and the deadline.
  fragments: string[];
}[] = [
  {
    locale: "en",
    catalog: en,
    fragments: ["credentials", "sandboxes", "1 year"],
  },
  { locale: "ko", catalog: ko, fragments: ["자격 증명", "샌드박스", "1년"] },
  {
    locale: "ja",
    catalog: ja,
    fragments: ["認証情報", "サンドボックス", "1年"],
  },
  { locale: "zh-Hans", catalog: zhHans, fragments: ["凭据", "沙箱", "1 年"] },
  {
    locale: "es",
    catalog: es,
    fragments: ["credenciales", "sandboxes", "1 año"],
  },
  {
    locale: "fr",
    catalog: fr,
    fragments: ["identifiants", "sandboxes", "l’année"],
  },
  {
    locale: "de",
    catalog: de,
    fragments: ["Zugangsdaten", "Sandboxes", "1 Jahr"],
  },
  {
    locale: "pt-BR",
    catalog: ptBR,
    fragments: ["credenciais", "sandboxes", "1 ano"],
  },
];

describe("device removal description", () => {
  for (const { locale, catalog, fragments } of CASES) {
    test(`${locale} names the deadline and the local reset`, () => {
      const description = catalog[KEY];
      expect(description).toContain("ownsand-agent reset --yes");
      for (const fragment of fragments) {
        expect(description).toContain(fragment);
      }
    });
  }

  test("en states each part of the removal outcome", () => {
    const description = en[KEY];
    expect(description).toContain("Revokes the device credentials");
    expect(description).toContain("ends its sandboxes");
    expect(description).toContain("offline agent");
    expect(description).toContain("reconnects within 1 year");
    expect(description).toContain("operator must run");
  });
});

// SPDX-License-Identifier: Apache-2.0
import {
  ConsoleLanguage,
  loadMessages as loadConsoleMessages,
  type MessageKey as ConsoleMessageKey,
  registry,
  source as consoleSource,
} from "@apps/delino-gateway/embed";
import type { FormatValues } from "delino-i18n";
import { createI18n, type I18n, type InitialLanguage } from "delino-i18n/react";
import type { ReactNode } from "react";
import ownSource from "../i18n/messages/en.json";

// The embedded pages and this app show one language, so one state holds both
// catalogs. The keys of this app start with `cloud.`. It also uses texts of
// the console catalog. See docs/repository-localization-contract.md#react-apps.
const source = { ...consoleSource, ...ownSource };

const i18n = createI18n({
  registry,
  source,
  storageKey: "delino.language",
  load: async (lang) => {
    const [console, own] = await Promise.all([
      loadConsoleMessages(lang),
      import(
        /* webpackChunkName: "[request]", webpackExclude: /en\.json$/ */ `../i18n/messages/${lang}.json`
      ),
    ]);
    return { ...console, ...own.default };
  },
});

export const { loadInitialLanguage, useI18n } = i18n;

/** A key of the catalogs of this app and of the console. */
export type MessageKey = Extract<keyof typeof source, string>;

export type Translate = (key: MessageKey, values?: FormatValues) => string;

function Bridge({ children }: { children: ReactNode }) {
  // The state accepts every console key and more, which TypeScript cannot
  // conclude from the conditional type of the plural groups.
  const console = useI18n() as I18n<ConsoleMessageKey>;
  return <ConsoleLanguage i18n={console}>{children}</ConsoleLanguage>;
}

/** The language state of this app and of the embedded console. */
export function LanguageProvider({
  initial,
  children,
}: {
  initial: InitialLanguage;
  children: ReactNode;
}) {
  return (
    <i18n.I18nProvider initial={initial}>
      <Bridge>{children}</Bridge>
    </i18n.I18nProvider>
  );
}

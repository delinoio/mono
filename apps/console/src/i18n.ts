// SPDX-License-Identifier: Apache-2.0
import { createI18n } from "delino-i18n/react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";

export type MessageKey = keyof typeof source;
export const {
  useI18n,
  useLatestTranslate,
  I18nProvider,
  loadInitialLanguage,
} = createI18n({
  registry,
  source,
  storageKey: "delino.language",
  load: async (lang) => (await import(`../i18n/messages/${lang}.json`)).default,
});

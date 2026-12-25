// SPDX-License-Identifier: Apache-2.0
import { type FormatValues, Translator } from "delino-i18n";
import { createI18n } from "delino-i18n/react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";

// See docs/repository-localization-contract.md#react-apps.
export const { I18nProvider, useI18n, loadInitialLanguage } = createI18n({
  registry,
  source,
  storageKey: "delino.language",
  // Each target catalog is a separate chunk that loads only when selected.
  load: async (lang) => (await import(`../i18n/messages/${lang}.json`)).default,
});

/** A key of the source catalog. */
export type MessageKey = Extract<keyof typeof source, string>;

/** The `t` function of `useI18n`, for helpers outside a component. */
export type Translate = (key: MessageKey, values?: FormatValues) => string;

const sourceTranslator = new Translator<MessageKey>(
  registry.sourceLang,
  source,
  source,
);

/** Translates to the source language, for unit tests of the helpers. */
export const translateToSource: Translate = (key, values) =>
  sourceTranslator.t(key, values);

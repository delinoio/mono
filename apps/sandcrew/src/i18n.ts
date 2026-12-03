// SPDX-License-Identifier: Apache-2.0
import { type FormatValues, Translator } from "delino-i18n";
import { createI18n } from "delino-i18n/react";
import { useCallback, useRef } from "react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";
import { persistPushLanguage } from "./push-language.ts";

// See docs/repository-localization-contract.md#react-apps.
export const { I18nProvider, useI18n, loadInitialLanguage } = createI18n({
  registry,
  source,
  storageKey: "delino.language",
  persistEffectiveLanguage: persistPushLanguage,
  // Each target catalog is a separate chunk that loads only when selected.
  load: async (lang) => (await import(`../i18n/messages/${lang}.json`)).default,
});

/** A key of the source catalog. */
export type MessageKey = Extract<keyof typeof source, string>;

/**
 * Returns the text of a catalog key in the selected language. Modules that
 * produce text outside React (validation, formatting) take this function
 * from `useI18n()` of their caller.
 */
export type Translate = (key: MessageKey, values?: FormatValues) => string;

/**
 * Returns a stable `Translate` function that always uses the language
 * selected when it is called, not the language of the render that created
 * it. Use it for text that an async action shows after it awaits a request,
 * for example a success toast, because the language menu stays enabled
 * while the request is pending.
 */
export function useLatestTranslate(): Translate {
  const { t } = useI18n();
  const latest = useRef(t);
  // Updated on every render, so a call after an await sees the current
  // language.
  latest.current = t;
  return useCallback((key, values) => latest.current(key, values), []);
}

/** The translation state that text-producing helpers need. */
export interface Localizer {
  /** The selected language, for `Intl` formatting. */
  readonly lang: string;
  readonly t: Translate;
}

const sourceTranslator = new Translator<MessageKey>(
  registry.sourceLang,
  source,
  source,
);

/**
 * The source language translator, for unit tests of helpers that take a
 * `Translate` function. Components use `useI18n()` instead.
 */
export const sourceLocalizer: Localizer = {
  lang: registry.sourceLang,
  t: (key, values) => sourceTranslator.t(key, values),
};

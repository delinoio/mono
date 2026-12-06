// SPDX-License-Identifier: Apache-2.0
import { type FormatValues, Translator } from "delino-i18n";
import { createI18n } from "delino-i18n/react";
import {
  type ComponentProps,
  type MutableRefObject,
  type ReactNode,
  createContext,
  createElement,
  useCallback,
  useContext,
  useRef,
} from "react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";
import { persistPushLanguage } from "./push-language.ts";

// See docs/repository-localization-contract.md#react-apps.
const i18n = createI18n({
  registry,
  source,
  storageKey: "delino.language",
  persistEffectiveLanguage: persistPushLanguage,
  // Each target catalog is a separate chunk that loads only when selected.
  load: async (lang) => (await import(`../i18n/messages/${lang}.json`)).default,
});

export const { useI18n, loadInitialLanguage } = i18n;

/** A key of the source catalog. */
export type MessageKey = Extract<keyof typeof source, string>;

/**
 * Returns the text of a catalog key in the selected language. Modules that
 * produce text outside React (validation, formatting) take this function
 * from `useI18n()` of their caller.
 */
export type Translate = (key: MessageKey, values?: FormatValues) => string;

/**
 * Holds the translator of the latest render of the provider. The provider
 * outlives every route, so the holder keeps following the selected language
 * after the page that started an action has unmounted.
 */
const LatestTranslateContext =
  createContext<MutableRefObject<Translate> | null>(null);

function LatestTranslateOwner({ children }: { children: ReactNode }) {
  const { t } = i18n.useI18n();
  const latest = useRef<Translate>(t);
  // Updated on every render, so a call after an await sees the current
  // language.
  latest.current = t;
  return createElement(
    LatestTranslateContext.Provider,
    { value: latest },
    children,
  );
}

/**
 * Provides the selected language to the console, and the latest translator
 * that `useLatestTranslate` reads.
 */
export function I18nProvider(props: ComponentProps<typeof i18n.I18nProvider>) {
  return createElement(
    i18n.I18nProvider,
    props,
    createElement(LatestTranslateOwner, null, props.children),
  );
}

/**
 * Returns a stable `Translate` function that always uses the language
 * selected when it is called, not the language of the render that created
 * it. Use it for text that an async action shows after it awaits a request,
 * for example a success toast, because the language menu stays enabled
 * while the request is pending. The translator comes from `I18nProvider`,
 * not from the calling component, so it also follows a language change
 * after the caller unmounted, for example when the user navigated to another
 * page while the request was pending.
 */
export function useLatestTranslate(): Translate {
  const owner = useContext(LatestTranslateContext);
  const { t } = i18n.useI18n();
  // Without a provider (a component rendered alone, as many tests do), the
  // caller's own render is the only source of the language, so keep the
  // translator of its latest render.
  const own = useRef<Translate>(t);
  own.current = t;
  const latest = owner ?? own;
  return useCallback((key, values) => latest.current(key, values), [latest]);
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

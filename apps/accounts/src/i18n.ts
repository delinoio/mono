// SPDX-License-Identifier: Apache-2.0
import { createI18n } from "delino-i18n/react";
import {
  createContext,
  createElement,
  type ReactNode,
  type RefObject,
  useContext,
  useLayoutEffect,
  useRef,
} from "react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";

// See docs/repository-localization-contract.md#react-apps.
const {
  I18nProvider: RootI18nProvider,
  useI18n,
  loadInitialLanguage,
} = createI18n({
  registry,
  source,
  storageKey: "delino.language",
  // Each target catalog is a separate chunk that loads only when selected.
  load: async (lang) => (await import(`../i18n/messages/${lang}.json`)).default,
});

export { loadInitialLanguage, useI18n };

type AppI18n = ReturnType<typeof useI18n>;

/**
 * The latest committed catalog of the provider. It outlives every page, so a
 * deferred action whose page unmounted still reads the current language.
 */
const CurrentI18nContext = createContext<RefObject<AppI18n> | null>(null);

function CurrentI18nScope({ children }: { children?: ReactNode }) {
  const i18n = useI18n();
  const current = useRef(i18n);
  useLayoutEffect(() => {
    current.current = i18n;
  }, [i18n]);
  return createElement(CurrentI18nContext, { value: current }, children);
}

/** The language provider of the app, with the latest catalog it commits. */
export function I18nProvider({
  initial,
  children,
}: {
  initial: Parameters<typeof RootI18nProvider>[0]["initial"];
  children?: ReactNode;
}) {
  return createElement(
    RootI18nProvider,
    { initial },
    createElement(CurrentI18nScope, null, children),
  );
}

/**
 * Reads the latest committed catalog from an action that is still pending.
 * The reference follows the provider, not the calling component, so it keeps
 * following language switches after the component unmounts, for example when
 * the user leaves the page while the action is pending.
 */
export function useCurrentI18n(i18n: AppI18n) {
  const provided = useContext(CurrentI18nContext);
  // Outside `I18nProvider`, for example in a unit test that renders one
  // component, only the source language applies and the component's own
  // reference is enough.
  const own = useRef(i18n);
  useLayoutEffect(() => {
    own.current = i18n;
  }, [i18n]);
  return provided ?? own;
}

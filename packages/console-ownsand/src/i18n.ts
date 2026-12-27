// SPDX-License-Identifier: Apache-2.0
import { createI18n } from "delino-i18n/react";
import {
  createContext,
  createElement,
  type ReactNode,
  type RefObject,
  useCallback,
  useContext,
  useLayoutEffect,
  useRef,
} from "react";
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

type Translate = ReturnType<typeof useI18n>["t"];

const LatestTranslateContext = createContext<RefObject<Translate> | undefined>(
  undefined,
);

/**
 * Holds the translator of the active catalog for `useLatestTranslate`. It
 * stays mounted when the user leaves a page, so a request that completes
 * after that page unmounted still reports in the active language.
 */
export function LatestTranslateProvider({ children }: { children: ReactNode }) {
  const { t } = useI18n();
  const latest = useRef(t);
  // Layout effects run in the commit that installs the new catalog, before any
  // event or promise continuation can observe the new language.
  useLayoutEffect(() => {
    latest.current = t;
  }, [t]);
  return createElement(
    LatestTranslateContext.Provider,
    { value: latest },
    children,
  );
}

/**
 * Returns a stable translator that always resolves with the catalog that is
 * active when it is called. A handler that awaits a request reads the
 * `t` of its render, which is the previous language when the user switches
 * language while the request runs. A handler that emits feedback after an
 * `await` calls this translator instead, so the feedback uses the active
 * language. It needs a `LatestTranslateProvider` above it.
 */
export function useLatestTranslate(): Translate {
  const latest = useContext(LatestTranslateContext);
  if (latest === undefined) {
    throw new Error("Missing LatestTranslateProvider.");
  }
  return useCallback<Translate>(
    ((...args: Parameters<Translate>) =>
      (latest.current as (...a: Parameters<Translate>) => string)(
        ...args,
      )) as Translate,
    [latest],
  );
}

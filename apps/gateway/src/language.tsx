// SPDX-License-Identifier: Apache-2.0
import { createI18n, type InitialLanguage } from "delino-i18n/react";
import { type ReactNode, useRef, useState } from "react";
import {
  ConsoleLanguage,
  loadMessages,
  registry,
  source,
  t,
  useLanguage,
} from "./i18n";

// See docs/repository-localization-contract.md#react-apps.
const i18n = createI18n({
  registry,
  source,
  storageKey: "delino.language",
  load: loadMessages,
});

export const { loadInitialLanguage } = i18n;

function Bridge({ children }: { children: ReactNode }) {
  return <ConsoleLanguage i18n={i18n.useI18n()}>{children}</ConsoleLanguage>;
}

/** The language state of the self-hosted console. */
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

/**
 * Lists each language by its native name. A selection applies at once and is
 * kept in the browser. When a catalog cannot load, the current language stays.
 */
export function LanguageSelect() {
  const state = useLanguage();
  const [failed, setFailed] = useState<string>();
  // The late result of an earlier selection must not change the message.
  const latest = useRef(0);
  if (!state) return null;
  const { lang, locales, pendingLanguage, setLanguage } = state;

  async function select(next: string) {
    const selection = ++latest.current;
    setFailed(undefined);
    try {
      await setLanguage(next);
    } catch (error) {
      console.error("language_selection_failed", { lang: next, error });
      if (selection === latest.current) setFailed(next);
    }
  }

  const failedLabel = locales.find((item) => item.lang === failed)?.label;
  return (
    <div className="language-select">
      <select
        aria-label={t("common.language")}
        value={pendingLanguage ?? lang}
        onChange={(event) => void select(event.target.value)}
      >
        {locales.map((item) => (
          <option key={item.lang} value={item.lang} lang={item.lang}>
            {item.label}
          </option>
        ))}
      </select>
      {failedLabel && (
        <p className="notice language-error" role="alert">
          {t("common.languageLoadFailed", { language: failedLabel })}
        </p>
      )}
    </div>
  );
}

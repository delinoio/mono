// SPDX-License-Identifier: Apache-2.0
import { LanguageSelect as DelinoLanguageSelect } from "delino-ui/language-select";
import {
  createContext,
  type ReactNode,
  useContext,
  useRef,
  useState,
} from "react";
import { useI18n } from "../i18n.ts";

const LanguageSelectionContext = createContext<{
  failedLanguage: string | null;
  selectLanguage: (lang: string) => void;
} | null>(null);

/** Keeps the top bar's language selection state across route changes. */
export function LanguageSelectionProvider({
  children,
}: {
  children: ReactNode;
}) {
  const { setLanguage } = useI18n();
  const [failedLanguage, setFailedLanguage] = useState<string | null>(null);
  // Only the latest menu selection can show a failure.
  const latestSelection = useRef(0);

  function selectLanguage(next: string) {
    const selection = ++latestSelection.current;
    setFailedLanguage(null);
    setLanguage(next).catch((error: unknown) => {
      console.error("language_selection_failed", { lang: next, error });
      if (selection === latestSelection.current) setFailedLanguage(next);
    });
  }

  return (
    <LanguageSelectionContext value={{ failedLanguage, selectLanguage }}>
      {children}
    </LanguageSelectionContext>
  );
}

/** Lists languages by native label and reports catalog failures. */
export function LanguageSelect() {
  const { lang, locales, pendingLanguage, t } = useI18n();
  const selection = useContext(LanguageSelectionContext);
  if (!selection) {
    throw new Error("LanguageSelect requires LanguageSelectionProvider");
  }
  const { failedLanguage, selectLanguage } = selection;
  const failedLabel =
    locales.find((locale) => locale.lang === failedLanguage)?.label ??
    failedLanguage;
  return (
    <DelinoLanguageSelect
      className="topbar-language"
      label={t("common.language")}
      locales={locales}
      value={pendingLanguage ?? lang}
      error={
        failedLabel === null
          ? undefined
          : t("common.languageLoadFailed", { language: failedLabel })
      }
      errorClassName="topbar-language-error"
      onValueChange={selectLanguage}
    />
  );
}

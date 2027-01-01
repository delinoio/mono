// SPDX-License-Identifier: Apache-2.0
import { LanguageSelect as DelinoLanguageSelect } from "delino-ui/language-select";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useRef,
  useState,
} from "react";
import { useI18n } from "../i18n.ts";

const LanguageSelectionContext = createContext<{
  failedLanguage: string | null;
  selectLanguage: (lang: string) => void;
  applySavedLanguage: (lang: string) => void;
} | null>(null);

/** Keeps the top bar's language selection state across route changes. */
export function LanguageSelectionProvider({
  children,
}: {
  children: ReactNode;
}) {
  const { setLanguage } = useI18n();
  const [failedLanguage, setFailedLanguage] = useState<string | null>(null);
  // Only the latest language change can show or clear the notice.
  const latestSelection = useRef(0);

  const runLanguage = useCallback(
    (lang: string, clearOnStart: boolean) => {
      const selection = ++latestSelection.current;
      if (clearOnStart) setFailedLanguage(null);
      void setLanguage(lang).then(
        () => {
          if (selection === latestSelection.current) setFailedLanguage(null);
        },
        (error: unknown) => {
          console.error("language_selection_failed", { lang, error });
          if (selection === latestSelection.current) setFailedLanguage(lang);
        },
      );
    },
    [setLanguage],
  );

  const selectLanguage = useCallback(
    (next: string) => runLanguage(next, true),
    [runLanguage],
  );

  const applySavedLanguage = useCallback(
    (lang: string) => runLanguage(lang, false),
    [runLanguage],
  );

  return (
    <LanguageSelectionContext
      value={{ failedLanguage, selectLanguage, applySavedLanguage }}
    >
      {children}
    </LanguageSelectionContext>
  );
}

/** Reports the result of a language change from outside the language menu. */
export function useLanguageSelection() {
  const selection = useContext(LanguageSelectionContext);
  if (!selection) {
    throw new Error("useLanguageSelection requires LanguageSelectionProvider");
  }
  return selection;
}

/** Lists languages by native label and reports catalog failures. */
export function LanguageSelect() {
  const { lang, locales, pendingLanguage, t } = useI18n();
  const { failedLanguage, selectLanguage } = useLanguageSelection();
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

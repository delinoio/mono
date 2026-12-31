// SPDX-License-Identifier: Apache-2.0
import { LanguageSelect as DelinoLanguageSelect } from "delino-ui/language-select";
import { useRef, useState } from "react";
import { useI18n } from "../i18n.ts";

/**
 * The language menu of the top bar. It lists every registered language by
 * its native label, and a selection applies at once and is kept in the
 * browser (docs/repository-localization-contract.md#react-apps). When the
 * catalog of a selected language cannot load, the working language stays and
 * the menu says so, in the working language, until the next selection.
 */
export function LanguageSelect() {
  const { lang, locales, pendingLanguage, setLanguage, t } = useI18n();
  // The language whose catalog failed to load, or `null` when the latest
  // selection did not fail.
  const [failedLanguage, setFailedLanguage] = useState<string | null>(null);
  // Identifies the latest selection, so that the late result of an earlier
  // selection neither shows nor clears a message.
  const latestSelection = useRef(0);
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
      onValueChange={(next) => {
        const selection = ++latestSelection.current;
        setFailedLanguage(null);
        setLanguage(next).catch((error: unknown) => {
          console.error("language_selection_failed", { lang: next, error });
          if (selection === latestSelection.current) setFailedLanguage(next);
        });
      }}
    />
  );
}

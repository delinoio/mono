// SPDX-License-Identifier: Apache-2.0
import { Select, SelectOption } from "delino-ui/select";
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
    <div className="topbar-language">
      <Select
        // The trigger shows the selected language, so the field label is
        // only the accessible name.
        label={<span className="visually-hidden">{t("common.language")}</span>}
        value={pendingLanguage ?? lang}
        onValueChange={(next) => {
          if (next === null) return;
          const selection = ++latestSelection.current;
          setFailedLanguage(null);
          setLanguage(next).catch((error: unknown) => {
            console.error("language_selection_failed", { lang: next, error });
            if (selection === latestSelection.current) setFailedLanguage(next);
          });
        }}
      >
        {locales.map((locale) => (
          <SelectOption
            key={locale.lang}
            value={locale.lang}
            lang={locale.lang}
          >
            {locale.label}
          </SelectOption>
        ))}
      </Select>
      {failedLabel === null ? null : (
        <p role="alert" className="topbar-language-error">
          {t("common.languageLoadFailed", { language: failedLabel })}
        </p>
      )}
    </div>
  );
}

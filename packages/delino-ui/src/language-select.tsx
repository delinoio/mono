// SPDX-License-Identifier: Apache-2.0
import { type ReactNode, useRef } from "react";
import { Select, SelectOption } from "./select.tsx";

export interface LanguageOption {
  /** BCP 47 language tag (for example `"en"`, `"ko"`). */
  lang: string;
  /** Native display label of the language (for example `"English"`, `"한국어"`). */
  label: string;
}

export interface LanguageSelectProps {
  /** Registered languages in menu order. */
  locales: readonly LanguageOption[];
  /** Currently active or pending language tag. */
  value: string;
  /** Accessible name (and visible label when `showLabel` is `true`). */
  label: string;
  /** Shows the field label visually instead of hiding it for compact top bars. */
  showLabel?: boolean;
  /** Disables selection while a catalog switch is in flight. */
  disabled?: boolean;
  /** Optional inline alert shown when loading a language catalog fails. */
  error?: ReactNode;
  /** Optional class name added to the inline error paragraph. */
  errorClassName?: string;
  /** Called with the selected language tag on every explicit selection, including the current language. */
  onValueChange: (lang: string) => void | Promise<void>;
  className?: string;
}

/**
 * Shared language picker built on `delino-ui/select`. Renders each registered
 * language option with its own `lang` attribute so assistive technology
 * pronounces native language labels accurately.
 */
export function LanguageSelect({
  locales,
  value,
  label,
  showLabel = false,
  disabled = false,
  error,
  errorClassName,
  onValueChange,
  className,
}: LanguageSelectProps) {
  const containerClass = [
    "dui-language-select",
    showLabel ? "dui-language-select-labeled" : undefined,
    className,
  ]
    .filter(Boolean)
    .join(" ");
  // UI SDK reports only value changes. Track whether closing the list followed
  // a selection that changed the value, so choosing the current language again
  // still reports the selection.
  const valueChanged = useRef(false);

  return (
    <div className={containerClass}>
      <Select
        label={showLabel ? label : <span className="dui-sr-only">{label}</span>}
        value={value}
        disabled={disabled}
        onValueChange={(next) => {
          if (next === null) return;
          valueChanged.current = true;
          void onValueChange(next);
        }}
        onOpenChange={(open, details) => {
          if (open) {
            valueChanged.current = false;
            return;
          }
          const unchanged = !valueChanged.current;
          valueChanged.current = false;
          if (unchanged && details.reason === "item-press") {
            void onValueChange(value);
          }
        }}
      >
        {locales.map((locale) => (
          <SelectOption
            key={locale.lang}
            value={locale.lang}
            label={locale.label}
            lang={locale.lang}
          >
            {locale.label}
          </SelectOption>
        ))}
      </Select>
      {error !== undefined && error !== null && error !== false ? (
        <p
          role="alert"
          className={
            errorClassName
              ? `dui-language-select-error ${errorClassName}`
              : "dui-language-select-error"
          }
        >
          {error}
        </p>
      ) : null}
    </div>
  );
}

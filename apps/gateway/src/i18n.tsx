// SPDX-License-Identifier: Apache-2.0
import {
  type FormatValues,
  type Messages,
  type PluralBase,
  splitPlaceholders,
  Translator,
} from "delino-i18n";
import type { I18n } from "delino-i18n/react";
import { createContext, Fragment, type ReactNode, useContext } from "react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";

export { registry, source };

/** A key of the source catalog. */
export type MessageKey = Extract<keyof typeof source, string>;

/** Loads a target catalog. Each one is a separate chunk. */
export async function loadMessages(lang: string): Promise<Messages> {
  const catalog = await import(
    /* webpackChunkName: "[request]", webpackExclude: /en\.json$/ */ `../i18n/messages/${lang}.json`
  );
  return catalog.default;
}

// One document shows one console, so every text comes from one translator.
// Helpers outside React and actions that finish after a request read it when
// they need it, so they always use the selected language.
type Texts = Pick<I18n<MessageKey>, "lang" | "t" | "plural" | "rich">;

const english = new Translator<MessageKey>(registry.sourceLang, source, source);
let texts: Texts = {
  lang: registry.sourceLang,
  t: (key, values) => english.t(key, values),
  plural: (base, count, values) => english.plural(base, count, values),
  rich: (key, values) =>
    splitPlaceholders(english.text(key)).map((part, index) => (
      <Fragment key={index}>{index % 2 ? values[part] : part}</Fragment>
    )),
};

const LanguageContext = createContext<I18n<MessageKey> | undefined>(undefined);

/**
 * Gives the console the language state of its document. A service that embeds
 * the console passes the state of its own provider, whose catalogs include the
 * console catalogs. Without this provider, the console is in English.
 */
export function ConsoleLanguage({
  i18n,
  children,
}: {
  i18n: I18n<MessageKey>;
  children: ReactNode;
}) {
  // Set before the components below render.
  texts = i18n;
  return <LanguageContext value={i18n}>{children}</LanguageContext>;
}

/**
 * Returns the language state, or undefined without a provider. Each component
 * that a host or the entry point renders calls it, so that a selection renders
 * the texts below it again.
 */
export function useLanguage(): I18n<MessageKey> | undefined {
  return useContext(LanguageContext);
}

/** The selected language, for `Intl` formats. */
export function language(): string {
  return texts.lang;
}

/** Returns the text of `key` with its placeholders replaced. */
export function t(key: MessageKey, values?: FormatValues): string {
  return texts.t(key, values);
}

/** Returns the text of the plural group `base` for `count`. */
export function plural(
  base: PluralBase<MessageKey>,
  count: number | bigint,
  values?: FormatValues,
): string {
  if (typeof count === "bigint")
    return texts.plural(base, Number(count), {
      ...values,
      count: new Intl.NumberFormat(language()).format(count),
    });
  return texts.plural(base, count, values);
}

/** Returns the text of `key` with placeholders replaced by React nodes. */
export function rich(
  key: MessageKey,
  values: Readonly<Record<string, ReactNode>>,
): ReactNode {
  return texts.rich(key, values);
}

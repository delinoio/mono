// SPDX-License-Identifier: Apache-2.0

/** One registered language: a BCP 47 tag and its native-language label. */
export interface Locale {
  readonly lang: string;
  readonly label: string;
}

/** The contents of an app's `i18n/locales.json`. */
export interface LocaleRegistry {
  readonly sourceLang: string;
  readonly locales: readonly Locale[];
}

/** A flat text catalog: `i18n/messages/<lang>.json`. */
export type Messages = Readonly<Record<string, string>>;

/** Values for `{name}` placeholders in a catalog text. */
export type FormatValues = Readonly<Record<string, string | number>>;

/** Plural categories that `Intl.PluralRules` can select. */
export enum PluralCategory {
  Zero = "zero",
  One = "one",
  Two = "two",
  Few = "few",
  Many = "many",
  Other = "other",
}

/**
 * The base keys of plural message groups. A group is the keys
 * `<base>.one`, `<base>.other` and other plural categories. Every group must
 * have a `<base>.other` key, which is the fallback. When `K` is the wide
 * `string` type, as for a `Translator` constructed without explicit keys, every
 * base is accepted.
 */
export type PluralBase<K extends string> = string extends K
  ? string
  : K extends `${infer B}.other`
    ? B
    : never;

const placeholder = /\{([A-Za-z_][\w.]*)\}/gu;
const sourcePluralRules = new Intl.PluralRules("en");

/**
 * Returns true when `object` has `key` as an own property. It works on
 * null-prototype objects and ignores inherited keys.
 *
 * Workaround: this replaces `Object.hasOwn`, which iOS WebKit added in 15.4,
 * while Tauri iOS apps target iOS 15.0. A missing built-in made the first
 * render of DeliDev throw on iOS 15.0 to 15.3. The scope is every own-key
 * check of the catalogs and placeholder values in this package. Remove it,
 * and use `Object.hasOwn` again, when no supported app targets an iOS
 * version older than 15.4.
 */
export function hasOwnKey(object: object, key: PropertyKey): boolean {
  return Object.prototype.hasOwnProperty.call(object, key);
}

/**
 * Replaces each `{name}` placeholder with its value. A placeholder without a
 * value stays unchanged, so a missing value is visible instead of silently
 * removed.
 */
export function interpolate(template: string, values?: FormatValues): string {
  if (!values) return template;
  return template.replace(placeholder, (match, name: string) =>
    hasOwnKey(values, name) ? String(values[name]) : match,
  );
}

/**
 * Splits a template into text and placeholder names. Even indexes are text;
 * odd indexes are placeholder names.
 */
export function splitPlaceholders(template: string): string[] {
  return template.split(/\{([A-Za-z_][\w.]*)\}/u);
}

function parse(tag: string): Intl.Locale | undefined {
  try {
    return new Intl.Locale(tag).maximize();
  } catch {
    return undefined;
  }
}

/**
 * Selects the registered language that best matches the requested languages,
 * in order of preference. An exact tag match wins. Otherwise a language with
 * the same base language and script matches, so `pt-PT` selects `pt-BR` and
 * `zh-CN` selects `zh-Hans`, but `zh-TW` (Traditional script) does not select
 * `zh-Hans`. When nothing matches, the source language is selected.
 */
export function matchLanguage(
  registry: LocaleRegistry,
  requested: readonly (string | null | undefined)[],
): string {
  for (const tag of requested) {
    if (!tag) continue;
    const exact = registry.locales.find(
      ({ lang }) => lang.toLowerCase() === tag.toLowerCase(),
    );
    if (exact) return exact.lang;
    const wanted = parse(tag);
    if (!wanted) continue;
    const close = registry.locales.find(({ lang }) => {
      const candidate = parse(lang);
      return (
        candidate?.language === wanted.language &&
        candidate.script === wanted.script
      );
    });
    if (close) return close.lang;
  }
  return registry.sourceLang;
}

/** Returns true when `lang` is a registered language. */
export function isRegistered(registry: LocaleRegistry, lang: string): boolean {
  return registry.locales.some((locale) => locale.lang === lang);
}

function ownText(catalog: Messages, key: string): string | undefined {
  if (!hasOwnKey(catalog, key)) return undefined;
  const value = catalog[key];
  return typeof value === "string" ? value : undefined;
}

/**
 * Looks up and formats catalog texts for one language. A key missing from the
 * target catalog falls back to the source catalog. The offline check
 * (`delino-i18n check`) rejects incomplete catalogs before a build, so the
 * fallback only covers a catalog that is still loading or stale.
 */
export class Translator<K extends string = string> {
  readonly #rules: Intl.PluralRules;

  constructor(
    readonly lang: string,
    readonly messages: Messages,
    readonly source: Messages,
  ) {
    this.#rules = new Intl.PluralRules(lang);
  }

  /** Returns the raw catalog text of `key`. */
  text(key: K): string {
    return (
      ownText(this.messages, key) ??
      ownText(this.source, key) ??
      this.#missingText(key)
    );
  }

  /** Returns the text of `key` with its placeholders replaced. */
  t(key: K, values?: FormatValues): string {
    return interpolate(this.text(key), values);
  }

  /**
   * Returns the text of the plural group `base` for `count`. The `{count}`
   * placeholder receives the count formatted for the language.
   */
  plural(base: PluralBase<K>, count: number, values?: FormatValues): string {
    const fallback = `${base}.${PluralCategory.Other}`;
    const template =
      ownText(this.messages, `${base}.${this.#rules.select(count)}`) ??
      ownText(this.messages, fallback) ??
      ownText(this.source, `${base}.${sourcePluralRules.select(count)}`) ??
      ownText(this.source, fallback) ??
      this.#missingText(fallback);
    return interpolate(template, {
      count: new Intl.NumberFormat(this.lang).format(count),
      ...values,
    });
  }

  #missingText(key: string): string {
    console.error("i18n_missing_key", { key, lang: this.lang });
    return key;
  }
}

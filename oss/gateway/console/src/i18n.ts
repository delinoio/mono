// SPDX-License-Identifier: Apache-2.0
import {
  type FormatValues,
  type PluralBase,
  splitPlaceholders,
  Translator,
} from "delino-i18n";
import { createElement, Fragment, type ReactNode } from "react";
import source from "../i18n/messages/en.json";

/** A key of the source catalog. */
export type MessageKey = Extract<keyof typeof source, string>;

// One document shows one console, so every text comes from one translator.
const translator = new Translator<MessageKey>("en", source, source);

/** Returns the text of `key` with its placeholders replaced. */
export function t(key: MessageKey, values?: FormatValues): string {
  return translator.t(key, values);
}

/** Returns the text of the plural group `base` for `count`. */
export function plural(
  base: PluralBase<MessageKey>,
  count: number,
  values?: FormatValues,
): string {
  return translator.plural(base, count, values);
}

/** Returns the text of `key` with placeholders replaced by React nodes. */
export function rich(
  key: MessageKey,
  values: Readonly<Record<string, ReactNode>>,
): ReactNode {
  return splitPlaceholders(translator.text(key)).map((part, index) =>
    createElement(Fragment, { key: index }, index % 2 ? values[part] : part),
  );
}

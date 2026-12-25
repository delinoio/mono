// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { type PushCatalog, pushKeys } from "./push-copy.ts";

/**
 * Reads the notification strings of every locale from `messagesDir`.
 * It throws when a locale file lacks a push key, so builds and the
 * development server reject an incomplete catalog.
 */
export function loadPushCatalogs(
  locales: readonly { lang: string }[],
  messagesDir: URL,
): Record<string, PushCatalog> {
  return Object.fromEntries(
    locales.map(({ lang }) => {
      const messages = JSON.parse(
        readFileSync(new URL(`${lang}.json`, messagesDir), "utf8"),
      );
      const selected = Object.fromEntries(
        pushKeys.map((key) => {
          const text = messages[key];
          if (typeof text !== "string") {
            throw new Error(
              `Missing push notification message ${lang}: ${key}`,
            );
          }
          return [key, text];
        }),
      ) as PushCatalog;
      return [lang, selected];
    }),
  );
}

/**
 * Reads the locale registry (`i18n/locales.json`) and returns its locales.
 * It throws when the file is absent, is not valid JSON, has no `locales`
 * array or no non-empty `sourceLang`, or when no listed locale has the
 * `sourceLang` tag. The push worker falls back to the source-language
 * catalog, so a build without it would fail while it shows a notification.
 */
export function loadLocaleRegistry(registryUrl: URL): { lang: string }[] {
  const registry = JSON.parse(readFileSync(registryUrl, "utf8"));
  if (!Array.isArray(registry?.locales)) {
    throw new Error(`Invalid locale registry: ${registryUrl.pathname}`);
  }
  const { sourceLang, locales } = registry;
  if (typeof sourceLang !== "string" || sourceLang === "") {
    throw new Error(
      `Invalid locale registry: ${registryUrl.pathname}: sourceLang must be a non-empty string`,
    );
  }
  if (
    !locales.some((locale: { lang?: unknown }) => locale?.lang === sourceLang)
  ) {
    throw new Error(
      `Invalid locale registry: ${registryUrl.pathname}: locales must include the source language ${sourceLang}`,
    );
  }
  return locales;
}

/**
 * Builds the `PUSH_CATALOGS` define of the push worker. `rsbuild preview`
 * only serves the output of an earlier build, so it must read neither the
 * current locale registry nor the source catalogs: an unrelated edit to
 * them would otherwise stop the preview of an already compiled worker.
 */
export function pushCatalogsDefine(
  command: string,
  registryUrl: URL,
  messagesDir: URL,
): Record<string, string> {
  if (command === "preview") {
    return {};
  }
  return {
    PUSH_CATALOGS: JSON.stringify(
      loadPushCatalogs(loadLocaleRegistry(registryUrl), messagesDir),
    ),
  };
}

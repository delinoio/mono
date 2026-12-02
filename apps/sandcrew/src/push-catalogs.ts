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
 * Builds the `PUSH_CATALOGS` define of the push worker. `rsbuild preview`
 * only serves the output of an earlier build, so it must not read the
 * current source catalogs: an unrelated edit to them would otherwise stop
 * the preview of an already compiled worker.
 */
export function pushCatalogsDefine(
  command: string,
  locales: readonly { lang: string }[],
  messagesDir: URL,
): Record<string, string> {
  if (command === "preview") {
    return {};
  }
  return {
    PUSH_CATALOGS: JSON.stringify(loadPushCatalogs(locales, messagesDir)),
  };
}

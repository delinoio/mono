// SPDX-License-Identifier: Apache-2.0
import type { LanguageSelection } from "delino-i18n/react";

const databaseName = "sandcrew-notifications";
const storeName = "preferences";
const languageKey = "language";
const generationKey = "languageGeneration";

// Generation zero identifies the browser language on startup.
function isGeneration(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

// Without `select`, the access reads the stored language.
function accessLanguage(
  select?: () => LanguageSelection,
): Promise<string | undefined> {
  return new Promise((resolve) => {
    let database: IDBDatabase | undefined;
    let transaction: IDBTransaction | undefined;
    let finished = false;
    const finish = (value?: string) => {
      finished = true;
      clearTimeout(timeout);
      database?.close();
      resolve(value);
    };

    // Storage can be unavailable or blocked. Bound the wait for app startup,
    // language changes and push delivery, and discard any late connection.
    const timeout = setTimeout(() => {
      try {
        transaction?.abort();
      } catch {
        // The transaction may have committed before its completion callback.
      }
      finish();
    }, 1000);

    try {
      const open = indexedDB.open(databaseName, 1);
      open.onblocked = open.onerror = () => finish();
      open.onupgradeneeded = () => open.result.createObjectStore(storeName);
      open.onsuccess = () => {
        database = open.result;
        if (finished) {
          database.close();
          return;
        }

        try {
          transaction = database.transaction(
            storeName,
            select === undefined ? "readonly" : "readwrite",
          );
          const store = transaction.objectStore(storeName);
          const generation = store.get(generationKey);
          if (select === undefined) {
            const language = store.get(languageKey);
            transaction.oncomplete = () =>
              finish(
                isGeneration(generation.result) &&
                  typeof language.result === "string"
                  ? language.result
                  : undefined,
              );
          } else {
            // Tabs open the database and finish their writes in any order.
            // The browser serializes this transaction against every other
            // writer. The language is selected inside it, so the last write
            // holds the latest selection, also when two tabs created equal
            // generations. The check and both puts share the transaction,
            // so a write with an older generation never replaces a newer
            // language.
            generation.onsuccess = () => {
              const stored: unknown = generation.result;
              const selection = select();
              if (isGeneration(stored) && selection.generation < stored) return;
              store.put(selection.lang, languageKey);
              store.put(selection.generation, generationKey);
            };
            transaction.oncomplete = () => finish();
          }
          transaction.onabort = () => finish();
        } catch {
          finish();
        }
      };
    } catch {
      finish();
    }
  });
}

export function readPushLanguage(): Promise<string | undefined> {
  return accessLanguage();
}

/**
 * Stores the language for the push worker unless the store already holds a
 * later selection. `generation` and `latestSelection` are the ones that
 * `delino-i18n` passes. With `latestSelection`, the write stores what it
 * returns when the write runs, not `language`.
 */
export async function persistPushLanguage(
  language: string,
  generation: number,
  latestSelection = (): LanguageSelection => ({ lang: language, generation }),
): Promise<void> {
  await accessLanguage(latestSelection);
}

// SPDX-License-Identifier: Apache-2.0

const databaseName = "sandcrew-notifications";
const storeName = "preferences";
const languageKey = "language";
// The generation of the stored language. A value that predates it, or a
// missing one, counts as 0, so the first write after an upgrade applies.
const generationKey = "languageGeneration";

interface LanguageWrite {
  readonly language: string;
  readonly generation: number;
}

function accessLanguage(write?: LanguageWrite): Promise<string | undefined> {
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
            write === undefined ? "readonly" : "readwrite",
          );
          const store = transaction.objectStore(storeName);
          let request: IDBRequest;
          if (write === undefined) {
            request = store.get(languageKey);
          } else {
            // Tabs open the database and finish their writes in any order.
            // The check and both puts share one transaction, which the
            // browser serializes against every other writer, so a write
            // with an older generation never replaces a newer language.
            request = store.get(generationKey);
            request.onsuccess = () => {
              const stored: unknown = request.result;
              const storedGeneration =
                typeof stored === "number" && Number.isFinite(stored)
                  ? stored
                  : 0;
              if (write.generation < storedGeneration) return;
              store.put(write.language, languageKey);
              store.put(write.generation, generationKey);
            };
          }
          transaction.onabort = () => finish();
          transaction.oncomplete = () =>
            finish(
              write === undefined && typeof request.result === "string"
                ? request.result
                : undefined,
            );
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
 * later selection. `generation` is the one that `delino-i18n` passes.
 */
export async function persistPushLanguage(
  language: string,
  generation: number,
): Promise<void> {
  await accessLanguage({ language, generation });
}

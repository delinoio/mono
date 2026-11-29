// SPDX-License-Identifier: Apache-2.0

const databaseName = "sandcrew-notifications";
const storeName = "preferences";
const languageKey = "language";

function accessLanguage(language?: string): Promise<string | undefined> {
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
            language === undefined ? "readonly" : "readwrite",
          );
          const store = transaction.objectStore(storeName);
          const request =
            language === undefined
              ? store.get(languageKey)
              : store.put(language, languageKey);
          transaction.onabort = () => finish();
          transaction.oncomplete = () =>
            finish(
              typeof request.result === "string" ? request.result : undefined,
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

export async function persistPushLanguage(lang: string): Promise<void> {
  await accessLanguage(lang);
}

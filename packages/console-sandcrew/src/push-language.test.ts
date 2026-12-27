// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, it, rs } from "@rstest/core";
import { act, render } from "@testing-library/react";
import { createElement } from "react";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { persistPushLanguage, readPushLanguage } from "./push-language.ts";

/**
 * A minimal in-memory IndexedDB for the one database of the push worker
 * preference. Each `open` call finishes when the test fires it, so a test
 * controls the order in which the opens of two tabs complete. A transaction
 * runs its requests in order and completes after the last one.
 */
class FakeIndexedDb {
  readonly data = new Map<string, unknown>();
  /** Opens that wait for `fire`, in the order the pages called `open`. */
  readonly held: Array<() => void> = [];
  /** When true, `open` waits for the test; otherwise it finishes at once. */
  hold = false;
  /** When true, `open` never finishes. */
  stall = false;
  closed = 0;

  open() {
    const request: Record<string, unknown> & { result?: unknown } = {};
    const finish = () => {
      request.result = this.database();
      (request.onsuccess as (() => void) | undefined)?.();
    };
    if (this.stall) return request;
    if (this.hold) this.held.push(finish);
    else setTimeout(finish, 0);
    return request;
  }

  fire(index: number) {
    this.held[index]?.();
  }

  private database() {
    return {
      close: () => {
        this.closed += 1;
      },
      transaction: () => {
        const pending: Array<() => void> = [];
        const transaction: Record<string, unknown> = {};
        const run = () => {
          let step = pending.shift();
          while (step) {
            step();
            step = pending.shift();
          }
          (transaction.oncomplete as (() => void) | undefined)?.();
        };
        setTimeout(run, 0);
        transaction.abort = () => {
          pending.length = 0;
        };
        transaction.objectStore = () => ({
          get: (key: string) => {
            const request: Record<string, unknown> = {};
            pending.push(() => {
              request.result = this.data.get(key);
              (request.onsuccess as (() => void) | undefined)?.();
            });
            return request;
          },
          put: (value: unknown, key: string) => {
            const request: Record<string, unknown> = {};
            pending.push(() => {
              this.data.set(key, value);
              (request.onsuccess as (() => void) | undefined)?.();
            });
            return request;
          },
        });
        return transaction;
      },
    };
  }
}

let idb: FakeIndexedDb;

beforeEach(() => {
  idb = new FakeIndexedDb();
  rs.stubGlobal("indexedDB", idb);
});

afterEach(() => {
  rs.useRealTimers();
  rs.unstubAllGlobals();
});

/** Lets timers that the fake schedules with `setTimeout(0)` run. */
const settle = () => new Promise((resolve) => setTimeout(resolve, 10));

describe("push language preference", () => {
  it("keeps the later selection when the opens finish in reverse order", async () => {
    idb.hold = true;
    // Tab A selected Korean first (generation 10), tab B then French (11).
    const korean = persistPushLanguage("ko", 10);
    const french = persistPushLanguage("fr", 11);
    // The open of tab B completes first, and tab A's open completes last.
    idb.fire(1);
    await settle();
    idb.fire(0);
    await Promise.all([korean, french]);
    expect(idb.data.get("language")).toBe("fr");
    expect(idb.data.get("languageGeneration")).toBe(11);
    idb.hold = false;
    expect(await readPushLanguage()).toBe("fr");
  });

  it("applies selections in order when the opens finish in order", async () => {
    idb.hold = true;
    const korean = persistPushLanguage("ko", 10);
    const french = persistPushLanguage("fr", 11);
    idb.fire(0);
    await settle();
    idb.fire(1);
    await Promise.all([korean, french]);
    expect(idb.data.get("language")).toBe("fr");
  });

  it("ends with the last selection of Korean, French and Korean again", async () => {
    idb.hold = true;
    const writes = [
      persistPushLanguage("ko", 10),
      persistPushLanguage("fr", 11),
      persistPushLanguage("ko", 12),
    ];
    // The opens finish in the order French, Korean (12), Korean (10).
    for (const index of [1, 2, 0]) {
      idb.fire(index);
      await settle();
    }
    await Promise.all(writes);
    expect(idb.data.get("language")).toBe("ko");
    expect(idb.data.get("languageGeneration")).toBe(12);
  });

  it("does not let a stale startup write replace an explicit selection", async () => {
    idb.hold = true;
    // A tab observed no explicit selection (generation 0) and writes its
    // browser language late, after another tab stored French.
    const startup = persistPushLanguage("en", 0);
    const explicit = persistPushLanguage("fr", 11);
    idb.fire(1);
    await settle();
    idb.fire(0);
    await Promise.all([startup, explicit]);
    expect(idb.data.get("language")).toBe("fr");
    expect(idb.data.get("languageGeneration")).toBe(11);
  });

  it("keeps the latest selection when two tabs create equal generations", async () => {
    // Two providers stand for two tabs. They share `localStorage` and the
    // worker preference, and use the adapter of the console.
    const tabs: Array<ReturnType<typeof useI18n>> = [];
    function Probe({ index }: { index: number }) {
      tabs[index] = useI18n();
      return null;
    }
    localStorage.clear();
    for (const index of [0, 1]) {
      render(
        createElement(
          I18nProvider,
          { initial: { lang: "en", messages: {} as never } },
          createElement(Probe, { index }),
        ),
      );
    }
    // Both tabs read the stored generation before either of them writes, in
    // the same millisecond.
    idb.hold = true;
    using _now = rs.spyOn(Date, "now").mockReturnValue(1000);
    const getItem = localStorage.getItem.bind(localStorage);
    using _getItem = rs
      .spyOn(localStorage, "getItem")
      .mockImplementation((key) =>
        key === "delino.language.selection" && idb.held.length < 2
          ? null
          : getItem(key),
      );

    const writes: Array<Promise<void>> = [];
    for (const [index, lang] of ["ko", "fr"].entries()) {
      await act(async () => {
        writes.push(tabs[index]!.setLanguage(lang));
        await rs.waitFor(() => expect(idb.held).toHaveLength(index + 1));
      });
      // The page applies the language while its worker write is held.
      expect(tabs[index]!.lang).toBe(lang);
    }
    expect(
      JSON.parse(localStorage.getItem("delino.language.selection") ?? "null"),
    ).toMatchObject({ generation: 1000 });

    // The write of the second tab commits first.
    await act(async () => {
      idb.fire(1);
      await writes[1];
    });
    await act(async () => {
      idb.fire(0);
      await writes[0];
    });
    expect(idb.data.get("language")).toBe("fr");
    expect(idb.data.get("languageGeneration")).toBe(1000);
    expect(localStorage.getItem("delino.language")).toBe("fr");
    localStorage.clear();
  });

  it("applies an equal generation and skips an older one", async () => {
    await persistPushLanguage("ko", Number.MAX_SAFE_INTEGER);
    // The same generation is not older, so the later write wins.
    await persistPushLanguage("fr", Number.MAX_SAFE_INTEGER);
    expect(idb.data.get("language")).toBe("fr");
    expect(idb.data.get("languageGeneration")).toBe(Number.MAX_SAFE_INTEGER);
    await persistPushLanguage("ko", Number.MAX_SAFE_INTEGER - 1);
    expect(idb.data.get("language")).toBe("fr");
  });

  it("keeps the worker following selections after a stored generation at the limit", async () => {
    // A stored selection at the largest safe generation has no larger safe
    // successor, so the next selections reuse it and the worker still follows.
    localStorage.clear();
    localStorage.setItem(
      "delino.language.selection",
      JSON.stringify({ lang: "ko", generation: Number.MAX_SAFE_INTEGER }),
    );
    const initial = await loadInitialLanguage(["en"]);
    expect(initial.lang).toBe("ko");
    expect(idb.data.get("language")).toBe("ko");
    expect(idb.data.get("languageGeneration")).toBe(Number.MAX_SAFE_INTEGER);

    let api: ReturnType<typeof useI18n> | undefined;
    function Probe() {
      api = useI18n();
      return null;
    }
    render(createElement(I18nProvider, { initial }, createElement(Probe)));
    await act(() => api!.setLanguage("fr"));
    expect(idb.data.get("language")).toBe("fr");
    await act(() => api!.setLanguage("ko"));
    expect(idb.data.get("language")).toBe("ko");
    expect(await readPushLanguage()).toBe("ko");
    expect(idb.data.get("languageGeneration")).toBe(Number.MAX_SAFE_INTEGER);
    localStorage.clear();
  });

  it("writes the first startup language into an empty store", async () => {
    await persistPushLanguage("en", 0);
    expect(idb.data.get("language")).toBe("en");
    expect(idb.data.get("languageGeneration")).toBe(0);
  });

  it("replaces a legacy value that has no generation", async () => {
    idb.data.set("language", "ko");
    await persistPushLanguage("en", 0);
    expect(idb.data.get("language")).toBe("en");
    idb.data.set("language", "ko");
    await persistPushLanguage("fr", 5);
    expect(idb.data.get("language")).toBe("fr");
    expect(idb.data.get("languageGeneration")).toBe(5);
  });

  it("reads the stored language as a plain string", async () => {
    idb.data.set("language", "ko");
    expect(await readPushLanguage()).toBe("ko");
    idb.data.delete("language");
    expect(await readPushLanguage()).toBeUndefined();
  });

  it("closes the connection after a write", async () => {
    await persistPushLanguage("ko", 1);
    expect(idb.closed).toBe(1);
  });

  it("gives up after one second when the database never opens", async () => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    idb.stall = true;
    let settled = false;
    const write = persistPushLanguage("ko", 1).then(() => {
      settled = true;
    });
    const read = readPushLanguage();
    await rs.advanceTimersByTimeAsync(999);
    expect(settled).toBe(false);
    await rs.advanceTimersByTimeAsync(1);
    await write;
    expect(await read).toBeUndefined();
    expect(idb.data.size).toBe(0);
  });
});

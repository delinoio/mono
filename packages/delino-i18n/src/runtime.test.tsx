// SPDX-License-Identifier: Apache-2.0
import {
  act,
  StrictMode,
  startTransition,
  Suspense,
  useEffect,
  useLayoutEffect,
  useState,
} from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, rs } from "@rstest/core";
import { createI18n, useHostLanguage } from "./react.tsx";
import {
  interpolate,
  hasOwnKey,
  type LocaleRegistry,
  matchLanguage,
  Translator,
} from "./runtime.ts";

// Tell React that this environment supports `act`.
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

type Key = keyof typeof source;

const registry: LocaleRegistry = {
  sourceLang: "en",
  locales: [
    { lang: "en", label: "English" },
    { lang: "ko", label: "한국어" },
    { lang: "zh-Hans", label: "简体中文" },
    { lang: "pt-BR", label: "Português (Brasil)" },
    { lang: "fr", label: "Français" },
  ],
};

const source = {
  greeting: "Hello {name}",
  "items.one": "{count} item",
  "items.other": "{count} items",
  terms: "Read the {link} first.",
  termsLink: "terms",
} as const;

const korean = {
  greeting: "안녕하세요 {name}",
  "items.other": "항목 {count}개",
  terms: "먼저 {link}을 읽으세요.",
  termsLink: "약관",
};

describe("matchLanguage", () => {
  it("prefers an exact match, then the same language and script", () => {
    expect(matchLanguage(registry, ["ko-KR"])).toBe("ko");
    expect(matchLanguage(registry, ["ZH-hans"])).toBe("zh-Hans");
    expect(matchLanguage(registry, ["zh-CN"])).toBe("zh-Hans");
    expect(matchLanguage(registry, ["pt-PT"])).toBe("pt-BR");
    expect(matchLanguage(registry, ["fr-CA", "ko"])).toBe("fr");
  });

  it("returns the registered spelling of an exact match before the first same-script fallback", () => {
    const ordered: LocaleRegistry = {
      sourceLang: "en",
      locales: [
        { lang: "en", label: "English" },
        { lang: "pt-BR", label: "Português (Brasil)" },
        { lang: "pt-PT", label: "Português (Portugal)" },
      ],
    };
    // `pt-BR` comes first and shares the language and script of `pt-PT`, so
    // only the case-insensitive exact lookup can select `pt-PT`.
    expect(matchLanguage(ordered, ["PT-pt"])).toBe("pt-PT");
  });

  it("does not match another script and falls back to the source", () => {
    expect(matchLanguage(registry, ["zh-TW"])).toBe("en");
    expect(matchLanguage(registry, ["zh-TW", "ko"])).toBe("ko");
    expect(matchLanguage(registry, ["not a tag", "", null])).toBe("en");
    expect(matchLanguage(registry, [])).toBe("en");
  });
});

describe("Translator", () => {
  it("replaces known placeholders and keeps unknown ones", () => {
    expect(interpolate("Hi {name} {missing}", { name: "Ada" })).toBe(
      "Hi Ada {missing}",
    );
  });

  it("falls back to the source text for a missing key", () => {
    const translator = new Translator<Key>(
      "ko",
      { greeting: "안녕 {name}" },
      source,
    );
    expect(translator.t("greeting", { name: "Ada" })).toBe("안녕 Ada");
    expect(translator.t("termsLink")).toBe("terms");
  });

  it("looks up only own catalog strings for keys such as constructor", () => {
    using logged = rs.spyOn(console, "error").mockImplementation(() => {});
    const english = { constructor: "Hello {name}" };
    const fallback = new Translator("ko", {}, english);
    expect(fallback.t("constructor")).toBe("Hello {name}");
    expect(fallback.t("constructor", { name: "Ada" })).toBe("Hello Ada");

    const translated = new Translator(
      "ko",
      { constructor: "안녕 {name}", empty: "" },
      { ...english, empty: "Source text" },
    );
    expect(translated.t("constructor", { name: "Ada" })).toBe("안녕 Ada");
    expect(translated.t("empty")).toBe("");
    expect(logged).not.toHaveBeenCalled();

    const missing = new Translator("ko", {}, {});
    expect(missing.t("constructor")).toBe("constructor");
    expect(logged).toHaveBeenCalledExactlyOnceWith("i18n_missing_key", {
      key: "constructor",
      lang: "ko",
    });
  });

  it("ignores inherited selected-catalog keys and uses the own source entry", () => {
    using logged = rs.spyOn(console, "error").mockImplementation(() => {});
    const inherited = Object.create({ greeting: "inherited {name}" }) as Record<
      string,
      string
    >;
    const translator = new Translator("ko", inherited, source);
    expect(translator.t("greeting", { name: "Ada" })).toBe("Hello Ada");
    expect(logged).not.toHaveBeenCalled();
  });

  it("reads null-prototype catalogs and placeholder values", () => {
    const messages = Object.assign(Object.create(null), {
      greeting: "안녕 {name}",
    }) as Record<string, string>;
    const values = Object.assign(Object.create(null), {
      name: "Ada",
    }) as Record<string, string>;
    const translator = new Translator<Key>("ko", messages, source);
    expect(translator.t("greeting", values)).toBe("안녕 Ada");
    expect(translator.t("termsLink")).toBe("terms");
  });

  it("keeps an inherited placeholder value visible", () => {
    const values = Object.create({ missing: "inherited" }) as Record<
      string,
      string
    >;
    values.name = "Ada";
    expect(interpolate("{name} {missing}", values)).toBe("Ada {missing}");
  });

  it("works when Object.hasOwn is missing, as on iOS 15.0 to 15.3", () => {
    const original = Object.getOwnPropertyDescriptor(Object, "hasOwn");
    delete (Object as { hasOwn?: unknown }).hasOwn;
    try {
      expect(Object.hasOwn).toBeUndefined();
      const inherited = Object.create({ greeting: "inherited" }) as Record<
        string,
        string
      >;
      const fallback = new Translator("ko", inherited, source);
      expect(fallback.t("greeting", { name: "Ada" })).toBe("Hello Ada");
      const translator = new Translator<Key>("ko", korean, source);
      expect(translator.t("greeting", { name: "Ada" })).toBe("안녕하세요 Ada");
      expect(translator.plural("items", 3)).toBe("항목 3개");
      expect(interpolate("{name} {missing}", { name: "Ada" })).toBe(
        "Ada {missing}",
      );
      expect(hasOwnKey(Object.create(null), "x")).toBe(false);
    } finally {
      if (original) Object.defineProperty(Object, "hasOwn", original);
    }
    expect(typeof Object.hasOwn).toBe("function");
  });

  it("selects plural categories and falls back to other", () => {
    const english = new Translator<Key>("en", source, source);
    expect(english.plural("items", 1)).toBe("1 item");
    expect(english.plural("items", 1200)).toBe("1,200 items");
    const french = new Translator<Key>(
      "fr",
      { "items.one": "{count} élément", "items.other": "{count} éléments" },
      source,
    );
    expect(french.plural("items", 0)).toBe("0 élément");
    const korean = new Translator<Key>(
      "ko",
      { "items.other": "{count}개" },
      source,
    );
    expect(korean.plural("items", 1)).toBe("1개");
  });

  it("accepts any plural base on a default-constructed translator", () => {
    // Without explicit keys, `K` is the wide `string` type, so the base must
    // not narrow to `never`. This call fails to compile otherwise.
    const english = new Translator("en", source, source);
    expect(english.plural("items", 2)).toBe("2 items");
  });

  it("rejects an unknown plural base on a translator with explicit keys", () => {
    const english = new Translator<Key>("en", source, source);
    // @ts-expect-error `unknown` is not a plural group of `Key`.
    expect(english.plural("unknown", 2)).toBe("unknown.other");
    // @ts-expect-error `greeting` has no `.other` key, so it is not a group.
    expect(english.plural("greeting", 2)).toBe("greeting.other");
  });

  it("tries the translated other form before English", () => {
    const french = new Translator<Key>(
      "fr",
      { "items.other": "{count} éléments" },
      source,
    );
    expect(french.plural("items", 0)).toBe("0 éléments");
  });

  it("uses English plural rules and formats the count in the selected locale", () => {
    const japanese = new Translator<Key>("ja", {}, source);
    expect(japanese.plural("items", 1)).toBe("1 item");

    const french = new Translator<Key>("fr", {}, source);
    expect(french.plural("items", 0)).toBe("0 items");
    const formatted = new Intl.NumberFormat("fr").format(1200);
    expect(french.plural("items", 1200)).toBe(`${formatted} items`);
    expect(french.plural("items", 1, { count: "one" })).toBe("one item");
  });

  it("falls back to the source other form and reports a missing group", () => {
    using logged = rs.spyOn(console, "error").mockImplementation(() => {});
    const sourceWithOther = new Translator<Key>(
      "ja",
      {},
      {
        "items.other": source["items.other"],
      },
    );
    expect(sourceWithOther.plural("items", 1)).toBe("1 items");
    expect(logged).not.toHaveBeenCalled();

    const missing = new Translator<Key>("fr", {}, {});
    expect(missing.plural("items", 0)).toBe("items.other");
    expect(logged).toHaveBeenCalledExactlyOnceWith("i18n_missing_key", {
      key: "items.other",
      lang: "fr",
    });
  });
});

describe("createI18n", () => {
  it("keeps the latest translator in the selected language after its caller unmounted", async () => {
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async () => korean,
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    let latest: ReturnType<typeof i18n.useLatestTranslate> | undefined;
    let hideCaller: (() => void) | undefined;
    function Caller() {
      latest = i18n.useLatestTranslate();
      return null;
    }
    function Page() {
      api = i18n.useI18n();
      const [shown, setShown] = useState(true);
      hideCaller = () => setShown(false);
      return shown ? <Caller /> : null;
    }
    const container = document.createElement("div");
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Page />
        </i18n.I18nProvider>,
      );
    });
    const started = latest!;
    expect(started("greeting", { name: "Ada" })).toBe("Hello Ada");

    await act(async () => hideCaller!());
    await act(() => api!.setLanguage("ko"));
    expect(started("greeting", { name: "Ada" })).toBe("안녕하세요 Ada");
    await act(async () => root.unmount());
  });

  it("returns the source language from the latest translator outside a provider", async () => {
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async () => korean,
    });
    let text = "";
    function Probe() {
      text = i18n.useLatestTranslate()("greeting", { name: "Ada" });
      return null;
    }
    const root = createRoot(document.createElement("div"));
    await act(async () => root.render(<Probe />));
    expect(text).toBe("Hello Ada");
    await act(async () => root.unmount());
  });

  let container: HTMLDivElement | undefined;
  afterEach(() => {
    container?.remove();
    container = undefined;
    localStorage.clear();
  });

  function setup() {
    const loads: string[] = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => {
        loads.push(lang);
        if (lang === "ko") return korean;
        throw new Error("missing catalog");
      },
    });
    return { i18n, loads };
  }

  it("loads the stored language before the browser languages", async () => {
    const { i18n, loads } = setup();
    expect((await i18n.loadInitialLanguage(["ko"])).lang).toBe("ko");
    localStorage.setItem("test.language", "ko");
    const initial = await i18n.loadInitialLanguage(["fr"]);
    expect(initial.lang).toBe("ko");
    expect(document.documentElement.lang).toBe("ko");
    localStorage.setItem("test.language", "xx");
    // `fr` fails to load and falls back to the source language.
    expect(await i18n.loadInitialLanguage(["fr"])).toEqual({
      lang: "en",
      messages: source,
    });
    expect(loads).toEqual(["ko", "ko", "fr"]);
  });

  it("persists the effective language of a first load", async () => {
    const persisted: string[] = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async () => korean,
      persistEffectiveLanguage: async (lang) => {
        persisted.push(lang);
      },
    });
    await i18n.loadInitialLanguage(["ko"]);
    // An unavailable catalog falls back to the source language.
    const failing = createI18n({
      registry,
      source,
      storageKey: "test.language.failing",
      load: async () => {
        throw new Error("missing catalog");
      },
      persistEffectiveLanguage: async (lang) => {
        persisted.push(lang);
      },
    });
    await failing.loadInitialLanguage(["fr"]);
    expect(persisted).toEqual(["ko", "en"]);
  });

  it("keeps a newer selection of another tab while a catalog loads", async () => {
    const persisted: string[] = [];
    let release: (() => void) | undefined;
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => {
        await new Promise<void>((resolve) => {
          release = resolve;
        });
        if (lang === "ko") return korean;
        throw new Error("missing catalog");
      },
      persistEffectiveLanguage: async (lang) => {
        persisted.push(lang);
      },
    });
    const starting = i18n.loadInitialLanguage(["ko"]);
    // Another tab selects French and stores it while this start is slow.
    localStorage.setItem("test.language", "fr");
    release?.();
    const initial = await starting;
    expect(initial.lang).toBe("ko");
    expect(persisted).toEqual(["fr"]);

    // An unchanged stored selection still persists the effective language.
    persisted.length = 0;
    localStorage.setItem("test.language", "ko");
    const unchanged = i18n.loadInitialLanguage(["fr"]);
    release?.();
    await unchanged;
    expect(persisted).toEqual(["ko"]);
  });

  it("renders the provider tree when Object.hasOwn is missing", async () => {
    const { i18n } = setup();
    function Probe() {
      const api = i18n.useI18n();
      return (
        <p>
          {api.t("greeting", { name: "Ada" })} {api.plural("items", 2)}{" "}
          {api.rich("terms", { other: "unused" } as never)}
        </p>
      );
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    const original = Object.getOwnPropertyDescriptor(Object, "hasOwn");
    delete (Object as { hasOwn?: unknown }).hasOwn;
    try {
      await act(async () => {
        root.render(
          <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
            <Probe />
          </i18n.I18nProvider>,
        );
      });
      // A missing placeholder value stays visible, as with `Object.hasOwn`.
      expect(container.textContent).toBe(
        "Hello Ada 2 items Read the {link} first.",
      );
    } finally {
      if (original) Object.defineProperty(Object, "hasOwn", original);
    }
  });

  it("renders, switches and keeps the language", async () => {
    const { i18n } = setup();
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return (
        <p>
          {api.t("greeting", { name: "Ada" })} {api.plural("items", 2)}{" "}
          {api.rich("terms", {
            link: <a href="/terms">{api.t("termsLink")}</a>,
          })}
        </p>
      );
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });
    expect(container.textContent).toBe(
      "Hello Ada 2 items Read the terms first.",
    );
    expect(container.querySelector("a")?.textContent).toBe("terms");

    await act(() => api!.setLanguage("ko"));
    expect(container.textContent).toBe(
      "안녕하세요 Ada 항목 2개 먼저 약관을 읽으세요.",
    );
    expect(localStorage.getItem("test.language")).toBe("ko");
    expect(document.documentElement.lang).toBe("ko");

    await act(async () => {
      await expect(api!.setLanguage("fr")).rejects.toThrow("missing catalog");
    });
    expect(api!.lang).toBe("ko");
    expect(api!.switching).toBe(false);
    await expect(api!.setLanguage("xx")).rejects.toThrow(
      "Unregistered language",
    );
    await act(async () => root.unmount());
  });

  it("orders persistence writes so the worker keeps the latest language", async () => {
    const worker: string[] = [];
    const started: string[] = [];
    const releases: Array<() => void> = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => {
        if (lang === "ko") return korean;
        if (lang === "fr") return { greeting: "Bonjour {name}" };
        throw new Error("missing catalog");
      },
      persistEffectiveLanguage: (lang) => {
        started.push(lang);
        return new Promise<void>((resolve) => {
          releases.push(() => {
            worker.push(lang);
            resolve();
          });
        });
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return <p>{api.t("greeting", { name: "Ada" })}</p>;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });

    let first: Promise<void> | undefined;
    let second: Promise<void> | undefined;
    await act(async () => {
      first = api!.setLanguage("ko");
      await Promise.resolve();
    });
    await act(async () => {
      second = api!.setLanguage("fr");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    // The page shows the latest language while the first write is held, and
    // the second write has not started.
    expect(container.textContent).toBe("Bonjour Ada");
    expect(document.documentElement.lang).toBe("fr");
    expect(api!.pendingLanguage).toBe("fr");
    expect(started).toEqual(["ko"]);

    await act(async () => {
      releases[0]!();
      await first;
    });
    expect(started).toEqual(["ko", "fr"]);
    expect(api!.pendingLanguage).toBe("fr");
    await act(async () => {
      releases[1]!();
      await second;
    });
    expect(worker).toEqual(["ko", "fr"]);
    expect(worker.at(-1)).toBe(api!.lang);
    expect(api!.pendingLanguage).toBeNull();
    await act(async () => root.unmount());
  });

  it("keeps the latest selection of another tab in a queued persistence write", async () => {
    // Two providers stand for two tabs. They share `localStorage` and the
    // worker preference, and each has its own persistence queue.
    const worker: string[] = [];
    const held: Array<{ lang: string; release: () => void }> = [];
    const catalogs = async (lang: string) => {
      if (lang === "ko") return korean;
      if (lang === "fr") return { greeting: "Bonjour {name}" };
      throw new Error("missing catalog");
    };
    function tab() {
      const i18n = createI18n({
        registry,
        source,
        storageKey: "test.language",
        load: catalogs,
        persistEffectiveLanguage: (lang) =>
          new Promise<void>((resolve) => {
            held.push({
              lang,
              release: () => {
                worker.push(lang);
                resolve();
              },
            });
          }),
      });
      const tabApi: { current?: ReturnType<typeof i18n.useI18n> } = {};
      function Probe() {
        tabApi.current = i18n.useI18n();
        return null;
      }
      const host = document.createElement("div");
      document.body.append(host);
      const root = createRoot(host);
      return {
        api: tabApi,
        mount: () =>
          act(async () => {
            root.render(
              <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
                <Probe />
              </i18n.I18nProvider>,
            );
          }),
        unmount: async () => {
          await act(async () => root.unmount());
          host.remove();
        },
      };
    }
    const tabA = tab();
    const tabB = tab();
    await tabA.mount();
    await tabB.mount();

    // Tab A selects Korean, and its write is held. It then selects French,
    // and that write waits in the queue behind the held write.
    let koreanA: Promise<void> | undefined;
    let frenchA: Promise<void> | undefined;
    await act(async () => {
      koreanA = tabA.api.current!.setLanguage("ko");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    await act(async () => {
      frenchA = tabA.api.current!.setLanguage("fr");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(held.map((write) => write.lang)).toEqual(["ko"]);

    // Tab B selects the source language after that. It stores the selection,
    // and its write completes at once.
    let englishB: Promise<void> | undefined;
    await act(async () => {
      englishB = tabB.api.current!.setLanguage("en");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(localStorage.getItem("test.language")).toBe("en");
    expect(held.map((write) => write.lang)).toEqual(["ko", "en"]);
    await act(async () => {
      held[1]!.release();
      await englishB;
    });

    // Tab A's held write finishes. Its queued French write sees the newer
    // selection in the shared storage and writes that language instead.
    await act(async () => {
      held[0]!.release();
      await koreanA;
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(held.map((write) => write.lang)).toEqual(["ko", "en", "en"]);
    await act(async () => {
      held[2]!.release();
      await frenchA;
    });
    expect(worker).toEqual(["en", "ko", "en"]);
    expect(worker.at(-1)).toBe(localStorage.getItem("test.language"));
    // Tab A keeps showing its own latest selection.
    expect(tabA.api.current!.lang).toBe("fr");
    await tabA.unmount();
    await tabB.unmount();
  });

  it("runs a persistence write after an earlier write failed", async () => {
    const worker: string[] = [];
    let failFirst: ((error: Error) => void) | undefined;
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => (lang === "ko" ? korean : { greeting: "Bonjour" }),
      persistEffectiveLanguage: (lang) => {
        if (lang === "ko") {
          return new Promise<void>((_, reject) => {
            failFirst = reject;
          });
        }
        worker.push(lang);
        return Promise.resolve();
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return null;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });
    let first: Promise<void> | undefined;
    let second: Promise<void> | undefined;
    await act(async () => {
      first = api!.setLanguage("ko");
      await Promise.resolve();
    });
    await act(async () => {
      second = api!.setLanguage("fr");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    await act(async () => {
      failFirst!(new Error("storage failed"));
      await expect(first).rejects.toThrow("storage failed");
      await second;
    });
    expect(worker).toEqual(["fr"]);
    expect(api!.lang).toBe("fr");
    await act(async () => root.unmount());
  });

  // Holds the persistence write of "ko" until released; "pt-BR" has no catalog.
  async function setupFailedLaterLoad(
    loadPortuguese: () => Promise<Record<string, string>>,
  ) {
    const worker: string[] = [];
    const started: string[] = [];
    let releaseKorean: (() => void) | undefined;
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => {
        if (lang === "ko") return korean;
        if (lang === "fr") return { greeting: "Bonjour {name}" };
        return loadPortuguese();
      },
      persistEffectiveLanguage: (lang) => {
        started.push(lang);
        if (lang !== "ko") {
          worker.push(lang);
          return Promise.resolve();
        }
        return new Promise<void>((resolve) => {
          releaseKorean = () => {
            worker.push(lang);
            resolve();
          };
        });
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return <p>{api.t("greeting", { name: "Ada" })}</p>;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });
    return {
      worker,
      started,
      root,
      api: () => api!,
      release: () => releaseKorean!(),
    };
  }

  it("persists the applied language after a later catalog load failed", async () => {
    const { worker, started, root, api, release } = await setupFailedLaterLoad(
      async () => {
        throw new Error("missing catalog");
      },
    );
    let first: Promise<void> | undefined;
    let second: Promise<void> | undefined;
    await act(async () => {
      first = api().setLanguage("ko");
      await Promise.resolve();
    });
    await act(async () => {
      second = api().setLanguage("fr");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    // The third selection fails to load, so it never becomes the applied one.
    await act(async () => {
      await expect(api().setLanguage("pt-BR")).rejects.toThrow(
        "missing catalog",
      );
    });
    expect(started).toEqual(["ko"]);
    await act(async () => {
      release();
      await first;
      await second;
    });
    // The write of the applied language is not cancelled by the failed load.
    expect(started).toEqual(["ko", "fr"]);
    expect(worker).toEqual(["ko", "fr"]);
    expect(api().lang).toBe("fr");
    expect(api().pendingLanguage).toBeNull();
    expect(document.documentElement.lang).toBe("fr");
    expect(localStorage.getItem("test.language")).toBe("fr");
    await act(async () => root.unmount());
  });

  it("persists the latest applied language when a later selection succeeds", async () => {
    const { worker, started, root, api, release } = await setupFailedLaterLoad(
      async () => ({ greeting: "Olá {name}" }),
    );
    let first: Promise<void> | undefined;
    let second: Promise<void> | undefined;
    let third: Promise<void> | undefined;
    await act(async () => {
      first = api().setLanguage("ko");
      await Promise.resolve();
    });
    await act(async () => {
      second = api().setLanguage("fr");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    await act(async () => {
      third = api().setLanguage("pt-BR");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    await act(async () => {
      release();
      await Promise.all([first, second, third]);
    });
    // The write of the superseded "fr" never starts, and the worker settles on
    // the latest applied language after the held write.
    expect(started).toEqual(["ko", "pt-BR"]);
    expect(worker).toEqual(["ko", "pt-BR"]);
    expect(api().lang).toBe("pt-BR");
    expect(localStorage.getItem("test.language")).toBe("pt-BR");
    await act(async () => root.unmount());
  });

  it("resolves a pending selection whose load fails after an unmount", async () => {
    let rejectLoad: ((error: Error) => void) | undefined;
    const persisted: string[] = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: () =>
        new Promise<Record<string, string>>((_, reject) => {
          rejectLoad = reject;
        }),
      persistEffectiveLanguage: async (lang) => {
        persisted.push(lang);
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return <p>{api.t("greeting", { name: "Ada" })}</p>;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });
    const before = document.documentElement.lang;
    let pending: Promise<void> | undefined;
    await act(async () => {
      pending = api!.setLanguage("ko");
      await Promise.resolve();
    });
    await act(async () => root.unmount());
    await act(async () => {
      rejectLoad!(new Error("late failure"));
      await expect(pending).resolves.toBeUndefined();
    });
    expect(localStorage.getItem("test.language")).toBeNull();
    expect(document.documentElement.lang).toBe(before);
    expect(persisted).toEqual([]);
  });

  function setupDeferred() {
    const persisted: string[] = [];
    let releaseKorean: (() => void) | undefined;
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => {
        if (lang === "ko") {
          await new Promise<void>((resolve) => {
            releaseKorean = resolve;
          });
          return korean;
        }
        return { greeting: "Bonjour {name}" };
      },
      persistEffectiveLanguage: async (lang) => {
        persisted.push(lang);
      },
    });
    return { i18n, persisted, release: () => releaseKorean?.() };
  }

  it("ignores a pending load of a provider that has unmounted", async () => {
    const { i18n, persisted, release } = setupDeferred();
    let apiA: ReturnType<typeof i18n.useI18n> | undefined;
    let apiB: ReturnType<typeof i18n.useI18n> | undefined;
    function ProbeA() {
      apiA = i18n.useI18n();
      return <p>{apiA.t("greeting", { name: "Ada" })}</p>;
    }
    function ProbeB() {
      apiB = i18n.useI18n();
      return <p>{apiB.t("greeting", { name: "Ada" })}</p>;
    }
    container = document.createElement("div");
    document.body.append(container);
    const rootA = createRoot(container);
    await act(async () => {
      rootA.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <ProbeA />
        </i18n.I18nProvider>,
      );
    });
    let pendingA: Promise<void> | undefined;
    await act(async () => {
      pendingA = apiA!.setLanguage("ko");
      await Promise.resolve();
    });
    await act(async () => rootA.unmount());

    const rootB = createRoot(container);
    await act(async () => {
      rootB.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <ProbeB />
        </i18n.I18nProvider>,
      );
    });
    await act(() => apiB!.setLanguage("fr"));
    expect(persisted).toEqual(["fr"]);

    await act(async () => {
      release();
      // The old caller's promise resolves without throwing.
      await expect(pendingA).resolves.toBeUndefined();
    });
    expect(container.textContent).toBe("Bonjour Ada");
    expect(apiB!.lang).toBe("fr");
    expect(apiB!.pendingLanguage).toBeNull();
    expect(document.documentElement.lang).toBe("fr");
    expect(localStorage.getItem("test.language")).toBe("fr");
    expect(persisted).toEqual(["fr"]);
    await act(async () => rootB.unmount());
  });

  describe("removal of a provider", () => {
    const frenchCatalog = { greeting: "Bonjour {name}" };

    /**
     * Replaces a keyed provider that has a pending Korean selection with a
     * French provider in a transition, and releases the Korean catalog from
     * the replacement's layout effect or passive effect. The transition
     * commits without `act`, so React runs the passive cleanup of the removed
     * provider after the layout effects of the replacement, as it does in a
     * browser.
     */
    async function replaceWithPendingSelection(
      releaseFrom: "layout" | "passive",
    ) {
      const { i18n, persisted, release } = setupDeferred();
      let apiA: ReturnType<typeof i18n.useI18n> | undefined;
      const observed = { oldDomGone: false, released: false };
      function ProbeA() {
        apiA = i18n.useI18n();
        return <p data-provider="a">{apiA.t("greeting", { name: "Ada" })}</p>;
      }
      function ProbeB() {
        const { t } = i18n.useI18n();
        useLayoutEffect(() => {
          observed.oldDomGone =
            container!.querySelector('[data-provider="a"]') === null;
          document.documentElement.lang = "fr";
          localStorage.setItem("test.language", "fr");
          if (releaseFrom === "layout") {
            observed.released = true;
            release();
          }
        }, []);
        useEffect(() => {
          if (releaseFrom === "passive") {
            observed.released = true;
            release();
          }
        }, []);
        return <p data-provider="b">{t("greeting", { name: "Ada" })}</p>;
      }
      container = document.createElement("div");
      document.body.append(container);
      const root = createRoot(container);
      await act(async () => {
        root.render(
          <i18n.I18nProvider key="a" initial={{ lang: "en", messages: source }}>
            <ProbeA />
          </i18n.I18nProvider>,
        );
      });
      let pending: Promise<void> | undefined;
      await act(async () => {
        pending = apiA!.setLanguage("ko");
        await Promise.resolve();
      });

      Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: false });
      try {
        startTransition(() => {
          root.render(
            <i18n.I18nProvider
              key="b"
              initial={{ lang: "fr", messages: frenchCatalog }}
            >
              <ProbeB />
            </i18n.I18nProvider>,
          );
        });
        const deadline = Date.now() + 5000;
        while (!observed.released && Date.now() < deadline)
          await new Promise((resolve) => setTimeout(resolve, 5));
        await expect(pending).resolves.toBeUndefined();
        // Let the passive effects and the pending state updates finish.
        await new Promise((resolve) => setTimeout(resolve, 50));
      } finally {
        Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
      }
      expect(observed.released).toBe(true);
      expect(observed.oldDomGone).toBe(true);
      expect(container.textContent).toBe("Bonjour Ada");
      expect(document.documentElement.lang).toBe("fr");
      expect(localStorage.getItem("test.language")).toBe("fr");
      expect(persisted).toEqual([]);
      await act(async () => root.unmount());
    }

    it("drops a load that resolves when the replacement's layout effect runs", async () => {
      await replaceWithPendingSelection("layout");
    });

    it("drops a load that resolves when the replacement's passive effect runs", async () => {
      await replaceWithPendingSelection("passive");
    });

    it("does not start a queued write after the provider is removed", async () => {
      const started: string[] = [];
      const releases: Array<() => void> = [];
      const i18n = createI18n({
        registry,
        source,
        storageKey: "test.language",
        load: async (lang) => (lang === "ko" ? korean : frenchCatalog),
        persistEffectiveLanguage: (lang) =>
          new Promise<void>((resolve) => {
            started.push(lang);
            releases.push(resolve);
          }),
      });
      let api: ReturnType<typeof i18n.useI18n> | undefined;
      function Probe() {
        api = i18n.useI18n();
        return null;
      }
      container = document.createElement("div");
      document.body.append(container);
      const root = createRoot(container);
      await act(async () => {
        root.render(
          <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
            <Probe />
          </i18n.I18nProvider>,
        );
      });
      let first: Promise<void> | undefined;
      let second: Promise<void> | undefined;
      await act(async () => {
        first = api!.setLanguage("ko");
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
      await act(async () => {
        second = api!.setLanguage("fr");
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
      expect(started).toEqual(["ko"]);

      await act(async () => root.unmount());
      await act(async () => {
        releases[0]!();
        await Promise.all([first, second]);
      });
      expect(started).toEqual(["ko"]);
    });

    it("keeps a pending selection of a provider that Suspense only hides", async () => {
      const { i18n, persisted, release } = setupDeferred();
      const events: string[] = [];
      let api: ReturnType<typeof i18n.useI18n> | undefined;
      let setHidden: ((hidden: boolean) => void) | undefined;
      const never = new Promise<void>(() => {});
      function Probe() {
        api = i18n.useI18n();
        useLayoutEffect(() => {
          events.push("attach");
          return () => {
            events.push("detach");
          };
        }, []);
        return <p>{api.t("greeting", { name: "Ada" })}</p>;
      }
      function Suspender({ hidden }: { hidden: boolean }) {
        if (hidden) throw never;
        return null;
      }
      function App() {
        const [hidden, setHiddenState] = useState(false);
        setHidden = setHiddenState;
        return (
          <Suspense fallback={<p>Loading</p>}>
            <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
              <Probe />
              <Suspender hidden={hidden} />
            </i18n.I18nProvider>
          </Suspense>
        );
      }
      container = document.createElement("div");
      document.body.append(container);
      const root = createRoot(container);
      await act(async () => root.render(<App />));
      expect(container.textContent).toBe("Hello Ada");

      let pending: Promise<void> | undefined;
      await act(async () => {
        pending = api!.setLanguage("ko");
        await Promise.resolve();
      });
      await act(async () => setHidden!(true));
      expect(container.textContent).toContain("Loading");
      // The boundary detached the provider's layout effects but did not
      // remove it.
      expect(events).toEqual(["attach", "detach"]);

      await act(async () => {
        release();
        await new Promise((resolve) => setTimeout(resolve, 10));
      });
      expect(persisted).toEqual([]);

      await act(async () => setHidden!(false));
      await act(async () => {
        await pending;
      });
      expect(events).toEqual(["attach", "detach", "attach"]);
      expect(container.textContent).toBe("안녕하세요 Ada");
      expect(api!.lang).toBe("ko");
      expect(api!.pendingLanguage).toBeNull();
      expect(document.documentElement.lang).toBe("ko");
      expect(localStorage.getItem("test.language")).toBe("ko");
      expect(persisted).toEqual(["ko"]);
      await act(async () => root.unmount());
    });
  });

  it("does not start a queued write when the provider is removed while the write waits", async () => {
    // The provider sets the document language right before it queues its
    // persistence write. A removal can land in any microtask between the
    // answer of the lifetime check and the start of the callback, so each run
    // moves the removal back by one microtask.
    const html = document.documentElement;
    let owner: object | null = html;
    while (owner && !Object.getOwnPropertyDescriptor(owner, "lang"))
      owner = Object.getPrototypeOf(owner);
    const descriptor = Object.getOwnPropertyDescriptor(owner!, "lang")!;
    let onApply: (() => void) | null = null;
    Object.defineProperty(html, "lang", {
      configurable: true,
      get: () => descriptor.get!.call(html),
      set: (value: string) => {
        descriptor.set!.call(html, value);
        const hook = onApply;
        onApply = null;
        hook?.();
      },
    });
    try {
      for (let hops = 0; hops < 8; hops++) {
        let removed = false;
        const startedAfterRemoval: boolean[] = [];
        const i18n = createI18n({
          registry,
          source,
          storageKey: "test.language",
          load: async () => korean,
          persistEffectiveLanguage: async () => {
            startedAfterRemoval.push(removed);
          },
        });
        let api: ReturnType<typeof i18n.useI18n> | undefined;
        function Probe() {
          api = i18n.useI18n();
          return null;
        }
        container = document.createElement("div");
        document.body.append(container);
        const root = createRoot(container);
        await act(async () => {
          root.render(
            <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
              <Probe />
            </i18n.I18nProvider>,
          );
        });
        onApply = () => {
          let step: Promise<void> = Promise.resolve();
          for (let hop = 0; hop < hops; hop++) step = step.then(() => {});
          void step.then(() => {
            act(() => root.unmount());
            removed = true;
          });
        };
        await act(() => api!.setLanguage("ko"));
        await new Promise((resolve) => setTimeout(resolve, 0));
        expect([hops, removed]).toEqual([hops, true]);
        expect(startedAfterRemoval.filter(Boolean)).toEqual([]);
        container.remove();
        localStorage.clear();
      }
    } finally {
      delete (html as { lang?: string }).lang;
    }
  });

  it("still applies a load in Strict Mode", async () => {
    const { i18n, persisted, release } = setupDeferred();
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return <p>{api.t("greeting", { name: "Ada" })}</p>;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <StrictMode>
          <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
            <Probe />
          </i18n.I18nProvider>
        </StrictMode>,
      );
    });
    let pending: Promise<void> | undefined;
    await act(async () => {
      pending = api!.setLanguage("ko");
      await Promise.resolve();
    });
    await act(async () => {
      release();
      await pending;
    });
    expect(container.textContent).toBe("안녕하세요 Ada");
    expect(document.documentElement.lang).toBe("ko");
    expect(localStorage.getItem("test.language")).toBe("ko");
    expect(persisted).toEqual(["ko"]);
    await act(async () => root.unmount());
  });

  it("passes an increasing generation with each explicit selection", async () => {
    const calls: Array<[string, number]> = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => {
        if (lang === "ko") return korean;
        if (lang === "fr") return { greeting: "Bonjour {name}" };
        throw new Error("missing catalog");
      },
      persistEffectiveLanguage: async (lang, generation) => {
        calls.push([lang, generation]);
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return null;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });
    await act(() => api!.setLanguage("ko"));
    await act(() => api!.setLanguage("fr"));
    await act(() => api!.setLanguage("ko"));
    expect(calls.map(([lang]) => lang)).toEqual(["ko", "fr", "ko"]);
    const generations = calls.map(([, generation]) => generation);
    expect(generations[0]).toBeGreaterThan(0);
    expect(generations[1]).toBeGreaterThan(generations[0]!);
    expect(generations[2]).toBeGreaterThan(generations[1]!);
    // One record keeps the language with its generation. The plain language
    // key mirrors it for readers that predate the record.
    expect(localStorage.getItem("test.language")).toBe("ko");
    expect(
      JSON.parse(localStorage.getItem("test.language.selection")!),
    ).toEqual({ lang: "ko", generation: generations[2] });
    await act(async () => root.unmount());
  });

  it("keeps a newer selection of another tab when a slower catalog load finishes", async () => {
    const persisted: Array<[string, number]> = [];
    let releaseKorean: (() => void) | undefined;
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => {
        if (lang === "ko") {
          await new Promise<void>((resolve) => {
            releaseKorean = resolve;
          });
          return korean;
        }
        return { greeting: "Bonjour {name}" };
      },
      persistEffectiveLanguage: async (lang, generation) => {
        persisted.push([lang, generation]);
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return null;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });

    let late: Promise<void> | undefined;
    await act(async () => {
      late = api!.setLanguage("ko");
      await Promise.resolve();
    });
    // Another tab selects French while the Korean catalog loads.
    const newer = { lang: "fr", generation: Date.now() + 10_000 };
    localStorage.setItem("test.language.selection", JSON.stringify(newer));
    localStorage.setItem("test.language", "fr");
    await act(async () => {
      releaseKorean!();
      await late;
    });

    expect(
      JSON.parse(localStorage.getItem("test.language.selection")!),
    ).toEqual(newer);
    expect(localStorage.getItem("test.language")).toBe("fr");
    // The persistence callback gets the newer selection, not Korean.
    expect(persisted).toEqual([["fr", newer.generation]]);
    await act(async () => root.unmount());
  });

  it("keeps the later choice of two tabs when the earlier choice finishes loading first", async () => {
    // Tab A chooses Korean, then tab B chooses French before Korean
    // finishes. The generation follows the time of the choice, not the time
    // that the load finishes, so French stays the last explicit choice.
    const persisted: Array<[string, string, number]> = [];
    const releases: Record<string, () => void> = {};
    const makeTab = (tab: string) =>
      createI18n({
        registry,
        source,
        storageKey: "test.language",
        load: async (lang) => {
          await new Promise<void>((resolve) => {
            releases[`${tab}:${lang}`] = resolve;
          });
          return lang === "ko" ? korean : { greeting: "Bonjour {name}" };
        },
        persistEffectiveLanguage: async (lang, generation) => {
          persisted.push([tab, lang, generation]);
        },
      });
    const tabs = [makeTab("a"), makeTab("b")];
    const apis: Array<ReturnType<(typeof tabs)[0]["useI18n"]> | undefined> = [];
    const roots: Array<ReturnType<typeof createRoot>> = [];
    const containers: HTMLElement[] = [];
    for (const [index, i18n] of tabs.entries()) {
      function Probe() {
        apis[index] = i18n.useI18n();
        return null;
      }
      const tabContainer = document.createElement("div");
      document.body.append(tabContainer);
      containers.push(tabContainer);
      const root = createRoot(tabContainer);
      roots.push(root);
      await act(async () => {
        root.render(
          <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
            <Probe />
          </i18n.I18nProvider>,
        );
      });
    }

    using now = rs.spyOn(Date, "now").mockReturnValue(1000);
    let korean$: Promise<void> | undefined;
    let french$: Promise<void> | undefined;
    await act(async () => {
      korean$ = apis[0]!.setLanguage("ko");
      await Promise.resolve();
    });
    now.mockReturnValue(2000);
    await act(async () => {
      french$ = apis[1]!.setLanguage("fr");
      await Promise.resolve();
    });
    // The earlier choice finishes first, then the later one.
    await act(async () => {
      releases["a:ko"]!();
      await korean$;
    });
    await act(async () => {
      releases["b:fr"]!();
      await french$;
    });

    expect(
      JSON.parse(localStorage.getItem("test.language.selection")!),
    ).toEqual({ lang: "fr", generation: 2000 });
    expect(localStorage.getItem("test.language")).toBe("fr");
    expect(persisted).toEqual([
      ["a", "ko", 1000],
      ["b", "fr", 2000],
    ]);

    // The reverse finishing order keeps French as well.
    persisted.length = 0;
    localStorage.clear();
    now.mockReturnValue(3000);
    await act(async () => {
      korean$ = apis[0]!.setLanguage("ko");
      await Promise.resolve();
    });
    now.mockReturnValue(4000);
    await act(async () => {
      french$ = apis[1]!.setLanguage("fr");
      await Promise.resolve();
    });
    await act(async () => {
      releases["b:fr"]!();
      await french$;
    });
    await act(async () => {
      releases["a:ko"]!();
      await korean$;
    });
    expect(
      JSON.parse(localStorage.getItem("test.language.selection")!),
    ).toEqual({ lang: "fr", generation: 4000 });
    expect(persisted).toEqual([
      ["b", "fr", 4000],
      ["a", "fr", 4000],
    ]);
    for (const root of roots) await act(async () => root.unmount());
    for (const c of containers) c.remove();
  });

  it("keeps the latest selection when two tabs write the worker in reverse order", async () => {
    // The worker preference applies a write only when its generation is not
    // older than the stored one, like the IndexedDB preference of an app.
    const worker = { lang: "", generation: -1 };
    const held: Array<() => void> = [];
    const catalogs = async (lang: string) => {
      if (lang === "ko") return korean;
      if (lang === "fr") return { greeting: "Bonjour {name}" };
      throw new Error("missing catalog");
    };
    function tab() {
      const i18n = createI18n({
        registry,
        source,
        storageKey: "test.language",
        load: catalogs,
        persistEffectiveLanguage: (lang, generation) =>
          new Promise<void>((resolve) => {
            held.push(() => {
              if (generation >= worker.generation) {
                worker.lang = lang;
                worker.generation = generation;
              }
              resolve();
            });
          }),
      });
      const tabApi: { current?: ReturnType<typeof i18n.useI18n> } = {};
      function Probe() {
        tabApi.current = i18n.useI18n();
        return null;
      }
      const host = document.createElement("div");
      document.body.append(host);
      const root = createRoot(host);
      return {
        api: tabApi,
        mount: () =>
          act(async () => {
            root.render(
              <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
                <Probe />
              </i18n.I18nProvider>,
            );
          }),
        unmount: async () => {
          await act(async () => root.unmount());
          host.remove();
        },
      };
    }
    const tabA = tab();
    const tabB = tab();
    await tabA.mount();
    await tabB.mount();

    // Tab A selects Korean, then tab B selects French. Both writes are held.
    let koreanA: Promise<void> | undefined;
    let frenchB: Promise<void> | undefined;
    await act(async () => {
      koreanA = tabA.api.current!.setLanguage("ko");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    await act(async () => {
      frenchB = tabB.api.current!.setLanguage("fr");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(held).toHaveLength(2);

    // The worker receives the writes in reverse order: French, then Korean.
    await act(async () => {
      held[1]!();
      await frenchB;
    });
    await act(async () => {
      held[0]!();
      await koreanA;
    });
    expect(localStorage.getItem("test.language")).toBe("fr");
    expect(worker.lang).toBe("fr");

    // Tab A selects Korean again; its write is the newest and applies.
    let koreanAgain: Promise<void> | undefined;
    await act(async () => {
      koreanAgain = tabA.api.current!.setLanguage("ko");
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    await act(async () => {
      held[2]!();
      await koreanAgain;
    });
    expect(worker.lang).toBe("ko");
    expect(localStorage.getItem("test.language")).toBe("ko");
    await tabA.unmount();
    await tabB.unmount();
  });

  it("lets a shared store select the latest language of equal generations", async () => {
    // The store reads the selection when it writes, like the IndexedDB
    // preference of an app inside its transaction.
    const worker = { lang: "", generation: -1 };
    const held: Array<() => void> = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async (lang) => (lang === "ko" ? korean : { greeting: "Bonjour" }),
      persistEffectiveLanguage: (_lang, _generation, latestSelection) =>
        new Promise<void>((resolve) => {
          held.push(() => {
            const selection = latestSelection();
            if (selection.generation >= worker.generation)
              Object.assign(worker, selection);
            resolve();
          });
        }),
    });
    // Two providers stand for two tabs that share `localStorage`.
    const tabs: Array<ReturnType<typeof i18n.useI18n>> = [];
    function Probe({ index }: { index: number }) {
      tabs[index] = i18n.useI18n();
      return null;
    }
    const roots = [0, 1].map(() => createRoot(document.createElement("div")));
    await act(async () => {
      roots.forEach((root, index) =>
        root.render(
          <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
            <Probe index={index} />
          </i18n.I18nProvider>,
        ),
      );
    });

    // Both tabs read the stored generation before either of them writes, in
    // the same millisecond.
    using _now = rs.spyOn(Date, "now").mockReturnValue(1000);
    const getItem = localStorage.getItem.bind(localStorage);
    using _getItem = rs
      .spyOn(localStorage, "getItem")
      .mockImplementation((key) =>
        key === "test.language.selection" && held.length < 2
          ? null
          : getItem(key),
      );

    const writes: Array<Promise<void>> = [];
    for (const [index, lang] of ["ko", "fr"].entries()) {
      await act(async () => {
        writes.push(tabs[index]!.setLanguage(lang));
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
    }
    expect(held).toHaveLength(2);
    expect(
      JSON.parse(localStorage.getItem("test.language.selection") ?? "null"),
    ).toMatchObject({ generation: 1000 });

    // The store receives French, then the earlier Korean write.
    await act(async () => {
      held[1]!();
      await writes[1];
    });
    await act(async () => {
      held[0]!();
      await writes[0];
    });
    expect(worker).toEqual({ lang: "fr", generation: 1000 });
    for (const root of roots) await act(async () => root.unmount());
  });

  it("reports a selection that another tab stores after the call", async () => {
    const reads: Array<() => unknown> = [];
    const { loadInitialLanguage } = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async () => korean,
      persistEffectiveLanguage: async (_lang, _generation, latestSelection) => {
        reads.push(latestSelection);
      },
    });

    await loadInitialLanguage(["ko"]);
    // Without a stored selection, the start keeps its own values.
    expect(reads[0]!()).toEqual({ lang: "ko", generation: 0 });
    localStorage.setItem("test.language.generation", "5");
    localStorage.setItem("test.language", "fr");
    expect(reads[0]!()).toEqual({ lang: "fr", generation: 5 });
  });

  it.each([
    ["record", "pt-BR", "pt-br"],
    ["record", "PT-BR", "pt-br"],
    ["record", "pt-br", "pt-br"],
    ["legacy value", "pt-BR", "pt-br"],
    ["record", "pt-PT", "en"],
  ])(
    "restores a saved %s %s as %s after the registry casing changes",
    async (form, saved, expected) => {
      const persisted: Array<[string, number, unknown]> = [];
      const loaded: string[] = [];
      const { loadInitialLanguage } = createI18n({
        registry: {
          sourceLang: "en",
          locales: [
            { lang: "en", label: "English" },
            { lang: "pt-br", label: "Português (Brasil)" },
          ],
        },
        source,
        storageKey: "test.language",
        load: async (lang) => {
          loaded.push(lang);
          return { greeting: "Olá {name}" };
        },
        persistEffectiveLanguage: async (lang, generation, latest) => {
          persisted.push([lang, generation, latest()]);
        },
      });
      if (form === "record")
        localStorage.setItem(
          "test.language.selection",
          JSON.stringify({ lang: saved, generation: 7 }),
        );
      else {
        localStorage.setItem("test.language", saved);
        localStorage.setItem("test.language.generation", "7");
      }

      const initial = await loadInitialLanguage(["en-US"]);
      // An unregistered saved language falls back to the browser languages.
      const generation = expected === "en" ? 0 : 7;
      expect(initial.lang).toBe(expected);
      expect(loaded).toEqual(expected === "en" ? [] : [expected]);
      expect(document.documentElement.lang).toBe(expected);
      expect(persisted).toEqual([
        [expected, generation, { lang: expected, generation }],
      ]);
    },
  );

  it("persists the generation observed before the catalog loads", async () => {
    const persisted: Array<[string, number]> = [];
    let release: (() => void) | undefined;
    const { loadInitialLanguage } = createI18n({
      registry,
      source,
      storageKey: "test.language",
      persistEffectiveLanguage: async (lang, generation) => {
        persisted.push([lang, generation]);
      },
      load: async () => {
        await new Promise<void>((resolve) => {
          release = resolve;
        });
        return korean;
      },
    });

    // A legacy value has no generation, so the start writes generation 0.
    localStorage.setItem("test.language", "ko");
    let starting = loadInitialLanguage(["en"]);
    release?.();
    await starting;
    expect(persisted).toEqual([["ko", 0]]);

    // An explicit selection keeps the generation observed at the start.
    persisted.length = 0;
    // A legacy numeric generation still loads.
    localStorage.setItem("test.language.generation", "7");
    starting = loadInitialLanguage(["en"]);
    release?.();
    await starting;
    expect(persisted).toEqual([["ko", 7]]);

    // A newer selection of another tab during the load carries its own
    // generation, not the one observed at the start.
    persisted.length = 0;
    starting = loadInitialLanguage(["en"]);
    localStorage.setItem("test.language", "fr");
    localStorage.setItem("test.language.generation", "9");
    release?.();
    await starting;
    expect(persisted).toEqual([["fr", 9]]);

    // Without a registered stored language, the browser language is not an
    // explicit selection, whatever generation the storage still holds.
    persisted.length = 0;
    localStorage.removeItem("test.language");
    localStorage.setItem("test.language.generation", "9");
    starting = loadInitialLanguage(["ko"]);
    release?.();
    await starting;
    expect(persisted).toEqual([["ko", 0]]);
  });

  describe("selection record", () => {
    const RECORD_KEY = "test.language.selection";
    const OLD_GENERATION = 1700000000000;
    const NEW_GENERATION = 1700000000001;
    const portuguese = { greeting: "Olá {name}" };

    /** Fake push worker that skips a write older than its stored generation. */
    function createWorker() {
      const worker = { lang: "", generation: -1 };
      return {
        worker,
        persist: async (lang: string, generation: number) => {
          if (generation >= worker.generation) {
            worker.lang = lang;
            worker.generation = generation;
          }
        },
      };
    }

    function create(
      persist: (lang: string, generation: number) => Promise<void>,
    ) {
      return createI18n({
        registry,
        source,
        storageKey: "test.language",
        load: async (lang) => {
          if (lang === "pt-BR") return portuguese;
          if (lang === "ko") return korean;
          throw new Error("missing catalog");
        },
        persistEffectiveLanguage: persist,
      });
    }

    async function mount(i18n: ReturnType<typeof create>) {
      let api: ReturnType<typeof i18n.useI18n> | undefined;
      function Probe() {
        api = i18n.useI18n();
        return null;
      }
      container = document.createElement("div");
      document.body.append(container);
      const root = createRoot(container);
      await act(async () => {
        root.render(
          <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
            <Probe />
          </i18n.I18nProvider>,
        );
      });
      return { api: () => api!, root };
    }

    it("keeps the previous pair and the new selection when the paired write fails", async () => {
      const { worker, persist } = createWorker();
      const i18n = create(persist);
      const previous = JSON.stringify({
        lang: "en",
        generation: OLD_GENERATION,
      });
      localStorage.setItem(RECORD_KEY, previous);
      localStorage.setItem("test.language", "en");
      // A quota that the new record exceeds by a few characters. The
      // previous record and the mirror fit.
      const realSetItem = localStorage.setItem.bind(localStorage);
      using setItem = rs
        .spyOn(localStorage, "setItem")
        .mockImplementation((key: string, value: string) => {
          if (value.length > previous.length) throw new Error("quota");
          realSetItem(key, value);
        });
      using now = rs.spyOn(Date, "now").mockReturnValue(NEW_GENERATION);
      const { api, root } = await mount(i18n);
      await act(() => api().setLanguage("pt-BR"));
      expect(setItem).toHaveBeenCalled();
      expect(now).toHaveBeenCalled();
      // The page and the push preference use the new selection.
      expect(api().lang).toBe("pt-BR");
      expect(document.documentElement.lang).toBe("pt-BR");
      expect(worker).toEqual({ lang: "pt-BR", generation: NEW_GENERATION });
      // The failed write leaves the previous pair as it was.
      expect(localStorage.getItem(RECORD_KEY)).toBe(previous);
      expect(localStorage.getItem("test.language")).toBe("en");

      // A fresh start from the previous pair cannot revert the push
      // preference, because its generation is older.
      const fresh = create(persist);
      const initial = await fresh.loadInitialLanguage(["fr"]);
      expect(initial.lang).toBe("en");
      expect(worker).toEqual({ lang: "pt-BR", generation: NEW_GENERATION });
      await act(async () => root.unmount());
    });

    it("starts and pushes the new pair after a complete paired write", async () => {
      const { worker, persist } = createWorker();
      const i18n = create(persist);
      localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "en", generation: OLD_GENERATION }),
      );
      localStorage.setItem("test.language", "en");
      using now = rs.spyOn(Date, "now").mockReturnValue(NEW_GENERATION);
      const { api, root } = await mount(i18n);
      await act(() => api().setLanguage("pt-BR"));
      expect(now).toHaveBeenCalled();
      expect(worker).toEqual({ lang: "pt-BR", generation: NEW_GENERATION });
      expect(JSON.parse(localStorage.getItem(RECORD_KEY)!)).toEqual({
        lang: "pt-BR",
        generation: NEW_GENERATION,
      });
      expect(localStorage.getItem("test.language")).toBe("pt-BR");

      const persisted: Array<[string, number]> = [];
      const fresh = create(async (lang, generation) => {
        persisted.push([lang, generation]);
      });
      expect((await fresh.loadInitialLanguage(["fr"])).lang).toBe("pt-BR");
      expect(persisted).toEqual([["pt-BR", NEW_GENERATION]]);
      await act(async () => root.unmount());
    });

    it("loads a plain language and a numeric generation of an earlier version", async () => {
      const persisted: Array<[string, number]> = [];
      const i18n = create(async (lang, generation) => {
        persisted.push([lang, generation]);
      });
      localStorage.setItem("test.language", "ko");
      expect((await i18n.loadInitialLanguage(["fr"])).lang).toBe("ko");
      localStorage.setItem("test.language.generation", "42");
      expect((await i18n.loadInitialLanguage(["fr"])).lang).toBe("ko");
      // An unreadable or incomplete record counts as absent.
      for (const record of [
        "not json",
        "null",
        JSON.stringify({ lang: "fr" }),
        JSON.stringify({ lang: "fr", generation: 0 }),
        JSON.stringify({ lang: "fr", generation: "5" }),
      ]) {
        localStorage.setItem(RECORD_KEY, record);
        expect((await i18n.loadInitialLanguage(["en"])).lang).toBe("ko");
      }
      expect(persisted).toEqual([
        ["ko", 0],
        ["ko", 42],
        ["ko", 42],
        ["ko", 42],
        ["ko", 42],
        ["ko", 42],
        ["ko", 42],
      ]);
      // A valid record wins over the legacy values.
      localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "pt-BR", generation: 50 }),
      );
      persisted.length = 0;
      expect((await i18n.loadInitialLanguage(["en"])).lang).toBe("pt-BR");
      expect(persisted).toEqual([["pt-BR", 50]]);
    });

    it("allocates a generation after the stored record and a legacy value", async () => {
      const calls: Array<[string, number]> = [];
      const i18n = create(async (lang, generation) => {
        calls.push([lang, generation]);
      });
      const future = Date.now() + 100_000;
      localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "en", generation: future }),
      );
      const { api, root } = await mount(i18n);
      await act(() => api().setLanguage("ko"));
      expect(calls).toEqual([["ko", future + 1]]);
      localStorage.removeItem(RECORD_KEY);
      localStorage.setItem("test.language.generation", String(future + 10));
      await act(() => api().setLanguage("pt-BR"));
      expect(calls.at(-1)).toEqual(["pt-BR", future + 11]);
      await act(async () => root.unmount());
    });

    describe("at the largest safe generation", () => {
      const MAX = Number.MAX_SAFE_INTEGER;

      /** Starts from the stored state, then makes the given selections. */
      async function selectAfterStart(selections: readonly string[]) {
        const { worker, persist } = createWorker();
        const i18n = create(persist);
        const initial = await i18n.loadInitialLanguage(["en"]);
        container = document.createElement("div");
        document.body.append(container);
        const root = createRoot(container);
        let api: ReturnType<typeof i18n.useI18n> | undefined;
        function Probe() {
          api = i18n.useI18n();
          return null;
        }
        await act(async () => {
          root.render(
            <i18n.I18nProvider initial={initial}>
              <Probe />
            </i18n.I18nProvider>,
          );
        });
        const startup = { ...worker };
        for (const lang of selections) await act(() => api!.setLanguage(lang));
        const result = { startup, worker, initial, lang: api!.lang };
        await act(async () => root.unmount());
        return result;
      }

      it("keeps the worker following selections after a stored record at the limit", async () => {
        localStorage.setItem(
          RECORD_KEY,
          JSON.stringify({ lang: "ko", generation: MAX }),
        );
        const result = await selectAfterStart(["pt-BR", "ko"]);
        expect(result.startup).toEqual({ lang: "ko", generation: MAX });
        expect(result.worker).toEqual({ lang: "ko", generation: MAX });
        expect(JSON.parse(localStorage.getItem(RECORD_KEY)!)).toEqual({
          lang: "ko",
          generation: MAX,
        });
      });

      it("follows each selection, not only the last one", async () => {
        localStorage.setItem(
          RECORD_KEY,
          JSON.stringify({ lang: "ko", generation: MAX }),
        );
        const result = await selectAfterStart(["pt-BR"]);
        expect(result.worker).toEqual({ lang: "pt-BR", generation: MAX });
        expect(result.lang).toBe("pt-BR");
        expect(JSON.parse(localStorage.getItem(RECORD_KEY)!)).toEqual({
          lang: "pt-BR",
          generation: MAX,
        });
      });

      it("keeps the worker following selections after a legacy generation at the limit", async () => {
        localStorage.setItem("test.language", "ko");
        localStorage.setItem("test.language.generation", String(MAX));
        const result = await selectAfterStart(["pt-BR"]);
        expect(result.startup).toEqual({ lang: "ko", generation: MAX });
        expect(result.worker).toEqual({ lang: "pt-BR", generation: MAX });
      });

      it("keeps the worker following a selection after the initial catalog failed", async () => {
        // "fr" is registered, but its catalog cannot load, so the page starts
        // in the source language.
        localStorage.setItem(
          RECORD_KEY,
          JSON.stringify({ lang: "fr", generation: MAX }),
        );
        const result = await selectAfterStart(["pt-BR"]);
        expect(result.initial.lang).toBe("en");
        expect(result.startup).toEqual({ lang: "en", generation: MAX });
        expect(result.worker).toEqual({ lang: "pt-BR", generation: MAX });
        expect(result.lang).toBe("pt-BR");
      });
    });

    it("pairs the language and generation of one startup read", async () => {
      // Another tab stores two selections while the catalog of the start
      // loads. The start must push one coherent pair, never the language of
      // one selection with the generation of the other.
      const persisted: Array<[string, number]> = [];
      let release: (() => void) | undefined;
      const i18n = createI18n({
        registry,
        source,
        storageKey: "test.language",
        load: async () => {
          await new Promise<void>((resolve) => {
            release = resolve;
          });
          return korean;
        },
        persistEffectiveLanguage: async (lang, generation) => {
          persisted.push([lang, generation]);
        },
      });
      localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "ko", generation: 1 }),
      );
      const starting = i18n.loadInitialLanguage(["en"]);
      localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "pt-BR", generation: 2 }),
      );
      localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "ko", generation: 3 }),
      );
      release?.();
      await starting;
      expect(persisted).toEqual([["ko", 3]]);
    });
  });

  it("uses the generation of its own call when the selection is not kept", async () => {
    const persisted: Array<[string, number]> = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async () => korean,
      persistEffectiveLanguage: async (lang, generation, latestSelection) => {
        persisted.push([lang, generation]);
        // The stored value of an earlier visit does not replace a selection
        // that this page could not keep.
        expect(latestSelection()).toEqual({ lang, generation });
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return null;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });
    localStorage.setItem("test.language", "fr");
    using setItem = rs.spyOn(localStorage, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    await act(() => api!.setLanguage("ko"));
    expect(setItem).toHaveBeenCalled();
    expect(persisted).toHaveLength(1);
    expect(persisted[0]![0]).toBe("ko");
    expect(persisted[0]![1]).toBeGreaterThan(0);
    await act(async () => root.unmount());
  });

  it("still applies a selection when reading localStorage throws", async () => {
    const persisted: Array<[string, number]> = [];
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: async () => korean,
      persistEffectiveLanguage: async (lang, generation) => {
        persisted.push([lang, generation]);
      },
    });
    let api: ReturnType<typeof i18n.useI18n> | undefined;
    function Probe() {
      api = i18n.useI18n();
      return null;
    }
    container = document.createElement("div");
    document.body.append(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
          <Probe />
        </i18n.I18nProvider>,
      );
    });
    // A browser that blocks persistent storage throws a SecurityError when
    // the `localStorage` property is read.
    using blocked = rs
      .spyOn(globalThis, "localStorage", "get")
      .mockImplementation(() => {
        throw new DOMException("blocked", "SecurityError");
      });
    await act(() => api!.setLanguage("ko"));
    expect(blocked).toHaveBeenCalled();
    expect(api!.lang).toBe("ko");
    expect(document.documentElement.lang).toBe("ko");
    expect(persisted).toHaveLength(1);
    expect(persisted[0]![0]).toBe("ko");
    await act(async () => root.unmount());
  });

  it("ignores a late failure of a superseded host language", async () => {
    using _error = rs.spyOn(console, "error").mockImplementation(() => {});
    const loads = new Map<string, (error: Error) => void>();
    const i18n = createI18n({
      registry,
      source,
      storageKey: "test.language",
      load: (lang) =>
        new Promise<never>((_resolve, reject) => loads.set(lang, reject)),
    });
    let failed: boolean | undefined;
    function Probe({ hostLang }: { hostLang: string }) {
      failed = useHostLanguage(i18n.useI18n(), hostLang).failed;
      return null;
    }
    container = document.createElement("div");
    const root = createRoot(container);
    const render = (hostLang: string) =>
      act(async () => {
        root.render(
          <i18n.I18nProvider initial={{ lang: "en", messages: source }}>
            <Probe hostLang={hostLang} />
          </i18n.I18nProvider>,
        );
      });
    await render("ko");
    await render("fr");
    await act(async () => loads.get("fr")!(new TypeError("Failed to fetch")));
    expect(failed).toBe(true);
    await act(async () => loads.get("ko")!(new TypeError("Failed to fetch")));
    expect(failed).toBe(true);
    await act(async () => root.unmount());
  });

  it("uses the source language outside a provider", () => {
    const { i18n } = setup();
    function Probe() {
      return <p>{i18n.useI18n().t("greeting", { name: "Ada" })}</p>;
    }
    container = document.createElement("div");
    const root = createRoot(container);
    act(() => root.render(<Probe />));
    expect(container.textContent).toBe("Hello Ada");
    act(() => root.unmount());
  });
});

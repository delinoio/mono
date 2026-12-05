// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  Fragment,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  type FormatValues,
  isRegistered,
  type Locale,
  type LocaleRegistry,
  matchLanguage,
  type Messages,
  type PluralBase,
  splitPlaceholders,
  Translator,
} from "./runtime.ts";

export interface I18nOptions<M extends Messages> {
  /** The app's `i18n/locales.json`. */
  readonly registry: LocaleRegistry;
  /** The source catalog, imported statically so it is always available. */
  readonly source: M;
  /**
   * Loads the catalog of a target language. Apps import each catalog
   * dynamically, so a page downloads only the selected language.
   */
  readonly load: (lang: string) => Promise<Messages>;
  /** The `localStorage` key that keeps an explicit language selection. */
  readonly storageKey: string;
  /** Optional persistence for consumers outside the page, including workers. */
  readonly persistEffectiveLanguage?: (lang: string) => Promise<void>;
}

/** The language state that the app loads before its first render. */
export interface InitialLanguage {
  readonly lang: string;
  readonly messages: Messages;
}

export interface I18n<K extends string> {
  /** The selected language. */
  readonly lang: string;
  /** The latest language selection while it loads or persists. */
  readonly pendingLanguage: string | null;
  /** The registered languages, in registry order. */
  readonly locales: readonly Locale[];
  /** True while a language selection loads or its persistence callback runs. */
  readonly switching: boolean;
  /** Loads and selects a language, and keeps the selection. */
  setLanguage(lang: string): Promise<void>;
  /** Returns the text of `key` with its placeholders replaced. */
  t(key: K, values?: FormatValues): string;
  /** Returns the text of the plural group `base` for `count`. */
  plural(base: PluralBase<K>, count: number, values?: FormatValues): string;
  /**
   * Returns the text of `key` with placeholders replaced by React nodes, for
   * sentences that contain links, code or emphasis. Translate the text of an
   * embedded element with a separate key.
   */
  rich(key: K, values: Readonly<Record<string, ReactNode>>): ReactNode;
}

function readStoredLanguage(storageKey: string): string | null {
  try {
    return globalThis.localStorage?.getItem(storageKey) ?? null;
  } catch {
    // Storage can be unavailable, for example in a private window.
    return null;
  }
}

/** Returns true when the selection is kept in `localStorage`. */
function storeLanguage(storageKey: string, lang: string): boolean {
  try {
    const storage = globalThis.localStorage;
    if (!storage) return false;
    storage.setItem(storageKey, lang);
    return true;
  } catch {
    // The selection still applies to this page; it is not kept.
    return false;
  }
}

function applyDocumentLanguage(lang: string) {
  if (typeof document !== "undefined") document.documentElement.lang = lang;
}

/**
 * Creates the language provider and hook of one app. Keys are typed by the
 * source catalog, so an unknown key fails the type check.
 */
export function createI18n<M extends Messages>(options: I18nOptions<M>) {
  type K = Extract<keyof M, string>;
  const { registry, source, load, storageKey, persistEffectiveLanguage } =
    options;

  function bind(
    current: InitialLanguage,
    pendingLanguage: string | null,
    setLanguage: (lang: string) => Promise<void>,
  ): I18n<K> {
    const translator = new Translator<K>(
      current.lang,
      current.messages,
      source,
    );
    return {
      lang: current.lang,
      locales: registry.locales,
      pendingLanguage,
      switching: pendingLanguage !== null,
      setLanguage,
      t: (key, values) => translator.t(key, values),
      plural: (base, count, values) => translator.plural(base, count, values),
      rich: (key, values) =>
        splitPlaceholders(translator.text(key)).map((part, index) =>
          index % 2 === 0 ? (
            part
          ) : (
            <Fragment key={index}>
              {Object.hasOwn(values, part) ? values[part] : `{${part}}`}
            </Fragment>
          ),
        ),
    };
  }

  // Outside a provider, for example in a unit test that renders one
  // component, components use the source language and cannot switch.
  const Context = createContext<I18n<K>>(
    bind({ lang: registry.sourceLang, messages: source }, null, async () => {
      throw new Error("Language selection requires I18nProvider.");
    }),
  );

  async function catalog(lang: string): Promise<Messages> {
    return lang === registry.sourceLang ? source : load(lang);
  }

  /**
   * Selects the stored language, otherwise the best match for the browser
   * languages, and loads its catalog. When the catalog cannot be loaded, the
   * source language is used.
   */
  async function loadInitialLanguage(
    requested: readonly string[] = typeof navigator === "undefined"
      ? []
      : navigator.languages,
  ): Promise<InitialLanguage> {
    const stored = readStoredLanguage(storageKey);
    const lang =
      stored && isRegistered(registry, stored)
        ? stored
        : matchLanguage(registry, requested);
    let current: InitialLanguage;
    try {
      current = { lang, messages: await catalog(lang) };
    } catch (error) {
      console.error("i18n_catalog_load_failed", { lang, error });
      current = { lang: registry.sourceLang, messages: source };
    }
    if (persistEffectiveLanguage) {
      // The catalog can load slowly. Another tab may store a newer explicit
      // selection meanwhile, and this start must not overwrite it in the
      // shared persistence, for example the push worker preference.
      const latestStored = readStoredLanguage(storageKey);
      const persisted =
        latestStored !== stored &&
        latestStored &&
        isRegistered(registry, latestStored)
          ? latestStored
          : current.lang;
      await persistEffectiveLanguage(persisted);
    }
    applyDocumentLanguage(current.lang);
    return current;
  }

  function I18nProvider({
    initial,
    children,
  }: {
    initial: InitialLanguage;
    children?: ReactNode;
  }) {
    const [current, setCurrent] = useState(initial);
    const [pendingLanguage, setPendingLanguage] = useState<string | null>(null);
    const latest = useRef(0);
    const mounted = useRef(false);
    useEffect(() => {
      // Set in the setup, not only initially, so React Strict Mode's
      // setup/cleanup/setup sequence leaves the provider mounted.
      mounted.current = true;
      return () => {
        // An unmounted provider must not write the shared storage or the
        // document language, and must not touch its replacement's state.
        // Invalidating the counter also drops every pending load.
        mounted.current = false;
        latest.current += 1;
      };
    }, []);
    // Persistence writes run one at a time in selection order, so a slow
    // earlier write cannot finish after a later one and leave the worker
    // with an outdated language.
    const persistQueue = useRef<Promise<void>>(Promise.resolve());

    const setLanguage = useCallback(async (lang: string) => {
      if (!isRegistered(registry, lang))
        throw new Error(`Unregistered language: ${lang}`);
      const request = ++latest.current;
      setPendingLanguage(lang);
      try {
        const messages = await catalog(lang);
        // A later selection wins over a slower earlier load.
        // The same check also drops the load of an unmounted provider. The
        // promise then resolves without throwing, because the caller did not
        // fail; its selection was superseded by the unmount.
        if (request !== latest.current || !mounted.current) return;
        const kept = storeLanguage(storageKey, lang);
        applyDocumentLanguage(lang);
        setCurrent({ lang, messages });
        if (persistEffectiveLanguage) {
          const persist = persistEffectiveLanguage;
          // An earlier failure belongs to its own caller and does not block
          // this write.
          const write = persistQueue.current
            .catch(() => {})
            .then(() => {
              // The queue can wait on a slow earlier write; an unmount in
              // the meantime cancels this write.
              if (request !== latest.current || !mounted.current) return;
              // A slow earlier write can delay this one while another tab
              // stores a newer explicit selection. Writing the captured
              // language then would overwrite it in the shared persistence,
              // for example the push worker preference, so the write re-reads
              // the shared storage like `loadInitialLanguage`. Without a kept
              // selection or a registered stored language, it writes the
              // language of this call.
              const stored = kept ? readStoredLanguage(storageKey) : null;
              return persist(
                stored && isRegistered(registry, stored) ? stored : lang,
              );
            });
          persistQueue.current = write;
          await write;
        }
      } finally {
        if (request === latest.current && mounted.current)
          setPendingLanguage(null);
      }
    }, []);

    const value = useMemo(
      () => bind(current, pendingLanguage, setLanguage),
      [current, pendingLanguage, setLanguage],
    );

    return <Context value={value}>{children}</Context>;
  }

  function useI18n(): I18n<K> {
    return useContext(Context);
  }

  return { I18nProvider, useI18n, loadInitialLanguage };
}

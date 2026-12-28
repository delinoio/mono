// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  Fragment,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  type FormatValues,
  hasOwnKey,
  isRegistered,
  type Locale,
  type LocaleRegistry,
  matchLanguage,
  type Messages,
  type PluralBase,
  splitPlaceholders,
  Translator,
} from "./runtime.ts";

/** A language to persist, with the generation that orders it. */
export interface LanguageSelection {
  readonly lang: string;
  readonly generation: number;
}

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
  /**
   * Optional persistence for consumers outside the page, including workers.
   * `generation` orders explicit selections across tabs: a larger value is a
   * later selection, and `0` means that no explicit selection was observed.
   * The shared store must skip a write whose generation is older than the
   * generation it already holds, because writes of different tabs can reach
   * it in any order.
   *
   * `latestSelection` reads the shared `localStorage` again and returns what
   * to persist at the time of its call. A generation alone does not order
   * every write: two tabs can read the same stored generation and create
   * equal ones. A store that all tabs share calls it inside the atomic step
   * that writes, and persists its result instead of `lang` and `generation`.
   */
  readonly persistEffectiveLanguage?: (
    lang: string,
    generation: number,
    latestSelection: () => LanguageSelection,
  ) => Promise<void>;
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

/** An explicit language selection and its generation, read together. */
interface StoredSelection {
  /** The stored language tag, or `null` when none is stored. */
  readonly lang: string | null;
  /** The stored generation, or `0` when it is missing or invalid. */
  readonly generation: number;
}

/**
 * The `localStorage` key of the authoritative selection record, a JSON
 * object `{"lang": ..., "generation": ...}`. One `setItem` call writes the
 * language and its generation together, so a failed write cannot leave the
 * language of one selection with the generation of another.
 */
function recordKeyOf(storageKey: string): string {
  return `${storageKey}.selection`;
}

/**
 * The `localStorage` key of the generation that app versions before the
 * selection record kept next to the plain language. It is read only when no
 * valid selection record exists.
 */
function legacyGenerationKeyOf(storageKey: string): string {
  return `${storageKey}.generation`;
}

function isGeneration(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

/**
 * Reads the stored selection in one pass. A valid selection record is
 * authoritative. Without one, the plain language under `storageKey` and the
 * numeric generation of an earlier app version still load; a missing or
 * invalid generation counts as `0`.
 */
function readStoredSelection(storageKey: string): StoredSelection {
  try {
    const storage = globalThis.localStorage;
    if (!storage) return { lang: null, generation: 0 };
    const raw = storage.getItem(recordKeyOf(storageKey));
    if (raw !== null) {
      try {
        const record: unknown = JSON.parse(raw);
        if (typeof record === "object" && record !== null) {
          const { lang, generation } = record as Record<string, unknown>;
          if (typeof lang === "string" && isGeneration(generation))
            return { lang, generation };
        }
      } catch {
        // An unreadable record counts as absent, and the legacy values apply.
      }
    }
    const lang = storage.getItem(storageKey);
    if (lang === null) return { lang: null, generation: 0 };
    const legacy = storage.getItem(legacyGenerationKeyOf(storageKey));
    const generation = legacy === null ? 0 : Number(legacy);
    return { lang, generation: isGeneration(generation) ? generation : 0 };
  } catch {
    // Storage can be unavailable, for example in a private window.
    return { lang: null, generation: 0 };
  }
}

/**
 * Returns a generation that is later than every stored one. The wall clock
 * keeps generations of different tabs ordered by time; the increment keeps
 * them strictly increasing when the clock does not advance or moves back.
 * A generation is a safe integer, because `isGeneration` rejects any other
 * value on the next read. A stored generation at the limit has no larger safe
 * successor, so the result saturates there. Equal generations are valid: a
 * shared store resolves them in write order through `latestSelection`.
 */
function nextGeneration(storageKey: string): number {
  return Math.min(
    Number.MAX_SAFE_INTEGER,
    Math.max(Date.now(), readStoredSelection(storageKey).generation + 1),
  );
}

/** Returns true when the selection is kept in `localStorage`. */
function storeSelection(
  storageKey: string,
  lang: string,
  generation: number,
): boolean {
  let storage: Storage | undefined;
  try {
    // Reading the `localStorage` property itself can throw a `SecurityError`
    // when the browser blocks persistent storage.
    storage = globalThis.localStorage;
    if (!storage) return false;
    // One write keeps the pair whole. When it fails, the previous record
    // stays as it was, and the selection still applies to this page.
    storage.setItem(
      recordKeyOf(storageKey),
      JSON.stringify({ lang, generation }),
    );
  } catch {
    return false;
  }
  try {
    // A compatibility mirror for app versions that read only the plain
    // language. The record stays authoritative if this write fails.
    storage.setItem(storageKey, lang);
  } catch {
    // Not needed to keep the selection.
  }
  return true;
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
              {hasOwnKey(values, part) ? values[part] : `{${part}}`}
            </Fragment>
          ),
        ),
    };
  }

  // Outside a provider, for example in a unit test that renders one
  // component, components use the source language and cannot switch.
  const outside = bind(
    { lang: registry.sourceLang, messages: source },
    null,
    async () => {
      throw new Error("Language selection requires I18nProvider.");
    },
  );
  const Context = createContext<I18n<K>>(outside);
  const LatestTranslateContext = createContext<I18n<K>["t"]>(outside.t);

  /**
   * Returns the registry spelling of a stored tag, or null when no registered
   * language has it. BCP 47 tags are case-insensitive, so a selection that an
   * earlier release stored in another casing names the same language.
   */
  function registeredSpelling(stored: string | null): string | null {
    const wanted = stored?.toLowerCase();
    return (
      registry.locales.find(({ lang }) => lang.toLowerCase() === wanted)
        ?.lang ?? null
    );
  }

  /** Returns the registered explicit selection of the shared storage. */
  function storedSelection(): LanguageSelection | null {
    const { lang, generation } = readStoredSelection(storageKey);
    const registered = registeredSpelling(lang);
    return registered === null ? null : { lang: registered, generation };
  }

  /** Calls the persistence callback with what `select` returns now. */
  function persistSelection(select: () => LanguageSelection): Promise<void> {
    const { lang, generation } = select();
    // Callers check that the app passed the callback.
    return persistEffectiveLanguage!(lang, generation, select);
  }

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
    // The language and its generation come from one read, so they always
    // belong to the same selection. Observed before the catalog loads: a
    // write that this start makes late must not claim a newer generation.
    const observed = readStoredSelection(storageKey);
    const stored = registeredSpelling(observed.lang);
    const observedGeneration = stored === null ? 0 : observed.generation;
    const lang = stored ?? matchLanguage(registry, requested);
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
      // Another tab can also store a selection after this check and before
      // the write reaches the shared persistence, so the persistence gets
      // the same check to repeat when it writes.
      await persistSelection(() => {
        const latestStored = storedSelection();
        return latestStored &&
          (latestStored.lang !== stored ||
            latestStored.generation !== observed.generation)
          ? latestStored
          : { lang: current.lang, generation: observedGeneration };
      });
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
    // Counts the selections that were applied. A selection whose catalog
    // fails to load never changes it, so a failed later attempt does not
    // cancel the queued write of the language that stayed applied.
    const applied = useRef(0);
    // The lifetime of this provider instance. React removes a provider's
    // DOM and runs its layout cleanup in the commit that removes it, but runs
    // its passive cleanup only later, and a catalog can resolve in between.
    // The layout effect therefore tells whether the provider is attached, and
    // the passive effect tells that it is gone. A Suspense boundary that hides
    // a shown subtree runs the layout cleanup but not the passive one, so a
    // detached provider is not gone yet: a selection that meets it waits
    // until the next layout setup (the subtree is revealed) or the passive
    // cleanup (the provider is removed), and then continues or is dropped.
    const lifetime = useRef({
      attached: false,
      gone: false,
      waiters: [] as Array<() => void>,
    });
    useLayoutEffect(() => {
      const state = lifetime.current;
      // Set in every setup, so a revealed subtree and React Strict Mode's
      // setup/cleanup/setup sequence leave the provider attached.
      state.attached = true;
      state.waiters.splice(0).forEach((wake) => wake());
      return () => {
        state.attached = false;
      };
    }, []);
    useEffect(() => {
      const state = lifetime.current;
      state.gone = false;
      return () => {
        // A removed provider must not write the shared storage or the
        // document language, and must not touch its replacement's state.
        // Invalidating the counter also drops every pending load.
        state.gone = true;
        latest.current += 1;
        state.waiters.splice(0).forEach((wake) => wake());
      };
    }, []);
    /**
     * Returns false when the provider is gone. It waits while the provider is
     * detached, because a hidden provider can still return and a removed one
     * only shows that after its passive cleanup.
     */
    const isLive = useCallback((): boolean | Promise<boolean> => {
      const state = lifetime.current;
      if (state.gone) return false;
      if (state.attached) return true;
      return new Promise<boolean>((resolve) => {
        state.waiters.push(() => resolve(isLive()));
      });
    }, []);
    // Persistence writes run one at a time in selection order, so a slow
    // earlier write cannot finish after a later one and leave the worker
    // with an outdated language.
    const persistQueue = useRef<Promise<void>>(Promise.resolve());

    const setLanguage = useCallback(
      async (lang: string) => {
        if (!isRegistered(registry, lang))
          throw new Error(`Unregistered language: ${lang}`);
        const request = ++latest.current;
        // The generation orders this explicit selection by the time that the
        // user chose, not by the time that its catalog finishes loading. Two
        // tabs with overlapping loads then keep the later choice, whichever
        // load finishes first.
        const generation = nextGeneration(storageKey);
        setPendingLanguage(lang);
        try {
          let messages: Messages;
          try {
            messages = await catalog(lang);
          } catch (error) {
            // The caller of an unmounted provider did not fail; the unmount
            // superseded its selection. A mounted failure still rejects.
            if (!(await isLive())) return;
            throw error;
          }
          // A later selection wins over a slower earlier load.
          // The same check also drops the load of an unmounted provider. The
          // promise then resolves without throwing, because the caller did not
          // fail; its selection was superseded by the unmount. The lifetime is
          // checked first, because the wait for a detached provider can end in
          // its removal, which invalidates the request.
          if (!(await isLive()) || request !== latest.current) return;
          // Another tab or provider stored an explicit selection that the
          // user chose after this one while the catalog loaded. The later
          // choice stays the stored one, so a late load does not overwrite
          // it. This page still shows `lang`, and the persistence callback
          // below receives the stored selection.
          const supersededByStored =
            readStoredSelection(storageKey).generation > generation;
          const kept =
            supersededByStored || storeSelection(storageKey, lang, generation);
          applyDocumentLanguage(lang);
          setCurrent({ lang, messages });
          const appliedToken = ++applied.current;
          if (persistEffectiveLanguage) {
            // An earlier failure belongs to its own caller and does not block
            // this write.
            const write = persistQueue.current
              .catch(() => {})
              .then(async () => {
                // The queue can wait on a slow earlier write; an unmount or a
                // newer applied selection in the meantime cancels this write.
                // A newer selection that is still loading or failed to load
                // does not. A removal can still wait for React's passive
                // cleanup, so a detached provider is awaited first.
                // The wait yields to other microtasks, so a removal can land
                // after `isLive` answered and before this code resumes. The
                // lifetime is checked again before the callback starts.
                if (
                  !(await isLive()) ||
                  lifetime.current.gone ||
                  appliedToken !== applied.current
                )
                  return;
                // A slow earlier write can delay this one while another tab
                // stores a newer explicit selection. Writing the captured
                // language then would overwrite it in the shared persistence,
                // for example the push worker preference, so the write re-reads
                // the shared storage like `loadInitialLanguage`, and lets the
                // shared persistence read it again when it writes. Without a
                // kept selection or a registered stored language, it writes the
                // language and generation of this call.
                return persistSelection(
                  () =>
                    (kept ? storedSelection() : null) ?? { lang, generation },
                );
              });
            persistQueue.current = write;
            await write;
          }
        } finally {
          if (request === latest.current && !lifetime.current.gone)
            setPendingLanguage(null);
        }
      },
      [isLive],
    );

    const value = useMemo(
      () => bind(current, pendingLanguage, setLanguage),
      [current, pendingLanguage, setLanguage],
    );

    const activeTranslate = useRef(value.t);
    // A layout effect runs in the commit that installs the new catalog,
    // before an event or a promise continuation can see the new language.
    useLayoutEffect(() => {
      activeTranslate.current = value.t;
    }, [value]);
    const latestTranslate = useCallback<I18n<K>["t"]>(
      (key, values) => activeTranslate.current(key, values),
      [],
    );

    return (
      <Context value={value}>
        <LatestTranslateContext value={latestTranslate}>
          {children}
        </LatestTranslateContext>
      </Context>
    );
  }

  function useI18n(): I18n<K> {
    return useContext(Context);
  }

  /**
   * Returns a stable `t` that uses the language selected when it is called,
   * not the language of the render that got it. Use it for text that an async
   * action shows after it awaits a request, because the user can switch the
   * language while the request is pending. The provider holds the translator,
   * so it also follows a switch after the caller unmounted. Outside a
   * provider it returns the source language.
   */
  function useLatestTranslate(): I18n<K>["t"] {
    return useContext(LatestTranslateContext);
  }

  return { I18nProvider, useI18n, useLatestTranslate, loadInitialLanguage };
}

/**
 * Follows the language of the page that embeds an app. When the catalog of
 * `hostLang` cannot load, the current language stays and `failed` is true
 * until `retry` or a later host language succeeds. The caller shows the
 * failure and keeps its page mounted: a failed download is not a reason to
 * end the session. See docs/packages-delino-i18n-foundation.md.
 */
export function useHostLanguage(
  { lang, setLanguage }: Pick<I18n<string>, "lang" | "setLanguage">,
  hostLang: string,
): { readonly failed: boolean; retry(): Promise<void> } {
  const [failedLang, setFailedLang] = useState<string>();
  // `setLanguage` also rejects a superseded load, and loads can fail in any
  // order. Only the failure of the latest attempt may be reported.
  const latestAttempt = useRef(0);
  const retry = useCallback(async () => {
    const attempt = ++latestAttempt.current;
    try {
      await setLanguage(hostLang);
    } catch (error) {
      console.error("host_language_load_failed", { lang: hostLang, error });
      if (attempt === latestAttempt.current) setFailedLang(hostLang);
    }
  }, [hostLang, setLanguage]);
  useEffect(() => {
    // A failure of an earlier attempt must not show while this one loads.
    setFailedLang(undefined);
    if (lang !== hostLang) void retry();
  }, [lang, hostLang, retry]);
  return { failed: failedLang === hostLang && lang !== hostLang, retry };
}

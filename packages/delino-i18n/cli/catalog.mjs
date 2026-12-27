// SPDX-License-Identifier: Apache-2.0
import { createHash, randomUUID } from "node:crypto";
import {
  lstat,
  mkdir,
  open,
  readFile,
  readdir,
  realpath,
  rename,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { dirname, isAbsolute, join, relative, sep } from "node:path";
import {
  containerKind,
  documentRoute,
  localizeLinks,
  translationSource,
  validateDocumentLinks,
  validateTranslation,
} from "./markdown-translation.mjs";
import { glossaryViolations } from "./glossary.mjs";

export { documentRoute, localizeLinks, validateTranslation };

const sha256 = (text) => createHash("sha256").update(text).digest("hex");
const normalizeLineEndings = (text) => text.replace(/\r\n/gu, "\n");

export const fingerprint = (text) =>
  sha256(
    normalizeLineEndings(text)
      .replace(/^(?:[ \t]*\n)+/u, "")
      .trimEnd(),
  );

function unitFingerprint({ text, markdown }) {
  return markdown ? fingerprint(text) : sha256(text);
}

export const json = async (path) => JSON.parse(await readFile(path, "utf8"));
export async function optionalJson(path, fallback = {}) {
  try {
    return await json(path);
  } catch (error) {
    if (error.code === "ENOENT") return fallback;
    throw error;
  }
}

// Reads an optional JSON file that must hold a plain object; absent files yield {}.
async function optionalMapping(path) {
  const value = await optionalJson(path);
  if (containerKind(value) !== "mapping")
    throw new Error(`${path}: expected a JSON object.`);
  return value;
}
function assertStateEntries(path, lang, entries) {
  if (containerKind(entries) !== "mapping")
    throw new Error(`${path}: state for ${lang} must be a JSON object.`);
  for (const [id, fingerprint] of Object.entries(entries)) {
    if (typeof fingerprint !== "string")
      throw new Error(
        `${path}: fingerprint for ${lang}/${id} must be a string.`,
      );
  }
}

const STATE_FILE = "i18n/state.json";
const STATE_DIRECTORY = "i18n/state";

/**
 * Reads the fingerprints of one app. An app keeps them in `i18n/state.json`,
 * or in one `i18n/state/<lang>.json` per language when that directory exists.
 * A large catalog needs the second layout, because one file for every language
 * would exceed the repository limit for files without Git LFS.
 */
async function loadState(root) {
  const file = join(root, STATE_FILE);
  const directory = join(root, STATE_DIRECTORY);
  const exists = (path) =>
    lstat(path).then(
      () => true,
      (error) => {
        if (error.code === "ENOENT") return false;
        throw error;
      },
    );
  if (!(await exists(directory))) {
    const state = await optionalMapping(file);
    for (const [lang, entries] of Object.entries(state))
      assertStateEntries(file, lang, entries);
    return { state, splitState: false };
  }
  if (await exists(file))
    throw new Error(
      `Keep the translation state in ${STATE_FILE} or in ${STATE_DIRECTORY}/, not in both.`,
    );
  const state = {};
  for (const name of await files(directory)) {
    // Skip what an interrupted write can leave beside the state files.
    if (name.endsWith(".tmp")) continue;
    const lang = /^([^/]+)\.json$/u.exec(name)?.[1];
    if (lang === undefined)
      throw new Error(`Unexpected file in ${STATE_DIRECTORY}/: ${name}`);
    const path = join(directory, name);
    const entries = await json(path);
    assertStateEntries(path, lang, entries);
    state[lang] = entries;
  }
  return { state, splitState: true };
}

/** Saves the fingerprints after a change to those of `lang`. */
async function saveState({ root, state, splitState }, lang) {
  if (splitState)
    await writeJson(join(root, STATE_DIRECTORY, `${lang}.json`), state[lang]);
  else await writeJson(join(root, STATE_FILE), state);
}
export async function writeJson(path, data) {
  await mkdir(dirname(path), { recursive: true });
  const contents = `${JSON.stringify(data, null, 2)}\n`;
  const previous = await stat(path).catch((error) => {
    if (error.code !== "ENOENT") throw error;
  });
  const temporary = `${path}.${randomUUID()}.tmp`;
  const file = await open(temporary, "wx", previous ? 0o600 : 0o666);
  try {
    try {
      await file.writeFile(contents);
      if (previous) await file.chmod(previous.mode & 0o777);
    } finally {
      await file.close();
    }
    await rename(temporary, path);
  } finally {
    await rm(temporary, { force: true });
  }
}

export async function files(directory) {
  try {
    // readdir follows a link at the directory itself, so check the requested
    // directory too. Its descendants are checked as entries below.
    if ((await lstat(directory)).isSymbolicLink())
      throw new Error("Translation inputs must not be symbolic links.");
    const entries = await readdir(directory, { withFileTypes: true });
    const nested = await Promise.all(
      entries.map(async (entry) => {
        if (entry.isSymbolicLink())
          throw new Error("Translation inputs must not be symbolic links.");
        return entry.isDirectory()
          ? (await files(join(directory, entry.name))).map(
              (path) => `${entry.name}/${path}`,
            )
          : [entry.name];
      }),
    );
    return nested.flat().sort();
  } catch (error) {
    if (error.code === "ENOENT") return [];
    throw error;
  }
}

// A registry tag names catalog files, document directories and route segments,
// so it can hold only the ASCII letters, digits and hyphens of BCP 47. This is
// the path-safety check; Intl.getCanonicalLocales decides if the syntax is valid.
const PATH_SAFE_TAG = /^[A-Za-z0-9-]+$/u;

export async function loadProject(root) {
  const registry = await json(join(root, "i18n/locales.json"));
  const { sourceLang, locales, context } = registry;
  if (sourceLang !== "en")
    throw new Error("Registry source language must be en.");
  if (context !== undefined && (typeof context !== "string" || !context.trim()))
    throw new Error("Registry context must be a nonempty string.");
  if (
    !Array.isArray(locales) ||
    !locales.length ||
    !locales.some((locale) => locale.lang === sourceLang)
  )
    throw new Error("Invalid source language registry.");
  const seen = new Set();
  for (const locale of locales) {
    if (
      typeof locale.lang !== "string" ||
      !PATH_SAFE_TAG.test(locale.lang) ||
      !locale.label?.trim()
    )
      throw new Error("Invalid or duplicate language registry entry.");
    let canonical;
    try {
      [canonical] = Intl.getCanonicalLocales(locale.lang);
    } catch {
      throw new Error(`Invalid language tag in registry: ${locale.lang}`);
    }
    // Language tags are case-insensitive (BCP 47), so tags such as pt-BR and
    // pt-br select the same language. Compare canonical forms; paths and
    // language selection keep the spelling written in the registry.
    if (seen.has(canonical))
      throw new Error("Invalid or duplicate language registry entry.");
    seen.add(canonical);
  }
  const messages = await json(join(root, `i18n/messages/${sourceLang}.json`));
  if (
    !messages ||
    Array.isArray(messages) ||
    typeof messages !== "object" ||
    !Object.keys(messages).length
  )
    throw new Error("Source catalog must be a nonempty object.");
  const units = Object.entries(messages).map(([key, text]) => {
    if (
      !/^[A-Za-z][\w.]*$/u.test(key) ||
      typeof text !== "string" ||
      !text.trim()
    )
      throw new Error(
        "Source catalog must contain stable keys and nonempty string values.",
      );
    return { id: `messages/${key}`, key, text, markdown: false };
  });
  for (const { key } of units) {
    const pluralForm = /^(.+)\.(?:zero|one|two|few|many)$/u.exec(key);
    if (!pluralForm) continue;
    const [, base] = pluralForm;
    const fallback = `${base}.other`;
    if (!Object.hasOwn(messages, fallback))
      throw new Error(`Source plural group "${base}" requires "${fallback}".`);
  }
  for (const path of await files(join(root, "docs", sourceLang))) {
    if (path.endsWith(".mdx"))
      throw new Error(
        "Automated documentation translation accepts .md pages only; MDX needs an explicit translation contract.",
      );
    if (!path.endsWith(".md")) continue;
    units.push({
      id: `docs/${path}`,
      path,
      text: await readFile(join(root, "docs", sourceLang, path), "utf8"),
      markdown: true,
    });
  }
  const policy = registry.sourceOnly ?? {};
  if (
    !policy ||
    typeof policy !== "object" ||
    Array.isArray(policy) ||
    Object.keys(policy).some(
      (key) => !["pages", "messages", "sections"].includes(key),
    )
  )
    throw new Error("Invalid source-only registry.");
  for (const [kind, markdown] of [
    ["pages", true],
    ["messages", false],
  ]) {
    const entries = policy[kind] ?? [];
    if (!Array.isArray(entries) || new Set(entries).size !== entries.length)
      throw new Error(`Invalid source-only ${kind}.`);
    for (const entry of entries) {
      const unit = units.find(
        (unit) =>
          unit.markdown === markdown &&
          (markdown ? unit.path : unit.key) === entry,
      );
      if (!unit || typeof entry !== "string")
        throw new Error(`Unknown source-only ${kind}: ${entry}`);
      unit.sourceOnly = true;
    }
  }
  const sections = policy.sections ?? {};
  if (!sections || typeof sections !== "object" || Array.isArray(sections))
    throw new Error("Invalid source-only sections.");
  for (const [path, ids] of Object.entries(sections)) {
    if (
      !units.some((unit) => unit.path === path && !unit.sourceOnly) ||
      !Array.isArray(ids) ||
      !ids.length ||
      ids.some(
        (id) => typeof id !== "string" || !/^[a-z][a-z0-9-]*$/u.test(id),
      ) ||
      new Set(ids).size !== ids.length
    )
      throw new Error(`Invalid source-only sections: ${path}`);
  }
  for (const unit of units.filter((unit) => unit.markdown)) {
    if (!unit.text.trim()) throw new Error(`Empty source page: ${unit.path}`);
    unit.originalText = unit.text;
    unit.text = translationSource(
      unit.text,
      sections[unit.path] ?? [],
      unit.path,
    );
  }
  const routes = new Set();
  const preservedRoutes = new Set();
  // Source page that owns each route, to name it when a generated page collides.
  const sourcePages = new Map();
  for (const unit of units.filter((unit) => unit.markdown)) {
    const route = documentRoute(unit.path);
    if (routes.has(route))
      throw new Error(`Duplicate document route: ${route}`);
    routes.add(route);
    sourcePages.set(route, unit.path);
    if (unit.sourceOnly) preservedRoutes.add(route);
  }
  for (const locale of locales.filter(({ lang }) => lang !== sourceLang)) {
    for (const unit of units.filter(
      (unit) => unit.markdown && !unit.sourceOnly,
    )) {
      const route = documentRoute(`${locale.lang}/${unit.path}`);
      // A source page under a locale prefix (for example `ko/index.md`) would
      // otherwise merge silently with the generated page of that locale.
      if (sourcePages.has(route))
        throw new Error(
          `Duplicate document route: ${route} (source page docs/${sourceLang}/${sourcePages.get(route)}, generated page docs/${locale.lang}/${unit.path})`,
        );
      routes.add(route);
      preservedRoutes.add(route);
    }
  }
  // Validate the complete route set when opting into mixed language coverage.
  // This also rejects an explicit localized link to a source-only page.
  if (registry.sourceOnly) {
    for (const unit of units.filter((unit) => unit.markdown))
      validateDocumentLinks(unit.originalText, routes, unit.path);
  }
  const { state, splitState } = await loadState(root);
  return {
    root,
    sourceLang,
    context,
    locales,
    units,
    state,
    splitState,
    preservedRoutes,
    routes,
    validateRoutes: Boolean(registry.sourceOnly),
  };
}

async function output(project, locale) {
  const messages = await optionalMapping(
    join(project.root, `i18n/messages/${locale.lang}.json`),
  );
  const values = {};
  for (const unit of project.units) {
    if (!unit.markdown) {
      values[unit.id] = messages[unit.key];
      continue;
    }
    try {
      values[unit.id] = await readFile(
        join(project.root, "docs", locale.lang, unit.path),
        "utf8",
      );
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
  }
  return { messages, values };
}

/**
 * Reports pending and obsolete translations. An omitted `lang` inspects every
 * non-source locale. A target language reads only that locale's catalog and
 * files, so a malformed catalog of another locale cannot block a targeted run.
 * State entries for unregistered locales are always reported.
 */
export async function inspect(project, lang) {
  const obsolete = [];
  const pending = [];
  const registered = new Set(project.locales.map(({ lang }) => lang));
  for (const lang of Object.keys(project.state)) {
    if (!registered.has(lang))
      obsolete.push(
        `${lang}: obsolete translation state in ${
          project.splitState
            ? `${STATE_DIRECTORY}/${lang}.json. Remove this file`
            : `${STATE_FILE}. Remove this locale entry`
        } explicitly.`,
      );
  }
  const issues = [...obsolete];
  for (const locale of project.locales.filter(
    (locale) =>
      locale.lang !== project.sourceLang &&
      (lang === undefined || locale.lang === lang),
  )) {
    const { messages, values } = await output(project, locale);
    const known = new Set(
      project.units.filter((unit) => !unit.sourceOnly).map((unit) => unit.id),
    );
    const extra = [
      ...Object.keys(messages).map((key) => `messages/${key}`),
      ...(await files(join(project.root, "docs", locale.lang)))
        .filter((path) => /\.mdx?$/u.test(path))
        .map((path) => `docs/${path}`),
      ...Object.keys(project.state[locale.lang] ?? {}),
    ].filter((id) => !known.has(id));
    for (const id of new Set(extra)) {
      const issue = `${locale.lang}: obsolete translation ${id}; remove it and its state entry explicitly.`;
      obsolete.push(issue);
      issues.push(issue);
    }
    for (const unit of project.units.filter((unit) => !unit.sourceOnly)) {
      const value = values[unit.id];
      let invalid;
      try {
        if (
          unit.markdown &&
          project.validateRoutes &&
          typeof value === "string"
        )
          validateDocumentLinks(
            value,
            project.routes,
            `${locale.lang}/${unit.path}`,
          );
        validateTranslation(
          unit.markdown
            ? localizeLinks(
                unit.text,
                locale.lang,
                project.sourceLang,
                project.preservedRoutes,
              )
            : unit.text,
          value,
          unit.markdown,
        );
      } catch (error) {
        invalid = error.message;
      }
      if (
        invalid ||
        project.state[locale.lang]?.[unit.id] !== unitFingerprint(unit)
      ) {
        pending.push({ locale, unit });
        issues.push(
          `${locale.lang}: ${unit.id}: ${invalid ?? "source changed or translation is untracked"}`,
        );
      }
      if (typeof value === "string")
        for (const { en, word, preferred } of glossaryViolations(
          unit.text,
          value,
          locale.lang,
          { markdown: unit.markdown },
        ))
          issues.push(
            `${locale.lang}: ${unit.id}: uses "${word}" for "${en}"; the glossary word is "${preferred}".`,
          );
    }
  }
  return { issues, obsolete, pending };
}

/** The default and maximum number of concurrent requests per app. */
export const DEFAULT_CONCURRENCY = 2;
export const MAX_CONCURRENCY = 8;

/** Reads a request concurrency from text, for example an environment value. */
export function parseConcurrency(text) {
  if (text === undefined || text === "") return DEFAULT_CONCURRENCY;
  const value = Number(text);
  if (!Number.isInteger(value) || value < 1 || value > MAX_CONCURRENCY)
    throw new Error(
      `DELINO_TRANSLATION_CONCURRENCY must be an integer from 1 to ${MAX_CONCURRENCY}.`,
    );
  return value;
}

// A link above the locale directories, such as a linked `docs/`, passes the
// input checks. Resolve the nearest existing part of a generated output path, so
// that nothing is created or replaced outside the app. `output` names the kind
// of path in the error.
async function assertInsideApp(appRoot, path, output) {
  let existing = path;
  let resolved;
  while (resolved === undefined) {
    try {
      resolved = await realpath(existing);
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
      existing = dirname(existing);
    }
  }
  const inside = relative(appRoot, resolved);
  if (inside === ".." || inside.startsWith(`..${sep}`) || isAbsolute(inside))
    throw new Error(
      `Generated ${output} ${path} resolves outside the app, to ${resolved}. Replace the symbolic link in that path with a regular directory.`,
    );
}

export async function generate(
  project,
  translate,
  lang,
  concurrency = DEFAULT_CONCURRENCY,
) {
  // A lock inside the app protects catalogs and state while other apps translate.
  // It lives next to the files it guards, so processes with different TMPDIR,
  // TMP or TEMP values still exclude each other.
  const lock = join(await realpath(project.root), "i18n/.translation.lock");
  try {
    await mkdir(lock);
  } catch (error) {
    if (error.code === "EEXIST")
      throw new Error(
        `Translation generation is already running for this app. If it stopped unexpectedly, remove ${lock} and retry.`,
      );
    throw error;
  }
  try {
    // Reload after acquiring the lock; callers may have inspected an older state.
    return await generateProject(
      await loadProject(project.root),
      translate,
      lang,
      concurrency,
    );
  } finally {
    await rm(lock, { recursive: true, force: true });
  }
}

async function generateProject(project, translate, lang, concurrency) {
  // Only an omitted target selects every locale; null and "" are unknown languages.
  if (
    lang !== undefined &&
    !project.locales.some(
      (locale) => locale.lang === lang && lang !== project.sourceLang,
    )
  )
    throw new Error("Unknown target language.");
  const { obsolete, pending } = await inspect(project, lang);
  if (obsolete.length) throw new Error(obsolete.join("\n"));
  // Check every output before the first request and the first write.
  const appRoot = await realpath(project.root);
  // Every saved batch writes a message catalog, also a batch of pages.
  // `writeJson` renames a new file into the catalog directory, so that
  // directory decides where each catalog lands.
  if (pending.length)
    await assertInsideApp(
      appRoot,
      join(project.root, "i18n/messages"),
      "message catalog directory",
    );
  for (const { locale, unit } of pending) {
    if (unit.markdown)
      await assertInsideApp(
        appRoot,
        join(project.root, "docs", locale.lang, unit.path),
        "page",
      );
  }
  let count = 0;
  for (const locale of project.locales.filter(
    (locale) =>
      locale.lang !== project.sourceLang &&
      (lang === undefined || locale.lang === lang),
  )) {
    const needed = pending
      .filter((item) => item.locale.lang === locale.lang)
      .map((item) => item.unit);
    if (!needed.length) continue;
    const { messages } = await output(project, locale);
    // Bound each request: one message batch or one Markdown page. Resume completed batches on rerun.
    const messageUnits = needed.filter((unit) => !unit.markdown);
    const batches = [];
    for (let index = 0; index < messageUnits.length; index += 40)
      batches.push(messageUnits.slice(index, index + 40));
    batches.push(
      ...needed.filter((unit) => unit.markdown).map((unit) => [unit]),
    );
    for (let index = 0; index < batches.length; index += concurrency) {
      // Drain each bounded group before writing. Successful peers remain resumable
      // even when another request fails; do not start the next group on failure.
      const group = batches.slice(index, index + concurrency);
      const results = await Promise.allSettled(
        group.map(async (batch) => {
          const input = Object.fromEntries(
            batch.map((unit) => [unit.id, unit.text]),
          );
          const result = await translate(locale, input);
          if (
            !result ||
            Array.isArray(result) ||
            typeof result !== "object" ||
            JSON.stringify(Object.keys(result).sort()) !==
              JSON.stringify(Object.keys(input).sort())
          )
            throw new Error(
              "Translation response keys did not match the requested units.",
            );
          for (const unit of batch)
            validateTranslation(unit.text, result[unit.id], unit.markdown);
          return result;
        }),
      );
      for (const [offset, batch] of group.entries()) {
        if (results[offset].status === "rejected") continue;
        const result = results[offset].value;
        for (const unit of batch) {
          if (unit.markdown) {
            const text = localizeLinks(
              result[unit.id],
              locale.lang,
              project.sourceLang,
              project.preservedRoutes,
            );
            const path = join(project.root, "docs", locale.lang, unit.path);
            await mkdir(dirname(path), { recursive: true });
            await writeFile(path, text.endsWith("\n") ? text : `${text}\n`);
          } else {
            messages[unit.key] = result[unit.id];
          }
          project.state[locale.lang] ??= {};
          project.state[locale.lang][unit.id] = unitFingerprint(unit);
        }
        await writeJson(
          join(project.root, `i18n/messages/${locale.lang}.json`),
          messages,
        );
        await saveState(project, locale.lang);
        count += batch.length;
        console.log(
          JSON.stringify({
            event: "translations_updated",
            language: locale.lang,
            units: batch.length,
          }),
        );
      }
      const failure = results.find((result) => result.status === "rejected");
      if (failure) throw failure.reason;
    }
  }
  return count;
}

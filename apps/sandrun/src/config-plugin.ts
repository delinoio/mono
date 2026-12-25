// SPDX-License-Identifier: Apache-2.0
import {
  loadEnv,
  logger,
  type RsbuildPlugin,
  type WatchFiles,
} from "@rsbuild/core";
import {
  type ConsoleBuildEnv,
  normalizeMockFlag,
  readConsoleConfig,
} from "./config.ts";

/**
 * The public settings that Rsbuild inlines from the process environment and
 * `.env` files, except for the mock flag, which the plugin always inlines.
 */
const EXPLICIT_PUBLIC_SETTINGS = [
  "PUBLIC_API_ORIGIN",
  "PUBLIC_LOGTO_ENDPOINT",
  "PUBLIC_LOGTO_APP_ID",
  "PUBLIC_LOGTO_SCOPES",
] as const satisfies readonly (keyof ConsoleBuildEnv)[];

type ExplicitPublicSetting = (typeof EXPLICIT_PUBLIC_SETTINGS)[number];

/**
 * The nonempty values that the process inherited from the shell or Infisical,
 * by the process environment object that holds them. A watched dev restart
 * evaluates the config again inside the same process, so the store lives on
 * `globalThis`, in case the config loader evaluates this module again too.
 */
const INHERITED_STORE = Symbol.for("sandrun.console-config.inherited-settings");

/**
 * What the plugin remembers about one process environment object across
 * restarts. `inherited` holds the nonempty values that the process supplied.
 * `fromFile` holds the values that the plugin itself wrote for a setting that
 * a `.env` file supplies; Rsbuild's cleanup leaves such a value in the process
 * when it differs from what Rsbuild parsed, and the next start would otherwise
 * read that leftover as an inherited value.
 */
interface RestartMemory {
  inherited: Map<ExplicitPublicSetting, string>;
  fromFile: Map<ExplicitPublicSetting, string>;
}
type InheritedStore = WeakMap<object, RestartMemory>;

function restartMemoryOf(env: ConsoleBuildEnv) {
  const holder = globalThis as { [INHERITED_STORE]?: InheritedStore };
  const store = (holder[INHERITED_STORE] ??= new WeakMap());
  let memory = store.get(env);
  if (memory === undefined) {
    memory = { inherited: new Map(), fromFile: new Map() };
    store.set(env, memory);
  }
  return memory;
}

/**
 * Reads what the `.env` files declare, expanded as Rsbuild expands them
 * (`$NAME` and `${NAME}` take the process value first) against `processEnv`,
 * which this call owns and may change. It uses the same default mode and
 * directory as the Rsbuild CLI without `--env-mode` and `--env-dir`, which the
 * package scripts do not use. It returns the parsed values and the files that
 * it read.
 */
function readDotenv(rootPath: string, processEnv: Record<string, string>) {
  const { parsed, filePaths } = loadEnv({
    cwd: rootPath,
    mode: process.env.NODE_ENV || "",
    processEnv,
  });
  return { parsed, filePaths };
}

/**
 * Whether Rsbuild loaded these `.env` files for this run. When it loads them
 * it registers them as restart watch files, and `--no-env` (or
 * `loadEnv: false`) registers nothing. The plugin API has no direct signal.
 */
function isLoadedByRsbuild(
  watchFiles: WatchFiles | WatchFiles[] | undefined,
  filePaths: string[],
) {
  const watched = new Set(
    [watchFiles ?? []]
      .flat()
      .filter((entry) => entry.type === "restart")
      .flatMap((entry) => [entry.paths].flat()),
  );
  return filePaths.length > 0 && filePaths.every((path) => watched.has(path));
}

/** The string values of the process environment that match `include`. */
function stringValuesOf(
  env: ConsoleBuildEnv,
  include: (name: string) => boolean,
) {
  const values: Record<string, string> = {};
  for (const [name, value] of Object.entries(env)) {
    if (typeof value === "string" && include(name)) values[name] = value;
  }
  return values;
}

const isExplicitSetting = (name: string) =>
  (EXPLICIT_PUBLIC_SETTINGS as readonly string[]).includes(name);

/**
 * Keeps the nonempty process values of the explicit settings across a watched
 * in-process dev restart and returns the settings whose value it changed, with
 * the value that Rsbuild loaded.
 *
 * Workaround: before a restart, Rsbuild deletes every `process.env` key whose
 * value equals the parsed `.env` value. When a `.env` file declares a setting
 * that the process inherited, the parsed map holds the inherited winner, so
 * the restart loses it and inlines the file value. A value is inherited when
 * it is nonempty and differs from what the file expands to for that name. A
 * value that comes from the file keeps following later file edits. An
 * inherited value that equals the file value cannot be told apart and follows
 * the file after a restart.
 *
 * A file value can reference another explicit setting (`PUBLIC_LOGTO_ENDPOINT=
 * $PUBLIC_API_ORIGIN`), and Rsbuild expands it against the process, so the
 * result depends on which settings are inherited. Two steps account for this.
 * First, each setting is compared with the file expansion in a scratch
 * environment that holds the other settings as Rsbuild loaded them, so a value
 * that only reflects an inherited reference is not taken for an inherited
 * value. Second, after the inherited values are known, every file-supplied
 * setting is expanded again against them, so a restart gives the same values
 * as the first start. This follows references between the explicit settings
 * and to other variables; it does not model every `dotenv-expand` form
 * (for example a reference to a variable that a later line defines).
 *
 * The workaround applies only when Rsbuild loaded the `.env` files for this
 * run. With `--no-env` the files are not read into the settings.
 *
 * Rsbuild's cleanup keeps a value that differs from what it parsed, so a value
 * that this function wrote for a file-supplied setting stays in the process
 * after a restart. The next start would read it as inherited and ignore later
 * file edits; the plugin remembers such values and treats them as file-supplied.
 *
 * Remove this when Rsbuild keeps inherited values in its restart cleanup.
 */
function restoreInheritedSettings(
  env: ConsoleBuildEnv,
  rootPath: string,
  watchFiles: WatchFiles | WatchFiles[] | undefined,
): Map<ExplicitPublicSetting, string | undefined> {
  const { inherited, fromFile } = restartMemoryOf(env);
  const others = stringValuesOf(env, (name) => !isExplicitSetting(name));
  const loaded = stringValuesOf(env, isExplicitSetting);
  const restored = new Map<ExplicitPublicSetting, string | undefined>();
  // Without Rsbuild's own `.env` loading (`--no-env`) the files must not
  // reach the settings, and nothing was lost to a restart cleanup.
  const { filePaths } = readDotenv(rootPath, { ...others, ...loaded });
  if (!isLoadedByRsbuild(watchFiles, filePaths)) return restored;
  // A value that the plugin wrote from the file last time and that Rsbuild's
  // cleanup left in the process is not an inherited value: forget it, so the
  // file supplies the setting again.
  const leftovers = new Set<ExplicitPublicSetting>();
  for (const [name, written] of fromFile) {
    if (env[name] === written) {
      leftovers.add(name);
      delete loaded[name];
    }
  }
  // Classify against the values as Rsbuild loaded them, before any change.
  for (const name of EXPLICIT_PUBLIC_SETTINGS) {
    const current = env[name];
    if (!current || leftovers.has(name)) continue;
    const rest = { ...loaded };
    delete rest[name];
    const expanded = readDotenv(rootPath, { ...others, ...rest }).parsed[name];
    if (current !== expanded) inherited.set(name, current);
  }
  // Expand the file again against the inherited values to get the effective
  // value of every setting.
  const { parsed } = readDotenv(rootPath, {
    ...others,
    ...Object.fromEntries(inherited),
  });
  const mutableEnv = env as Record<ExplicitPublicSetting, string | undefined>;
  fromFile.clear();
  for (const name of EXPLICIT_PUBLIC_SETTINGS) {
    const effective = inherited.get(name) ?? parsed[name] ?? env[name];
    if (effective !== env[name]) {
      restored.set(name, env[name]);
      mutableEnv[name] = effective;
    }
    // Remember what the plugin wrote for a file-supplied setting, because
    // Rsbuild's cleanup does not remove it when it differs from what Rsbuild
    // parsed.
    if (
      !inherited.has(name) &&
      effective !== undefined &&
      effective !== loaded[name]
    ) {
      fromFile.set(name, effective);
    }
  }
  if (restored.size > 0) {
    logger.debug(
      `[sandrun:console-config] restored inherited settings: ${[...restored.keys()].join(", ")}`,
    );
  }
  return restored;
}

export function pluginConsoleConfig(env: ConsoleBuildEnv): RsbuildPlugin {
  return {
    name: "sandrun:console-config",
    setup(api) {
      api.modifyEnvironmentConfig((config) => {
        // Preview serves files with their compiled values.
        if (api.context.action === "preview") {
          return;
        }

        // Restore before the checks below, so they see the effective values.
        const restored = restoreInheritedSettings(
          env,
          api.context.rootPath,
          api.getRsbuildConfig("current").dev?.watchFiles,
        );
        for (const [name, loaded] of restored) {
          if (loaded === undefined) {
            continue;
          }
          // Rsbuild defined the value it loaded, after the cleanup. Replace
          // that definition only; a definition from the config stays.
          for (const prefix of ["import.meta.env", "process.env"]) {
            const key = `${prefix}.${name}`;
            if (config.source.define[key] === JSON.stringify(loaded)) {
              config.source.define[key] = JSON.stringify(env[name]);
            }
          }
        }

        // The resolved mode also sets import.meta.env.PROD in the bundle.
        readConsoleConfig(env, { production: config.mode === "production" });

        // `rsbuild dev --no-env` skips Rsbuild's automatic `import.meta.env`
        // definitions, so the bundle would ignore the settings that the check
        // above accepted and fall back to the defaults. Inline each explicit
        // setting that Rsbuild has not defined, so a dotenv run keeps its own
        // definitions and the process-over-file precedence.
        for (const name of EXPLICIT_PUBLIC_SETTINGS) {
          const key = `import.meta.env.${name}`;
          const value = env[name];
          if (value !== undefined && !(key in config.source.define)) {
            config.source.define[key] = JSON.stringify(value);
          }
        }

        // Inline the normalized flag even when unset so the minifier can
        // drop the mock transport and padded true enables it with mock sign-in.
        config.source.define["import.meta.env.PUBLIC_SANDRUN_MOCK_API"] =
          JSON.stringify(normalizeMockFlag(env.PUBLIC_SANDRUN_MOCK_API));
      });
    },
  };
}

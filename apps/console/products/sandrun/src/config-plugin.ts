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

type InheritedValues = Map<ExplicitPublicSetting, string>;
type InheritedStore = WeakMap<object, InheritedValues>;

function inheritedStore() {
  const holder = globalThis as { [INHERITED_STORE]?: InheritedStore };
  return (holder[INHERITED_STORE] ??= new WeakMap());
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
 * Whether Rsbuild did not load these `.env` files for this run. When it loads
 * them it registers them as restart watch files, and `--no-env` (or
 * `loadEnv: false`) registers nothing. The plugin API has no direct signal.
 */
function isSkippedByRsbuild(
  watchFiles: WatchFiles | WatchFiles[] | undefined,
  filePaths: string[],
) {
  const watched = new Set(
    [watchFiles ?? []]
      .flat()
      .filter((entry) => entry.type === "restart")
      .flatMap((entry) => [entry.paths].flat()),
  );
  return filePaths.some((path) => !watched.has(path));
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
 * Finds the nonempty explicit settings that the process supplied, among the
 * values that Rsbuild loaded into `env` (the first start of this process, so
 * nothing has been cleaned up yet). A loaded value is inherited when it differs
 * from what the `.env` files expand to for that name without it. A value that
 * equals that expansion cannot be told apart from the file value, so it counts
 * as file-supplied.
 *
 * A file value can reference another explicit setting (`PUBLIC_LOGTO_ENDPOINT=
 * $PUBLIC_API_ORIGIN`), so each setting is expanded in an environment that
 * holds the other settings as Rsbuild loaded them: a value that only reflects
 * an inherited reference is not taken for an inherited value.
 */
function findInheritedSettings(
  env: ConsoleBuildEnv,
  rootPath: string,
  others: Record<string, string>,
  loaded: Record<string, string>,
) {
  const inherited: InheritedValues = new Map();
  for (const name of EXPLICIT_PUBLIC_SETTINGS) {
    const current = env[name];
    if (!current) continue;
    const rest = { ...loaded };
    delete rest[name];
    const expanded = readDotenv(rootPath, { ...others, ...rest }).parsed[name];
    if (current !== expanded) inherited.set(name, current);
  }
  return inherited;
}

/**
 * Keeps the nonempty process values of the explicit settings across a watched
 * in-process dev restart and returns the settings whose value it changed, with
 * the value that Rsbuild loaded.
 *
 * Workaround: before a restart, Rsbuild deletes every `process.env` key whose
 * value equals the parsed `.env` value. When a `.env` file declares a setting
 * that the process inherited, the parsed map holds the inherited winner, so
 * the restart loses it and inlines the file value. The first evaluation in the
 * process runs after Rsbuild loaded the files and before any cleanup, so it is
 * the only point where the inherited values can be told from the file values
 * (`findInheritedSettings`); the plugin cannot read the shell values earlier,
 * because Rsbuild loads the files before it evaluates the config. Later
 * evaluations do not classify again, because leftovers of earlier starts look
 * like inherited values. Each of them sets every explicit setting to its
 * inherited value, else to what the files declare now, else to unset. The files
 * are expanded against the inherited values only, as at the first start, so a
 * setting that references an inherited one follows it. So a value that comes
 * from a `.env` file follows file edits, additions and removals, and an
 * inherited value survives them.
 *
 * Limits: an inherited value that equals the file value follows the file after
 * a restart. The expansion models references to the other settings and to
 * other variables, not every `dotenv-expand` form (for example a reference to
 * a variable that a later line defines). A run without Rsbuild's `.env`
 * loading (`--no-env`, which registers no watch file) never takes a value from
 * a `.env` file.
 *
 * Remove this when Rsbuild keeps inherited values in its restart cleanup.
 */
function restoreInheritedSettings(
  env: ConsoleBuildEnv,
  rootPath: string,
  watchFiles: WatchFiles | WatchFiles[] | undefined,
): Map<ExplicitPublicSetting, string | undefined> {
  const restored = new Map<ExplicitPublicSetting, string | undefined>();
  const others = stringValuesOf(env, (name) => !isExplicitSetting(name));
  const store = inheritedStore();
  const known = store.get(env);
  if (known === undefined) {
    const loaded = stringValuesOf(env, isExplicitSetting);
    const { filePaths } = readDotenv(rootPath, { ...others, ...loaded });
    if (isSkippedByRsbuild(watchFiles, filePaths)) return restored;
    store.set(env, findInheritedSettings(env, rootPath, others, loaded));
    return restored;
  }
  const { parsed, filePaths } = readDotenv(rootPath, {
    ...others,
    ...Object.fromEntries(known),
  });
  if (isSkippedByRsbuild(watchFiles, filePaths)) return restored;
  const mutableEnv = env as Record<ExplicitPublicSetting, string | undefined>;
  for (const name of EXPLICIT_PUBLIC_SETTINGS) {
    const effective = known.get(name) ?? parsed[name];
    // A blank value reads as unset, so it needs no change.
    if (effective === env[name] || (effective === undefined && !env[name])) {
      continue;
    }
    restored.set(name, env[name]);
    if (effective === undefined) delete mutableEnv[name];
    else mutableEnv[name] = effective;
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
          // Rsbuild defined the value it loaded, after the cleanup. Replace
          // that definition only; a definition from the config stays.
          for (const prefix of ["import.meta.env", "process.env"]) {
            const key = `${prefix}.${name}`;
            const defined = config.source.define[key];
            const current = env[name];
            if (loaded === undefined) {
              // Rsbuild had no value to define; add the restored one.
              if (defined === undefined && current !== undefined) {
                config.source.define[key] = JSON.stringify(current);
              }
            } else if (defined === JSON.stringify(loaded)) {
              if (current === undefined) delete config.source.define[key];
              else config.source.define[key] = JSON.stringify(current);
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

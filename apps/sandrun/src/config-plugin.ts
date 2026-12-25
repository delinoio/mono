// SPDX-License-Identifier: Apache-2.0
import { loadEnv, logger, type RsbuildPlugin } from "@rsbuild/core";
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
type InheritedStore = WeakMap<object, Map<ExplicitPublicSetting, string>>;

function inheritedSettingsOf(env: ConsoleBuildEnv) {
  const holder = globalThis as { [INHERITED_STORE]?: InheritedStore };
  const store = (holder[INHERITED_STORE] ??= new WeakMap());
  let settings = store.get(env);
  if (settings === undefined) {
    settings = new Map();
    store.set(env, settings);
  }
  return settings;
}

/**
 * Reads what the `.env` files declare, expanded as Rsbuild expands them
 * (`$NAME` and `${NAME}` take the process value first) against `processEnv`,
 * which this call owns and may change. It uses the same default mode and
 * directory as the Rsbuild CLI without `--env-mode` and `--env-dir`, which the
 * package scripts do not use.
 */
function readDotenv(rootPath: string, processEnv: Record<string, string>) {
  return loadEnv({
    cwd: rootPath,
    mode: process.env.NODE_ENV || "",
    processEnv,
  }).parsed;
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
 * Remove this when Rsbuild keeps inherited values in its restart cleanup.
 */
function restoreInheritedSettings(
  env: ConsoleBuildEnv,
  rootPath: string,
): Map<ExplicitPublicSetting, string | undefined> {
  const inherited = inheritedSettingsOf(env);
  const others = stringValuesOf(env, (name) => !isExplicitSetting(name));
  const loaded = stringValuesOf(env, isExplicitSetting);
  // Classify against the values as Rsbuild loaded them, before any change.
  for (const name of EXPLICIT_PUBLIC_SETTINGS) {
    const current = env[name];
    if (!current) continue;
    const rest = { ...loaded };
    delete rest[name];
    const expanded = readDotenv(rootPath, { ...others, ...rest })[name];
    if (current !== expanded) inherited.set(name, current);
  }
  // Expand the file again against the inherited values to get the effective
  // value of every setting.
  const parsed = readDotenv(rootPath, {
    ...others,
    ...Object.fromEntries(inherited),
  });
  const restored = new Map<ExplicitPublicSetting, string | undefined>();
  const mutableEnv = env as Record<ExplicitPublicSetting, string | undefined>;
  for (const name of EXPLICIT_PUBLIC_SETTINGS) {
    const effective = inherited.get(name) ?? parsed[name] ?? env[name];
    if (effective !== env[name]) {
      restored.set(name, env[name]);
      mutableEnv[name] = effective;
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
        const restored = restoreInheritedSettings(env, api.context.rootPath);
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

// SPDX-License-Identifier: Apache-2.0
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  createRsbuild,
  type InitConfigsOptions,
  loadEnv,
  type RsbuildMode,
} from "@rsbuild/core";
import { afterEach, describe, expect, test } from "@rstest/core";
import { pluginConsoleConfig } from "./config-plugin.ts";
import type { ConsoleBuildEnv } from "./config.ts";

async function initConsoleConfig(
  mode: RsbuildMode,
  env: ConsoleBuildEnv,
  action?: InitConfigsOptions["action"],
) {
  const rsbuild = await createRsbuild({
    rsbuildConfig: {
      mode,
      plugins: [pluginConsoleConfig(env)],
    },
  });
  await rsbuild.initConfigs({ action });
  return rsbuild;
}

async function readMockDefine(mode: RsbuildMode, value: string | undefined) {
  const rsbuild = await initConsoleConfig(mode, {
    PUBLIC_SANDRUN_MOCK_API: value,
  });
  return rsbuild.getNormalizedConfig().environments.web.source.define[
    "import.meta.env.PUBLIC_SANDRUN_MOCK_API"
  ];
}

async function readDefines(
  env: ConsoleBuildEnv,
  define?: Record<string, string>,
) {
  const rsbuild = await createRsbuild({
    rsbuildConfig: {
      mode: "development",
      plugins: [pluginConsoleConfig(env)],
      source: { define },
    },
  });
  await rsbuild.initConfigs({});
  return rsbuild.getNormalizedConfig().environments.web.source.define;
}

const scratchDirs: string[] = [];

afterEach(() => {
  for (const dir of scratchDirs.splice(0)) {
    rmSync(dir, { recursive: true, force: true });
  }
});

function writeDotenv(contents: string) {
  const dir = mkdtempSync(join(tmpdir(), "sandrun-config-plugin-"));
  scratchDirs.push(dir);
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, ".env"), contents);
  return dir;
}

/**
 * Runs one Rsbuild start the way the CLI does: it loads the `.env` files into
 * the environment, defines the public values, then evaluates the config.
 * Returns the cleanup that a restart runs before the next start.
 */
async function startWithDotenv(
  cwd: string,
  env: Record<string, string | undefined>,
) {
  const envs = loadEnv({
    cwd,
    mode: "development",
    processEnv: env as Record<string, string>,
  });
  const rsbuild = await createRsbuild({
    cwd,
    rsbuildConfig: {
      mode: "development",
      plugins: [pluginConsoleConfig(env)],
      source: { define: envs.publicVars },
      // Rsbuild registers the files that it loaded as restart watch files. The
      // plugin reads that to tell a run without `--no-env` from one with it.
      dev: { watchFiles: [{ paths: envs.filePaths, type: "restart" }] },
    },
  });
  await rsbuild.initConfigs({});
  return {
    cleanup: envs.cleanup,
    define: rsbuild.getNormalizedConfig().environments.web.source.define,
  };
}

describe("console configuration plugin", () => {
  describe("restart of a watched dev server", () => {
    const API = "import.meta.env.PUBLIC_API_ORIGIN";

    test("keeps an inherited value that the dotenv file also declares", async () => {
      const cwd = writeDotenv("PUBLIC_API_ORIGIN=https://file.example.test\n");
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: "https://inherited.example.test",
      };
      for (let start = 0; start < 3; start += 1) {
        const { cleanup, define } = await startWithDotenv(cwd, env);
        expect(define[API]).toBe('"https://inherited.example.test"');
        expect(define["process.env.PUBLIC_API_ORIGIN"]).toBe(
          '"https://inherited.example.test"',
        );
        expect(env.PUBLIC_API_ORIGIN).toBe("https://inherited.example.test");
        cleanup();
      }
    });

    test("keeps following the file for a value that the file supplies", async () => {
      const cwd = writeDotenv("PUBLIC_API_ORIGIN=https://file.example.test\n");
      const env: Record<string, string | undefined> = {};
      const first = await startWithDotenv(cwd, env);
      expect(first.define[API]).toBe('"https://file.example.test"');
      first.cleanup();
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://edited.example.test\n",
      );
      const second = await startWithDotenv(cwd, env);
      expect(second.define[API]).toBe('"https://edited.example.test"');
    });

    test("keeps an inherited value after a file edit and ignores an empty one", async () => {
      const cwd = writeDotenv(
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_APP_ID=file-app\n",
      );
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: "https://inherited.example.test",
        PUBLIC_LOGTO_APP_ID: "",
      };
      const first = await startWithDotenv(cwd, env);
      expect(first.define[API]).toBe('"https://inherited.example.test"');
      expect(first.define["import.meta.env.PUBLIC_LOGTO_APP_ID"]).toBe(
        '"file-app"',
      );
      first.cleanup();
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://edited.example.test\nPUBLIC_LOGTO_APP_ID=edited-app\n",
      );
      const second = await startWithDotenv(cwd, env);
      expect(second.define[API]).toBe('"https://inherited.example.test"');
      expect(second.define["import.meta.env.PUBLIC_LOGTO_APP_ID"]).toBe(
        '"edited-app"',
      );
    });
  });

  describe("removed and added declarations across a restart", () => {
    const API = "import.meta.env.PUBLIC_API_ORIGIN";
    const ENDPOINT = "import.meta.env.PUBLIC_LOGTO_ENDPOINT";
    const inheritedOrigin = "https://inherited.example.test";

    test("clears a value that a removed declaration left in the process", async () => {
      const cwd = writeDotenv(
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=$PUBLIC_API_ORIGIN\n",
      );
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: inheritedOrigin,
      };
      for (let start = 0; start < 2; start += 1) {
        const { cleanup, define } = await startWithDotenv(cwd, env);
        expect(define[ENDPOINT]).toBe(`"${inheritedOrigin}"`);
        cleanup();
      }
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_APP_ID=app\n",
      );
      const third = await startWithDotenv(cwd, env);
      expect(third.define[API]).toBe(`"${inheritedOrigin}"`);
      expect(third.define["import.meta.env.PUBLIC_LOGTO_APP_ID"]).toBe('"app"');
      expect(env.PUBLIC_LOGTO_ENDPOINT).toBeUndefined();
      expect(third.define[ENDPOINT]).toBeUndefined();
      expect(third.define["process.env.PUBLIC_LOGTO_ENDPOINT"]).toBeUndefined();
    });

    test("restores inherited values after the last dotenv file is removed", async () => {
      const cwd = writeDotenv("PUBLIC_API_ORIGIN=https://file.example.test\n");
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: inheritedOrigin,
      };
      const first = await startWithDotenv(cwd, env);
      expect(first.define[API]).toBe(`"${inheritedOrigin}"`);
      first.cleanup();
      rmSync(join(cwd, ".env"));
      const second = await startWithDotenv(cwd, env);
      expect(env.PUBLIC_API_ORIGIN).toBe(inheritedOrigin);
      expect(second.define[API]).toBe(`"${inheritedOrigin}"`);
      expect(second.define["process.env.PUBLIC_API_ORIGIN"]).toBe(
        `"${inheritedOrigin}"`,
      );
    });

    test("drops a file-supplied value after the last dotenv file is removed", async () => {
      const cwd = writeDotenv("PUBLIC_API_ORIGIN=https://file.example.test\n");
      const env: Record<string, string | undefined> = {};
      const first = await startWithDotenv(cwd, env);
      expect(first.define[API]).toBe('"https://file.example.test"');
      first.cleanup();
      rmSync(join(cwd, ".env"));
      const second = await startWithDotenv(cwd, env);
      expect(env.PUBLIC_API_ORIGIN).toBeUndefined();
      expect(second.define[API]).toBeUndefined();
    });

    test("keeps an inherited value when a later edit adds a declaration of it", async () => {
      const cwd = writeDotenv("PUBLIC_LOGTO_APP_ID=app\n");
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: inheritedOrigin,
      };
      const first = await startWithDotenv(cwd, env);
      expect(first.define[API]).toBe(`"${inheritedOrigin}"`);
      first.cleanup();
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_APP_ID=app\n",
      );
      const second = await startWithDotenv(cwd, env);
      expect(second.define[API]).toBe(`"${inheritedOrigin}"`);
      expect(second.define["import.meta.env.PUBLIC_LOGTO_APP_ID"]).toBe(
        '"app"',
      );
    });

    test("uses a file that appears after a start without one", async () => {
      const cwd = writeDotenv("");
      rmSync(join(cwd, ".env"));
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: inheritedOrigin,
      };
      const first = await startWithDotenv(cwd, env);
      expect(first.define[API]).toBe(`"${inheritedOrigin}"`);
      first.cleanup();
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_APP_ID=app\n",
      );
      const second = await startWithDotenv(cwd, env);
      expect(second.define[API]).toBe(`"${inheritedOrigin}"`);
      expect(second.define["import.meta.env.PUBLIC_LOGTO_APP_ID"]).toBe(
        '"app"',
      );
    });
  });

  describe("run with environment loading disabled", () => {
    test("does not import file values for settings that are unset", async () => {
      const cwd = writeDotenv(
        "PUBLIC_API_ORIGIN=https://@invalid.example.test\nPUBLIC_LOGTO_APP_ID=file-app\n",
      );
      const env: Record<string, string | undefined> = {
        PUBLIC_LOGTO_ENDPOINT: "https://login.example.test",
      };
      // `rsbuild dev --no-env` loads no file and registers no watch file.
      const rsbuild = await createRsbuild({
        cwd,
        rsbuildConfig: {
          mode: "development",
          plugins: [pluginConsoleConfig(env)],
        },
      });
      await rsbuild.initConfigs({});
      const define =
        rsbuild.getNormalizedConfig().environments.web.source.define;
      expect(env.PUBLIC_API_ORIGIN).toBeUndefined();
      expect(env.PUBLIC_LOGTO_APP_ID).toBeUndefined();
      expect(define["import.meta.env.PUBLIC_API_ORIGIN"]).toBeUndefined();
      expect(define["import.meta.env.PUBLIC_LOGTO_APP_ID"]).toBeUndefined();
      expect(define["import.meta.env.PUBLIC_LOGTO_ENDPOINT"]).toBe(
        '"https://login.example.test"',
      );
    });
  });

  describe("run with environment loading disabled across evaluations", () => {
    test("does not import a file that appears after the first evaluation", async () => {
      const cwd = writeDotenv("");
      rmSync(join(cwd, ".env"));
      const env: Record<string, string | undefined> = {
        PUBLIC_LOGTO_ENDPOINT: "https://login.example.test",
      };
      for (const contents of [
        undefined,
        "PUBLIC_API_ORIGIN=https://@invalid.example.test\n",
      ]) {
        if (contents !== undefined) writeFileSync(join(cwd, ".env"), contents);
        const rsbuild = await createRsbuild({
          cwd,
          rsbuildConfig: {
            mode: "development",
            plugins: [pluginConsoleConfig(env)],
          },
        });
        await rsbuild.initConfigs({});
        const define =
          rsbuild.getNormalizedConfig().environments.web.source.define;
        expect(env.PUBLIC_API_ORIGIN).toBeUndefined();
        expect(define["import.meta.env.PUBLIC_API_ORIGIN"]).toBeUndefined();
      }
    });
  });

  describe("interpolation between settings across a restart", () => {
    const API = "import.meta.env.PUBLIC_API_ORIGIN";
    const ENDPOINT = "import.meta.env.PUBLIC_LOGTO_ENDPOINT";
    const inheritedOrigin = "https://inherited.example.test";

    test("follows a file edit of a setting that references an inherited one", async () => {
      const cwd = writeDotenv(
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=$PUBLIC_API_ORIGIN\n",
      );
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: inheritedOrigin,
      };
      const first = await startWithDotenv(cwd, env);
      // The file value expands against the inherited origin.
      expect(first.define[API]).toBe(`"${inheritedOrigin}"`);
      expect(first.define[ENDPOINT]).toBe(`"${inheritedOrigin}"`);
      first.cleanup();
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=https://login.example.test\n",
      );
      const second = await startWithDotenv(cwd, env);
      expect(second.define[API]).toBe(`"${inheritedOrigin}"`);
      expect(second.define[ENDPOINT]).toBe('"https://login.example.test"');
      expect(env.PUBLIC_LOGTO_ENDPOINT).toBe("https://login.example.test");
    });

    test("expands a file reference against the inherited value after a plain restart", async () => {
      const cwd = writeDotenv(
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=$PUBLIC_API_ORIGIN\n",
      );
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: inheritedOrigin,
      };
      for (let start = 0; start < 3; start += 1) {
        const { cleanup, define } = await startWithDotenv(cwd, env);
        expect(define[API]).toBe(`"${inheritedOrigin}"`);
        expect(define[ENDPOINT]).toBe(`"${inheritedOrigin}"`);
        expect(define["process.env.PUBLIC_LOGTO_ENDPOINT"]).toBe(
          `"${inheritedOrigin}"`,
        );
        cleanup();
      }
    });

    test("follows a literal edit of a dependent setting after a plain restart", async () => {
      const cwd = writeDotenv(
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=$PUBLIC_API_ORIGIN\n",
      );
      const env: Record<string, string | undefined> = {
        PUBLIC_API_ORIGIN: inheritedOrigin,
      };
      for (let start = 0; start < 2; start += 1) {
        const { cleanup, define } = await startWithDotenv(cwd, env);
        expect(define[ENDPOINT]).toBe(`"${inheritedOrigin}"`);
        cleanup();
      }
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=https://login.example.test\n",
      );
      const third = await startWithDotenv(cwd, env);
      expect(third.define[API]).toBe(`"${inheritedOrigin}"`);
      expect(third.define[ENDPOINT]).toBe('"https://login.example.test"');
      third.cleanup();
      // A later edit still reaches the setting.
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=https://other.example.test\n",
      );
      const fourth = await startWithDotenv(cwd, env);
      expect(fourth.define[ENDPOINT]).toBe('"https://other.example.test"');
      expect(fourth.define[API]).toBe(`"${inheritedOrigin}"`);
    });

    test("keeps an inherited reference target and a file-supplied dependent consistent", async () => {
      const cwd = writeDotenv(
        "PUBLIC_API_ORIGIN=https://file.example.test\nPUBLIC_LOGTO_ENDPOINT=$PUBLIC_API_ORIGIN\n",
      );
      const env: Record<string, string | undefined> = {};
      const first = await startWithDotenv(cwd, env);
      expect(first.define[ENDPOINT]).toBe('"https://file.example.test"');
      first.cleanup();
      writeFileSync(
        join(cwd, ".env"),
        "PUBLIC_API_ORIGIN=https://edited.example.test\nPUBLIC_LOGTO_ENDPOINT=$PUBLIC_API_ORIGIN\n",
      );
      const second = await startWithDotenv(cwd, env);
      expect(second.define[API]).toBe('"https://edited.example.test"');
      expect(second.define[ENDPOINT]).toBe('"https://edited.example.test"');
    });
  });

  test("inlines the explicit public settings when Rsbuild defines none", async () => {
    const define = await readDefines({
      PUBLIC_API_ORIGIN: " https://api.example.test ",
      PUBLIC_LOGTO_ENDPOINT: "https://login.example.test",
      PUBLIC_LOGTO_APP_ID: "app-id",
      PUBLIC_LOGTO_SCOPES: "scope:a scope:b",
      PUBLIC_SANDRUN_MOCK_API: "false",
    });
    expect(define).toMatchObject({
      "import.meta.env.PUBLIC_API_ORIGIN": '" https://api.example.test "',
      "import.meta.env.PUBLIC_LOGTO_ENDPOINT": '"https://login.example.test"',
      "import.meta.env.PUBLIC_LOGTO_APP_ID": '"app-id"',
      "import.meta.env.PUBLIC_LOGTO_SCOPES": '"scope:a scope:b"',
      "import.meta.env.PUBLIC_SANDRUN_MOCK_API": '"false"',
    });
  });

  test("leaves unset public settings undefined and keeps the mock flag", async () => {
    const define = await readDefines({});
    for (const name of [
      "PUBLIC_API_ORIGIN",
      "PUBLIC_LOGTO_ENDPOINT",
      "PUBLIC_LOGTO_APP_ID",
      "PUBLIC_LOGTO_SCOPES",
    ]) {
      expect(define[`import.meta.env.${name}`]).toBeUndefined();
    }
    expect(define["import.meta.env.PUBLIC_SANDRUN_MOCK_API"]).toBe('""');
  });

  test("keeps the definitions that Rsbuild already made", async () => {
    const define = await readDefines(
      { PUBLIC_API_ORIGIN: "https://process.example.test" },
      { "import.meta.env.PUBLIC_API_ORIGIN": '"https://file.example.test"' },
    );
    expect(define["import.meta.env.PUBLIC_API_ORIGIN"]).toBe(
      '"https://file.example.test"',
    );
  });

  test("skips the mock definition in a production-mode preview", async () => {
    const rsbuild = await initConsoleConfig(
      "production",
      { PUBLIC_SANDRUN_MOCK_API: "true" },
      "preview",
    );
    expect(
      rsbuild.getNormalizedConfig().environments.web.source.define[
        "import.meta.env.PUBLIC_SANDRUN_MOCK_API"
      ],
    ).toBeUndefined();
  });

  test.each(["true", " true "])(
    "rejects the mock flag %j in production mode",
    async (value) => {
      await expect(readMockDefine("production", value)).rejects.toThrow(
        "PUBLIC_SANDRUN_MOCK_API must not be set for a production build",
      );
    },
  );

  test.each(["true", " true "])(
    "inlines the normalized mock flag %j in development mode",
    async (value) => {
      await expect(readMockDefine("development", value)).resolves.toBe(
        '"true"',
      );
    },
  );

  describe.each(["production", "development"] as const)("%s mode", (mode) => {
    test.each(["\u00a0https://api.example.test/\u00a0", "\u00a0"])(
      "initializes with API origin %j",
      async (value) => {
        await expect(
          initConsoleConfig(mode, { PUBLIC_API_ORIGIN: value }),
        ).resolves.toBeDefined();
      },
    );

    test.each(["PUBLIC_API_ORIGIN", "PUBLIC_LOGTO_ENDPOINT"] as const)(
      "rejects a malformed authority in %s",
      async (name) => {
        await expect(
          initConsoleConfig(mode, { [name]: "https://@fixture.test" }),
        ).rejects.toThrow(
          new Error(
            `${name} must use an authority without @ or control characters`,
          ),
        );
      },
    );

    test("rejects a Logto endpoint with a path and a blank app ID", async () => {
      await expect(
        initConsoleConfig(mode, {
          PUBLIC_LOGTO_ENDPOINT: "https://login.example/path",
          PUBLIC_LOGTO_APP_ID: "  ",
        }),
      ).rejects.toThrow(
        "PUBLIC_LOGTO_ENDPOINT must be an origin without a path, query or fragment",
      );
    });

    test("initializes with a valid Logto endpoint and a blank app ID", async () => {
      await expect(
        initConsoleConfig(mode, {
          PUBLIC_LOGTO_ENDPOINT: "https://login.example",
          PUBLIC_LOGTO_APP_ID: "  ",
        }),
      ).resolves.toBeDefined();
    });

    test.each([
      ["false", '"false"'],
      [undefined, '""'],
    ])("inlines the disabled mock flag %j", async (value, define) => {
      await expect(readMockDefine(mode, value)).resolves.toBe(define);
    });

    test("rejects a malformed mock flag", async () => {
      await expect(readMockDefine(mode, "yes")).rejects.toThrow(
        "PUBLIC_SANDRUN_MOCK_API must be true or false",
      );
    });
  });
});

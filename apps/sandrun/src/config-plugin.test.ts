// SPDX-License-Identifier: Apache-2.0
import {
  createRsbuild,
  type InitConfigsOptions,
  type RsbuildMode,
} from "@rsbuild/core";
import { describe, expect, test } from "@rstest/core";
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

describe("console configuration plugin", () => {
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

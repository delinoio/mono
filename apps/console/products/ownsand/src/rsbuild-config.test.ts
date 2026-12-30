// SPDX-License-Identifier: Apache-2.0
import { fileURLToPath } from "node:url";
import { createRsbuild, type Rspack } from "@rsbuild/core";
import { afterEach, describe, expect, test } from "@rstest/core";
import rsbuildConfig from "../e2e-base.config.ts";

type RefreshPlugin = { options?: { forceEnable?: boolean } };

const originalNodeEnv = process.env.NODE_ENV;

afterEach(() => {
  if (originalNodeEnv === undefined) {
    delete process.env.NODE_ENV;
  } else {
    process.env.NODE_ENV = originalNodeEnv;
  }
});

/**
 * Initializes the actual console configuration for a resolved mode and
 * reports the two Fast Refresh parts: the SWC transform that emits the
 * instrumentation, and the Rspack plugin that registers the runtime.
 */
async function refreshParts(options: {
  mode: "development" | "production";
  hmr?: boolean;
  inheritedNodeEnv: string;
}) {
  process.env.NODE_ENV = options.inheritedNodeEnv;
  const rsbuild = await createRsbuild({
    cwd: fileURLToPath(new URL("../", import.meta.url)),
    config: {
      ...rsbuildConfig,
      mode: options.mode,
      dev: { ...rsbuildConfig.dev, hmr: options.hmr ?? true },
    },
  });
  const [config] = (await rsbuild.initConfigs()) as [Rspack.Configuration];
  const plugin = (config.plugins ?? []).find(
    (candidate) => candidate?.constructor.name === "ReactRefreshRspackPlugin",
  ) as RefreshPlugin | undefined;
  return {
    resolvedMode: config.mode,
    transform: JSON.stringify(config.module?.rules ?? []).includes(
      '"refresh":true',
    ),
    runtimeRegistered: plugin !== undefined,
    runtimeForced: plugin?.options?.forceEnable === true,
  };
}

describe("Fast Refresh configuration", () => {
  test.each(["development", "production", "test"])(
    "registers the runtime with the transform in development mode with NODE_ENV=%s",
    async (inheritedNodeEnv) => {
      // The Rspack Refresh plugin skips its runtime for a production
      // NODE_ENV unless it is forced, while Rsbuild enables the transform
      // from the resolved mode. Both must follow the resolved mode.
      const parts = await refreshParts({
        mode: "development",
        inheritedNodeEnv,
      });
      expect(parts).toEqual({
        resolvedMode: "development",
        transform: true,
        runtimeRegistered: true,
        runtimeForced: true,
      });
    },
  );

  test("adds neither part to a production build", async () => {
    const parts = await refreshParts({
      mode: "production",
      inheritedNodeEnv: "production",
    });
    expect(parts).toEqual({
      resolvedMode: "production",
      transform: false,
      runtimeRegistered: false,
      runtimeForced: false,
    });
  });

  test("adds neither part to a development build with HMR disabled", async () => {
    const parts = await refreshParts({
      mode: "development",
      hmr: false,
      inheritedNodeEnv: "production",
    });
    expect(parts).toEqual({
      resolvedMode: "development",
      transform: false,
      runtimeRegistered: false,
      runtimeForced: false,
    });
  });
});

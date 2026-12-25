// SPDX-License-Identifier: Apache-2.0
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "@rstest/core";
import {
  loadLocaleRegistry,
  loadPushCatalogs,
  pushCatalogsDefine,
} from "./push-catalogs.ts";
import { pushKeys } from "./push-copy.ts";

const locales = [{ lang: "en" }];
const registry = { sourceLang: "en", locales };

describe("push catalogs", () => {
  let dir: string;
  let dirUrl: URL;
  let registryUrl: URL;

  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), "push-catalogs-"));
    dirUrl = pathToFileURL(`${dir}/`);
    registryUrl = new URL("locales.json", dirUrl);
  });

  afterEach(() => {
    rmSync(dir, { recursive: true, force: true });
  });

  function writeMessages(omit?: string) {
    const messages = Object.fromEntries(
      pushKeys.filter((key) => key !== omit).map((key) => [key, `t:${key}`]),
    );
    writeFileSync(join(dir, "en.json"), JSON.stringify(messages));
  }

  function writeRegistry(content: string = JSON.stringify(registry)) {
    writeFileSync(join(dir, "locales.json"), content);
  }

  it("defines the catalogs for build and dev", () => {
    writeMessages();
    writeRegistry();
    for (const command of ["build", "dev"]) {
      const define = pushCatalogsDefine(command, registryUrl, dirUrl);
      expect(Object.keys(define)).toEqual(["PUSH_CATALOGS"]);
      expect(JSON.parse(define.PUSH_CATALOGS).en["push.attention"]).toBe(
        "t:push.attention",
      );
    }
  });

  it("rejects a missing push key for build and dev", () => {
    writeMessages("push.attention");
    writeRegistry();
    for (const command of ["build", "dev"]) {
      expect(() => pushCatalogsDefine(command, registryUrl, dirUrl)).toThrow(
        "Missing push notification message en: push.attention",
      );
    }
    expect(() => loadPushCatalogs(locales, dirUrl)).toThrow();
  });

  it("rejects an absent or malformed locale registry for build and dev", () => {
    writeMessages();
    for (const command of ["build", "dev"]) {
      expect(() => pushCatalogsDefine(command, registryUrl, dirUrl)).toThrow();
    }
    writeRegistry("{ not json");
    for (const command of ["build", "dev"]) {
      expect(() => pushCatalogsDefine(command, registryUrl, dirUrl)).toThrow();
    }
    writeRegistry(JSON.stringify({ sourceLang: "en", locales: "en" }));
    expect(() => loadLocaleRegistry(registryUrl)).toThrow(
      "Invalid locale registry",
    );
  });

  it("rejects a registry without its source language for build and dev", () => {
    writeMessages();
    writeFileSync(join(dir, "ko.json"), readFileSync(join(dir, "en.json")));
    writeRegistry(
      JSON.stringify({ sourceLang: "en", locales: [{ lang: "ko" }] }),
    );
    for (const command of ["build", "dev"]) {
      expect(() => pushCatalogsDefine(command, registryUrl, dirUrl)).toThrow(
        "locales must include the source language en",
      );
    }
    for (const invalid of [
      { locales },
      { sourceLang: "", locales },
      { sourceLang: 1, locales },
    ]) {
      writeRegistry(JSON.stringify(invalid));
      for (const command of ["build", "dev"]) {
        expect(() => pushCatalogsDefine(command, registryUrl, dirUrl)).toThrow(
          "sourceLang must be a non-empty string",
        );
      }
    }
  });

  it("does not read the registry or the catalogs for preview", () => {
    writeMessages("push.attention");
    // An absent registry must not matter.
    expect(pushCatalogsDefine("preview", registryUrl, dirUrl)).toEqual({});
    // Neither must a malformed one.
    writeRegistry("{ not json");
    expect(pushCatalogsDefine("preview", registryUrl, dirUrl)).toEqual({});
    // No catalog file at all must not matter either.
    writeRegistry(
      JSON.stringify({ sourceLang: "en", locales: [{ lang: "missing" }] }),
    );
    expect(pushCatalogsDefine("preview", registryUrl, dirUrl)).toEqual({});
  });
});

// SPDX-License-Identifier: Apache-2.0
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "@rstest/core";
import { loadPushCatalogs, pushCatalogsDefine } from "./push-catalogs.ts";
import { pushKeys } from "./push-copy.ts";

const locales = [{ lang: "en" }];

describe("push catalogs", () => {
  let dir: string;
  let dirUrl: URL;

  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), "push-catalogs-"));
    dirUrl = pathToFileURL(`${dir}/`);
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

  it("defines the catalogs for build and dev", () => {
    writeMessages();
    for (const command of ["build", "dev"]) {
      const define = pushCatalogsDefine(command, locales, dirUrl);
      expect(Object.keys(define)).toEqual(["PUSH_CATALOGS"]);
      expect(JSON.parse(define.PUSH_CATALOGS).en["push.attention"]).toBe(
        "t:push.attention",
      );
    }
  });

  it("rejects a missing push key for build and dev", () => {
    writeMessages("push.attention");
    for (const command of ["build", "dev"]) {
      expect(() => pushCatalogsDefine(command, locales, dirUrl)).toThrow(
        "Missing push notification message en: push.attention",
      );
    }
    expect(() => loadPushCatalogs(locales, dirUrl)).toThrow();
  });

  it("does not read the catalogs for preview", () => {
    writeMessages("push.attention");
    expect(pushCatalogsDefine("preview", locales, dirUrl)).toEqual({});
    // No catalog file at all must not matter either.
    expect(
      pushCatalogsDefine("preview", [{ lang: "missing" }], dirUrl),
    ).toEqual({});
  });
});

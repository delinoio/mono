// SPDX-License-Identifier: Apache-2.0
import { Translator } from "delino-i18n";
import { describe, expect, test } from "@rstest/core";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { type MessageKey } from "./i18n.ts";

// The API key hint must tell the user to put the key into the environment
// variable. The Simplified Chinese text once said to set the key "as" the
// variable, which reads as assigning the variable name as the value.
const HINT_KEY: MessageKey = "apiKeys.secretDialog.hint";
const VALUES = { variable: "SANDRUN_API_KEY", command: "sandrun mcp" };

describe("API key secret dialog hint", () => {
  test("zh-Hans sets the key into the variable", () => {
    const text = new Translator<MessageKey>("zh-Hans", zhHans, en).t(
      HINT_KEY,
      VALUES,
    );
    expect(text).toBe(
      "此密钥仅适用于开发会话。使用 SandRun CLI 或 sandrun mcp 时，请将此密钥设置到 SANDRUN_API_KEY 中。",
    );
    expect(text).not.toContain("设为 SANDRUN_API_KEY");
  });

  test("every catalog keeps both placeholders", () => {
    for (const catalog of [en, de, zhHans]) {
      const text = catalog[HINT_KEY];
      expect(text).toContain("{variable}");
      expect(text).toContain("{command}");
    }
  });
});

// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import zhHans from "../i18n/messages/zh-Hans.json";
import { type MessageKey } from "./i18n.ts";

// The Simplified Chinese catalog names a runner profile with the term for
// "runner configuration". Three messages once used the term for "configuration
// file", which reads as a file on disk and differs from the rest of the
// profile pages.
const PROFILE_MESSAGES: ReadonlyArray<readonly [MessageKey, string]> = [
  ["enum.requestEndReason.profileDeleted", "运行器配置已删除"],
  [
    "profiles.form.guestOsWindowsUnsupported",
    "暂不支持 Windows 运行器配置。请选择 Linux 或 macOS。",
  ],
  [
    "profiles.item.windowsUnsupported",
    "暂不支持 Windows 运行器配置，因此此运行器配置无法运行任务。请将其修改为使用 Linux 或 macOS，或将其删除。",
  ],
];

describe("zh-Hans runner profile terminology", () => {
  test.each(PROFILE_MESSAGES)(
    "%s names the runner profile",
    (key, expected) => {
      const text = zhHans[key];
      expect(text).toBe(expected);
      expect(text).not.toContain("配置文件");
    },
  );
});

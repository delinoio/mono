// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("SandFlow schedule guidance", () => {
  for (const { language, prefix, skip, manual } of [
    {
      language: "English",
      prefix: "",
      skip: "SandFlow skips and records a scheduled start",
      manual: "You can still start runs manually or by event",
    },
    {
      language: "Korean",
      prefix: "/ko",
      skip: "SandFlow는 예약 시작을 건너뛰고 이를 기록합니다",
      manual: "수동으로 또는 이벤트를 통해 새 실행을 시작할 수 있습니다",
    },
  ]) {
    test(`explains skipped starts in ${language}`, async ({ app, screen }) => {
      await app.open(`${prefix}/guide/sandflow/triggers`);

      const interval = screen.getByText(skip, { exact: false });
      await expect(interval).toBeVisible();
      await expect(interval).toContainText(manual);
    });
  }
});

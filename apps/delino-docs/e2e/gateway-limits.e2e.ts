// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("gateway size limits", () => {
  for (const { prefix, option, message, restore, archive } of [
    {
      prefix: "",
      option: "File with one JSON object of up to 64 MiB.",
      message: "message can have up to 64 MiB",
      restore: "request can have up to 64 MiB",
      archive: "up to 63 MiB of Base64 text",
    },
    {
      prefix: "/ko",
      option: "최대 64 MiB 크기의 JSON 객체",
      message: "로그인한 호출자가 보낸 경우 최대 64 MiB",
      restore: "요청은 최대 64 MiB",
      archive: "Base64 텍스트는 최대 63 MiB",
    },
  ]) {
    test(`states one restore limit on ${prefix || "/"}`, async ({
      app,
      screen,
    }) => {
      const shows = (text: string) =>
        expect(screen.getByText(text, { exact: false })).toBeVisible();

      await app.open(`${prefix}/guide/gateway/cli`);
      await shows(option);
      await shows(message);

      await app.open(`${prefix}/guide/gateway/backup-upgrade`);
      await shows(restore);
      await shows(archive);
    });
  }
});

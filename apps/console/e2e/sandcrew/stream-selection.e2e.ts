// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const RUNNING_SESSION = "0194c200-0000-7000-8000-00000000000d";

describe("text selection in a streaming agent message", () => {
  for (const width of [1150, 320]) {
    for (const block of ["earlier paragraph", "last paragraph", "open fence"]) {
      test(`keeps the selection in the ${block} at ${width} px`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 710 });
        await app.open("/");
        await browser.evaluate(() => {
          sessionStorage.setItem("sandcrew.mock-long-transcript", "true");
          return null;
        });
        await app.open(`/orgs/acme/sandcrew/sessions/${RUNNING_SESSION}`);
        const transcript = screen.getByRole("region", "Transcript");
        await expect(transcript.getByText("Paragraph 88")).toBeVisible();

        const append = (chunk: string) =>
          browser.evaluate((detail) => {
            window.dispatchEvent(
              new CustomEvent("sandcrew:append-long-transcript-paragraph", {
                detail,
              }),
            );
            return null;
          }, chunk);
        const code = block === "open fence";
        if (code) {
          await append("\n\n```ts\nconst foo = 1;");
          await expect(transcript.getByText("const foo = 1;")).toBeVisible();
        }

        const selected = code ? "const foo" : "Paragra";
        const target = code
          ? "const foo = 1;"
          : block === "last paragraph"
            ? "Paragraph 88"
            : "Paragraph 87";
        const selection = () =>
          browser.evaluate(() => {
            const range = window.getSelection();
            return {
              text: range?.toString() ?? "",
              anchor: range?.anchorOffset ?? -1,
              focus: range?.focusOffset ?? -1,
            };
          });
        await browser.evaluate(
          ({ target, length, backwards }) => {
            const node = Array.from(
              document.querySelectorAll(".markdown p, .markdown pre code"),
            ).find(
              (element) => element.textContent?.trim() === target,
            )?.firstChild;
            if (!(node instanceof Text))
              throw new Error("Missing message text");
            window
              .getSelection()
              ?.setBaseAndExtent(
                node,
                backwards ? length : 0,
                node,
                backwards ? 0 : length,
              );
            return null;
          },
          { target, length: selected.length, backwards: code },
        );
        const before = await selection();
        expect(before.text).toBe(selected);
        await append(code ? "\nconst bar = 2;" : " continues");
        await expect(
          transcript.getByText(
            code ? "const foo = 1; const bar = 2;" : "Paragraph 88 continues",
          ),
        ).toBeVisible();
        expect(await selection()).toEqual(before);
        await browser.keyboard.press("ControlOrMeta+C");
        const message = screen.getByRole("textbox", "Message", { exact: true });
        await message.tap();
        await browser.keyboard.press("ControlOrMeta+V");
        await expect(message).toHaveValue(selected);
      });
    }
  }
});

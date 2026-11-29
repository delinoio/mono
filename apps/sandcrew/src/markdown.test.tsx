// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render } from "@testing-library/react";
import { Markdown } from "./markdown.tsx";

afterEach(() => {
  cleanup();
});

describe("Markdown", () => {
  test("renders GitHub Flavored Markdown", () => {
    const { container } = render(
      <Markdown
        text={[
          "# Result",
          "",
          "Use **bold**, `code` and ~~old~~.",
          "",
          "| File | Status |",
          "| --- | --- |",
          "| a.go | changed |",
          "",
          "- [x] tests",
          "",
          "```go",
          "func main() {}",
          "```",
        ].join("\n")}
      />,
    );
    expect(container.querySelector("h1, h2")).toBeNull();
    expect(container.querySelector("h3")?.textContent).toBe("Result");
    expect(container.querySelector("strong")?.textContent).toBe("bold");
    expect(container.querySelector("del")?.textContent).toBe("old");
    expect(container.querySelector("table td")?.textContent).toBe("a.go");
    expect(
      container.querySelector<HTMLInputElement>("input[type=checkbox]")
        ?.checked,
    ).toBe(true);
    expect(container.querySelector("pre.code-block code")?.textContent).toBe(
      "func main() {}\n",
    );
  });

  test("scopes generated footnote links to each message", () => {
    const { container } = render(
      <>
        <Markdown text={"First[^note] again[^note].\n\n[^note]: First note."} />
        <Markdown text={"Second[^note].\n\n[^note]: Second note."} />
      </>,
    );
    const messages = [...container.querySelectorAll(".markdown")];
    const ids = [...container.querySelectorAll("[id]")].map(({ id }) => id);
    expect(new Set(ids).size).toBe(ids.length);
    expect(messages).toHaveLength(2);
    for (const [index, message] of messages.entries()) {
      const references = [...message.querySelectorAll("a[data-footnote-ref]")];
      const returns = [...message.querySelectorAll("a[data-footnote-backref]")];
      const note = message.querySelector(".footnotes li");
      const label = message.querySelector(".footnotes h3");
      expect(note?.textContent).toContain(
        index === 0 ? "First note." : "Second note.",
      );
      expect(references).toHaveLength(index === 0 ? 2 : 1);
      expect(returns).toHaveLength(references.length);
      for (const [referenceIndex, reference] of references.entries()) {
        expect(reference.getAttribute("href")).toBe(`#${note?.id}`);
        expect(reference.getAttribute("aria-describedby")).toBe(label?.id);
        expect(reference.hasAttribute("target")).toBe(false);
        expect(returns[referenceIndex]?.getAttribute("href")).toBe(
          `#${reference.id}`,
        );
        expect(returns[referenceIndex]?.hasAttribute("target")).toBe(false);
      }
    }
  });

  test("does not render raw HTML", () => {
    const { container } = render(
      <Markdown
        text={'<img src="x" onerror="alert(1)"> <script>alert(1)</script> text'}
      />,
    );
    expect(container.querySelector("img, script")).toBeNull();
    expect(container.textContent).toContain("text");
  });

  test("keeps only safe link URLs and opens links in a new tab", () => {
    const { container } = render(
      <Markdown
        text={
          "[docs](https://example.com/docs) [bad](javascript:alert(1)) [fragment](#user-content-fn-note) ![img](data:image/png;base64,AA)"
        }
      />,
    );
    const links = [...container.querySelectorAll("a")];
    expect(links[0]?.getAttribute("href")).toBe("https://example.com/docs");
    expect(links[0]?.getAttribute("rel")).toBe("noopener noreferrer");
    expect(links[0]?.getAttribute("target")).toBe("_blank");
    expect(links[1]?.hasAttribute("href")).toBe(false);
    expect(links[2]?.hasAttribute("href")).toBe(false);
    expect(container.querySelector("img")?.hasAttribute("src")).toBe(false);
  });
});

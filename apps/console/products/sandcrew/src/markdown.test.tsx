// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render } from "@testing-library/react";
import { I18nProvider } from "./i18n.ts";
import { Markdown } from "./markdown.tsx";

// A non-English test catalog, so the test does not depend on generated
// translations.
const koreanCatalog = {
  "chat.footnotes.label": "각주 목록",
  "chat.footnotes.backToReference": "참조 {reference}(으)로 돌아가기",
  "chat.footnotes.backToRepeatReference":
    "참조 {reference}, {occurrence}번째 위치로 돌아가기",
};
const FOOTNOTE_TEXT =
  "First[^note] again[^note] other[^two].\n\n[^note]: First note.\n[^two]: Second note.";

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

  test.each([
    ["## Plan\n\n### Test", ["H3 Plan", "H4 Test"]],
    ["### Plan", ["H3 Plan"]],
    ["# Plan\n\n## Test\n\n# Next", ["H3 Plan", "H4 Test", "H3 Next"]],
    ["### Plan\n\n# Test", ["H3 Plan", "H3 Test"]],
    ["# Plan\n\n### Test\n\n## Next", ["H3 Plan", "H4 Test", "H4 Next"]],
    [
      "# a\n## b\n### c\n#### d\n##### e",
      ["H3 a", "H4 b", "H5 c", "H6 d", "H6 e"],
    ],
    ["> ## Quoted", ["H3 Quoted"]],
    ["# Plan\n\nText[^n].\n\n[^n]: Note.", ["H3 Plan", "H3 Footnotes"]],
  ])("keeps the heading levels of %j unskipped", (text, expected) => {
    const { container } = render(<Markdown text={text} />);
    expect(
      [...container.querySelectorAll("h1, h2, h3, h4, h5, h6")].map(
        (heading) => `${heading.tagName} ${heading.textContent}`,
      ),
    ).toEqual(expected);
  });

  test("labels task list checkboxes with the task they describe", () => {
    const { getByRole } = render(
      <Markdown
        text={[
          "- [x] **tests** pass",
          "- [ ] update `docs`",
          "  - [ ] nested task",
        ].join("\n")}
      />,
    );
    expect(
      (getByRole("checkbox", { name: "tests pass" }) as HTMLInputElement)
        .checked,
    ).toBe(true);
    expect(
      (getByRole("checkbox", { name: "update docs" }) as HTMLInputElement)
        .checked,
    ).toBe(false);
    expect(
      (getByRole("checkbox", { name: "nested task" }) as HTMLInputElement)
        .checked,
    ).toBe(false);
    const loose = render(
      <Markdown text={"- [x] first task\n\n- [ ] second task"} />,
    );
    expect(
      (loose.getByRole("checkbox", { name: "first task" }) as HTMLInputElement)
        .checked,
    ).toBe(true);
    expect(
      (
        loose.getByRole("checkbox", {
          name: "second task",
        }) as HTMLInputElement
      ).checked,
    ).toBe(false);
  });

  test("shares definitions without extending code fences across resources", () => {
    const { container, getByText } = render(
      <Markdown
        text={[
          "First[^n]\n\n```\n[^fake]: code",
          <span key="resource">Report</span>,
          "Again[^N] and [^fake]\n\n[^n]: Actual note",
        ]}
      />,
    );
    expect(container.querySelector("pre")?.textContent).toBe("[^fake]: code\n");
    expect(getByText("Report").previousElementSibling?.tagName).toBe("PRE");
    expect(getByText("Report").nextElementSibling?.textContent).toContain(
      "[^fake]",
    );
    const refs = [...container.querySelectorAll("a[data-footnote-ref]")];
    const notes = container.querySelectorAll(".footnotes li");
    expect(notes).toHaveLength(1);
    expect(notes[0]!.textContent).toContain("Actual note");
    expect(refs).toHaveLength(2);
    expect(refs[0]!.id).not.toBe(refs[1]!.id);
    expect(
      [...notes[0]!.querySelectorAll("a[data-footnote-backref]")].map((link) =>
        link.getAttribute("href"),
      ),
    ).toEqual(refs.map((ref) => `#${ref.id}`));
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

  test("gives repeated and look-alike footnote references distinct ids", () => {
    // Labels `note` and `note-2` would otherwise both produce `fnref-note-2`:
    // once for the second reference to `note` and once for the first
    // reference to `note-2`.
    const { container } = render(
      <Markdown
        text={
          "A[^note] B[^note] C[^note-2] D[^note-2].\n\n[^note]: One.\n[^note-2]: Two."
        }
      />,
    );
    const references = [...container.querySelectorAll("a[data-footnote-ref]")];
    const returns = [...container.querySelectorAll("a[data-footnote-backref]")];
    const ids = [...container.querySelectorAll("[id]")].map(({ id }) => id);
    expect(new Set(ids).size).toBe(ids.length);
    expect(references).toHaveLength(4);
    expect(returns).toHaveLength(4);
    // Every return link lands on the reference it was generated for, in
    // order, and inside the same message.
    for (const [index, reference] of references.entries()) {
      expect(reference.id).not.toBe("");
      expect(returns[index]?.getAttribute("href")).toBe(`#${reference.id}`);
    }
    const notes = [...container.querySelectorAll(".footnotes li")];
    expect(notes).toHaveLength(2);
    expect(references.map((r) => r.getAttribute("href"))).toEqual([
      `#${notes[0]?.id}`,
      `#${notes[0]?.id}`,
      `#${notes[1]?.id}`,
      `#${notes[1]?.id}`,
    ]);
    expect(
      notes.map(
        (note) => [...note.querySelectorAll("a[data-footnote-backref]")].length,
      ),
    ).toEqual([2, 2]);
  });

  test("keeps labels that share an encoded form apart", () => {
    // `a"b` is percent-encoded to `a%22b`, which is also a label of its own.
    // Letter case does not distinguish labels.
    const { container } = render(
      <Markdown
        text={
          'A[^a"b] B[^a%22b] C[^A"B] D[^A%22B] unresolved[^missing].\n\n[^a%22b]: Encoded.\n[^a"b]: Quoted.\n[^unused]: Unused.'
        }
      />,
    );
    const references = [...container.querySelectorAll("a[data-footnote-ref]")];
    const notes = [...container.querySelectorAll(".footnotes li")];
    const ids = [...container.querySelectorAll("[id]")].map(({ id }) => id);
    expect(new Set(ids).size).toBe(ids.length);
    expect(references).toHaveLength(4);
    expect(notes.map((note) => note.textContent?.trim().split(".")[0])).toEqual(
      ["Quoted", "Encoded"],
    );
    expect(references.map((r) => r.getAttribute("href"))).toEqual([
      `#${notes[0]?.id}`,
      `#${notes[1]?.id}`,
      `#${notes[0]?.id}`,
      `#${notes[1]?.id}`,
    ]);
    expect(
      notes.map((note) =>
        [...note.querySelectorAll("a[data-footnote-backref]")].map((link) =>
          link.getAttribute("href"),
        ),
      ),
    ).toEqual([
      [`#${references[0]?.id}`, `#${references[2]?.id}`],
      [`#${references[1]?.id}`, `#${references[3]?.id}`],
    ]);
    expect(container.textContent).toContain("unresolved[^missing]");
  });

  test("keeps a footnote target when an earlier definition streams in", () => {
    const first =
      "First[^one] and second[^two].\n\n[^two]: Second explanation.";
    const { container, rerender } = render(<Markdown text={first} />);
    const target = container
      .querySelector("a[data-footnote-ref]")
      ?.getAttribute("href");
    expect(target).toMatch(/^#/);
    expect(container.querySelector(target!)?.textContent).toContain(
      "Second explanation.",
    );
    rerender(
      <Markdown
        text={`${first}\n\nPlain text.\n\n[^one]: First explanation.`}
      />,
    );
    expect(container.querySelector(target!)?.textContent).toContain(
      "Second explanation.",
    );
    const references = [...container.querySelectorAll("a[data-footnote-ref]")];
    expect(references).toHaveLength(2);
    expect(references[1]?.getAttribute("href")).toBe(target);
  });

  test("keeps scoped footnote IDs when a message remounts", () => {
    const text = "Note[^one].\n\n[^one]: Note text.";
    const first = render(<Markdown text={text} scope="e1" />);
    const ids = [...first.container.querySelectorAll("[id]")].map(
      ({ id }) => id,
    );
    expect(ids.length).toBeGreaterThan(0);
    first.unmount();

    const second = render(<Markdown text={text} scope="e1" />);
    expect(
      [...second.container.querySelectorAll("[id]")].map(({ id }) => id),
    ).toEqual(ids);
    second.unmount();

    const other = render(<Markdown text={text} scope="e2" />);
    const otherIds = [...other.container.querySelectorAll("[id]")].map(
      ({ id }) => id,
    );
    expect(otherIds.some((id) => ids.includes(id))).toBe(false);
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

  test("localizes footnote labels in the selected language", () => {
    const { container } = render(
      <I18nProvider initial={{ lang: "ko", messages: koreanCatalog }}>
        <Markdown text={FOOTNOTE_TEXT} />
      </I18nProvider>,
    );
    expect(container.querySelector(".footnotes h3")?.textContent).toBe(
      "각주 목록",
    );
    const returns = [...container.querySelectorAll("a[data-footnote-backref]")];
    expect(returns.map((link) => link.getAttribute("aria-label"))).toEqual([
      "참조 1(으)로 돌아가기",
      "참조 1, 2번째 위치로 돌아가기",
      "참조 2(으)로 돌아가기",
    ]);
    // Authored Markdown and same-message anchors stay intact.
    const reference = container.querySelector("a[data-footnote-ref]");
    expect(reference?.getAttribute("href")).toBe(
      `#${container.querySelector(".footnotes li")?.id}`,
    );
    expect(returns[0]?.getAttribute("href")).toBe(`#${reference?.id}`);
  });

  test("keeps English footnote labels without a selected language", () => {
    const { container } = render(<Markdown text={FOOTNOTE_TEXT} />);
    expect(container.querySelector(".footnotes h3")?.textContent).toBe(
      "Footnotes",
    );
    expect(
      [...container.querySelectorAll("a[data-footnote-backref]")].map((link) =>
        link.getAttribute("aria-label"),
      ),
    ).toEqual([
      "Back to reference 1",
      "Back to reference 1, occurrence 2",
      "Back to reference 2",
    ]);
  });
});

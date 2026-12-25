// SPDX-License-Identifier: Apache-2.0
import { globSync, readFileSync } from "node:fs";
import * as path from "node:path";
import type { SidebarGroup, SidebarItem } from "@rspress/core";

/** One entry of `guide-sections.json`; both paths are relative to `guide/`. */
interface GuideSection {
  /** The overview page of the section. */
  page: string;
  /** The other pages, in reading order, relative to `page`. */
  pages: string[];
}

type Entry = SidebarItem | SidebarGroup;

interface GuideSidebarOptions {
  /** Absolute path of the content root, `docs/`. */
  docsRoot: string;
  /** Language of the sidebar and of the source pages. */
  lang: string;
  sourceLang: string;
  /** Catalog texts of `lang`. */
  messages: Record<string, string>;
  sections: GuideSection[];
}

const readPage = (file: string): string | undefined => {
  try {
    return readFileSync(file, { encoding: "utf8" });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") {
      return undefined;
    }
    throw error;
  }
};

/**
 * Builds the `/guide/` sidebars of one language from `guide-sections.json`.
 *
 * Every sidebar lists the same sections in the same order. Only the section of
 * the open page shows its pages, so the list stays short. A collapsible
 * Rspress group is not an alternative: its toggle is a `div` without keyboard
 * support, and Tab reaches the links of a collapsed group.
 */
export function guideSidebars({
  docsRoot,
  lang,
  sourceLang,
  messages,
  sections,
}: GuideSidebarOptions): Record<string, Entry[]> {
  const prefix = lang === sourceLang ? "" : `/${lang}`;

  // The sidebar text of a page is its H1, so the two cannot differ and the
  // page translation is the only translation. A page that is not translated
  // yet falls back to the English title, as the catalog texts do.
  const pageTitle = (page: string): string => {
    const content =
      readPage(path.join(docsRoot, lang, "guide", `${page}.md`)) ??
      readPage(path.join(docsRoot, sourceLang, "guide", `${page}.md`));
    if (content === undefined) {
      throw new Error(
        `guide-sections.json lists a page without a source: docs/${sourceLang}/guide/${page}.md`,
      );
    }
    const title = /^# (.+)$/m.exec(content)?.[1]?.trim();
    if (!title) {
      throw new Error(
        `Missing H1 title in the guide page ${page}.md (${lang})`,
      );
    }
    return title;
  };

  const link = (page: string) => `${prefix}/guide/${page}`;
  const item = (page: string): SidebarItem => ({
    text: pageTitle(page),
    link: link(page),
  });

  const entries = (openSection?: string): Entry[] =>
    sections.map(({ page, pages }) => {
      if (page !== openSection || pages.length === 0) {
        return item(page);
      }
      return {
        text: pageTitle(page),
        collapsible: false,
        items: [
          { text: messages["sidebar.overview"], link: link(page) },
          ...pages.map((name) => item(`${page}/${name}`)),
        ],
      };
    });

  if (lang === sourceLang) {
    const listed = new Set(
      sections.flatMap(({ page, pages }) => [
        page,
        ...pages.map((name) => `${page}/${name}`),
      ]),
    );
    for (const file of globSync("**/*.md", {
      cwd: path.join(docsRoot, lang, "guide"),
    })) {
      const page = file.split(path.sep).join("/").replace(/\.md$/, "");
      if (!listed.has(page)) {
        throw new Error(
          `The guide page ${page}.md is missing from guide-sections.json`,
        );
      }
    }
  }

  // Rspress selects the longest key that is a prefix of the open route.
  const sidebars: Record<string, Entry[]> = { [`${prefix}/guide/`]: entries() };
  for (const { page, pages } of sections) {
    if (pages.length > 0) {
      sidebars[link(page)] = entries(page);
    }
  }
  return sidebars;
}

// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { expect, test } from "@rstest/core";
import { Window } from "happy-dom";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

type Color = { r: number; g: number; b: number; a: number };

function parseColor(value: string): Color | undefined {
  const text = value.trim().toLowerCase();
  if (text === "transparent") return { r: 0, g: 0, b: 0, a: 0 };
  const hex = /^#([0-9a-f]{6})([0-9a-f]{2})?$/.exec(text);
  if (hex) {
    const rgb = Number.parseInt(hex[1]!, 16);
    return {
      r: (rgb >> 16) & 255,
      g: (rgb >> 8) & 255,
      b: rgb & 255,
      a: hex[2] ? Number.parseInt(hex[2], 16) / 255 : 1,
    };
  }
  const rgb =
    /^rgba?\(\s*([0-9.]+)[,\s]+([0-9.]+)[,\s]+([0-9.]+)(?:[,\s/]+([0-9.]+))?\s*\)$/.exec(
      text,
    );
  if (!rgb) return undefined;
  return {
    r: Number(rgb[1]),
    g: Number(rgb[2]),
    b: Number(rgb[3]),
    a: rgb[4] === undefined ? 1 : Number(rgb[4]),
  };
}

function luminance(color: Color): number {
  const channel = (value: number) => {
    const scaled = value / 255;
    return scaled <= 0.04045
      ? scaled / 12.92
      : ((scaled + 0.055) / 1.055) ** 2.4;
  };
  return (
    0.2126 * channel(color.r) +
    0.7152 * channel(color.g) +
    0.0722 * channel(color.b)
  );
}

function contrast(first: Color, second: Color): number {
  const [high, low] = [luminance(first), luminance(second)].sort(
    (a, b) => b - a,
  );
  return (high! + 0.05) / (low! + 0.05);
}

function render(scheme: "light" | "dark"): Window {
  const window = new Window({
    url: "http://localhost/",
    settings: { device: { prefersColorScheme: scheme } },
  });
  const style = window.document.createElement("style");
  style.textContent = css;
  window.document.head.appendChild(style);
  window.document.body.innerHTML = `
    <div id="shell" class="gw-app-shell">
      <header class="topbar">
        <div class="workspace-picker"><select id="workspace-select"><option>Default</option></select></div>
        <div class="language-select"><select id="workspace-language"><option>English</option></select></div>
      </header>
      <main class="app-main">
        <article class="table-card">
          <div class="table-toolbar">
            <div class="search-field"><input id="table-search" type="search" /></div>
            <select id="table-toolbar" class="toolbar-select"></select>
            <input id="plain-input" type="text" />
            <textarea id="plain-textarea"></textarea>
            <select id="plain-select"></select>
          </div>
        </article>
        <article class="scope-bar">
          <div class="row"><select id="scope-toolbar" class="toolbar-select"></select></div>
        </article>
        <div class="toolbar-strip">
          <div class="search-field"><input id="canvas-search" type="search" /></div>
        </div>
      </main>
    </div>
    <div class="entry-shell">
      <header class="topbar"><div class="language-select"><select id="welcome-language"></select></div></header>
    </div>`;
  return window;
}

function computedBorder(window: Window, id: string): Color {
  const element = window.document.getElementById(id);
  expect(element, id).not.toBeNull();
  const color = parseColor(window.getComputedStyle(element!).borderColor);
  expect(color, `${id} border color`).toBeDefined();
  return color!;
}

function ancestorBackground(window: Window, id: string): Color {
  const element = window.document.getElementById(id);
  expect(element, id).not.toBeNull();
  for (let node = element!.parentElement; node; node = node.parentElement) {
    const color = parseColor(window.getComputedStyle(node).backgroundColor);
    if (color && color.a > 0) return color;
  }
  throw new Error(`${id} has no opaque ancestor background`);
}

test("light scheme control borders meet 3:1 contrast on each console surface", () => {
  const window = render("light");
  try {
    for (const [name, id] of [
      ["workspace picker", "workspace-select"],
      ["workspace language select", "workspace-language"],
      ["welcome language select", "welcome-language"],
      ["table card search field", "table-search"],
      ["toolbar search field", "canvas-search"],
      ["table card toolbar select", "table-toolbar"],
      ["scope bar toolbar select", "scope-toolbar"],
    ] as const) {
      const border = computedBorder(window, id);
      const background = ancestorBackground(window, id);
      expect(
        contrast(border, background),
        `${name} border contrast`,
      ).toBeGreaterThanOrEqual(3);
    }
  } finally {
    window.close();
  }
});

test("dark scheme and other controls keep their border colors", () => {
  for (const scheme of ["light", "dark"] as const) {
    const window = render(scheme);
    try {
      const dark = scheme === "dark";
      for (const id of [
        "workspace-select",
        "workspace-language",
        "welcome-language",
      ])
        expect(computedBorder(window, id), `${scheme} ${id}`).toEqual(
          dark
            ? { r: 46, g: 46, b: 56, a: 1 }
            : { r: 107, g: 118, b: 132, a: 1 },
        );
      for (const id of [
        "table-search",
        "canvas-search",
        "table-toolbar",
        "scope-toolbar",
      ])
        expect(computedBorder(window, id), `${scheme} ${id}`).toEqual(
          dark
            ? { r: 60, g: 60, b: 71, a: 1 }
            : { r: 107, g: 118, b: 132, a: 1 },
        );
      for (const id of ["plain-input", "plain-textarea", "plain-select"])
        expect(computedBorder(window, id), `${scheme} ${id}`).toEqual(
          dark
            ? { r: 107, g: 118, b: 132, a: 1 }
            : { r: 139, g: 149, b: 161, a: 1 },
        );
    } finally {
      window.close();
    }
  }
});

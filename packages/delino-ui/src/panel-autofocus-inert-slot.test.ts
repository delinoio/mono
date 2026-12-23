// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  alertDialogCloseAttribute,
  getDialogAutoFocusTarget,
  getPanelAutoFocusTarget,
} from "./panel-autofocus.ts";

/**
 * A panel with a shadow host whose light-DOM button is placed in a slot under a
 * wrapper inside the shadow tree. Happy DOM does not implement
 * `Element.assignedSlot`, so define on the button the slot that a browser
 * reports for an open shadow tree.
 */
function createSlottedPanel({
  inert,
  attributes = "data-autofocus",
  rest = `<button id="next" data-autofocus>Next</button>`,
}: {
  inert: "wrapper" | "slot" | "none";
  attributes?: string;
  rest?: string;
}) {
  const content = document.createElement("div");
  content.innerHTML = `<div id="host"><button id="slotted" ${attributes}>Slotted</button></div>${rest}`;
  document.body.append(content);

  const shadow = find(content, "host").attachShadow({ mode: "open" });
  shadow.innerHTML = `<div ${inert === "wrapper" ? "inert" : ""}><slot ${
    inert === "slot" ? "inert" : ""
  }></slot></div>`;
  Object.defineProperty(find(content, "slotted"), "assignedSlot", {
    value: shadow.querySelector("slot"),
  });
  return content;
}

function find(content: ParentNode, id: string) {
  const element = content.querySelector<HTMLElement>(`#${id}`);
  if (!element) {
    throw new Error(`Missing #${id}`);
  }
  return element;
}

afterEach(() => {
  document.body.replaceChildren();
});

describe("automatic focus with slotted controls", () => {
  for (const [name, resolve] of [
    ["panel", (content: HTMLElement) => getPanelAutoFocusTarget(content)],
    ["dialog", (content: HTMLElement) => getDialogAutoFocusTarget(content)],
  ] as const) {
    for (const inert of ["wrapper", "slot"] as const) {
      test(`${name}: skips a marked control under an inert ${inert}`, () => {
        const content = createSlottedPanel({ inert });
        expect(resolve(content)).toBe(find(content, "next"));
      });
    }

    test(`${name}: selects a marked control in an active slot first`, () => {
      const content = createSlottedPanel({ inert: "none" });
      expect(resolve(content)).toBe(find(content, "slotted"));
    });

    test(`${name}: skips an unmarked control under an inert wrapper`, () => {
      const content = createSlottedPanel({
        inert: "wrapper",
        attributes: "",
        rest: `<button id="next">Next</button>`,
      });
      expect(resolve(content)).toBe(find(content, "next"));
    });
  }

  test("skips a slotted close button of an alert dialog", () => {
    const content = createSlottedPanel({
      inert: "wrapper",
      attributes: alertDialogCloseAttribute,
      rest: `<button id="other">Other</button><button id="close" ${alertDialogCloseAttribute}>Close</button>`,
    });
    expect(getPanelAutoFocusTarget(content, { alert: true })).toBe(
      find(content, "close"),
    );
  });

  test("skips controls of a panel inside an inert shadow host", () => {
    const host = document.createElement("div");
    host.setAttribute("inert", "");
    document.body.append(host);
    const content = document.createElement("div");
    content.innerHTML = `<button data-autofocus>Inside</button>`;
    host.attachShadow({ mode: "open" }).append(content);

    expect(getPanelAutoFocusTarget(content)).toBe(content);
  });
});

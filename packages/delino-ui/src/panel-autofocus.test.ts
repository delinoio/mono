// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { Window } from "happy-dom";
import {
  alertDialogCloseAttribute,
  getDialogAutoFocusTarget,
  getPanelAutoFocusTarget,
} from "./panel-autofocus.ts";

// A panel can render into another same-origin document, such as an iframe.
// Its elements are instances of that window's constructors, not the global
// ones. Happy DOM gives each `Window` its own constructors, so a second window
// stands in for the iframe realm.
const windows: Window[] = [];

function createForeignPanel(markup: string) {
  const foreign = new Window();
  windows.push(foreign);
  const content = foreign.document.createElement("div");
  content.innerHTML = markup;
  foreign.document.body.append(content);
  return content as unknown as HTMLElement;
}

function field(content: HTMLElement, id: string) {
  const element = content.querySelector(`#${id}`);
  if (!element) {
    throw new Error(`Missing #${id}`);
  }
  return element;
}

afterEach(() => {
  for (const foreign of windows.splice(0)) {
    void foreign.happyDOM.close();
  }
});

describe("automatic focus in another document", () => {
  test("uses separate constructors for the foreign document", () => {
    const content = createForeignPanel(`<input id="a" />`);
    expect(field(content, "a") instanceof HTMLElement).toBe(false);
  });

  for (const [name, resolve] of [
    ["panel", (content: HTMLElement) => getPanelAutoFocusTarget(content)],
    ["dialog", (content: HTMLElement) => getDialogAutoFocusTarget(content)],
  ] as const) {
    test(`${name}: selects a marked field after an earlier close button`, () => {
      const content = createForeignPanel(
        `<button id="close">Cancel</button><input id="name" data-autofocus />`,
      );
      expect(resolve(content)).toBe(field(content, "name"));
    });

    test(`${name}: skips a disabled marked field`, () => {
      const content = createForeignPanel(
        `<button id="close">Cancel</button>
         <input id="off" data-autofocus disabled />
         <input id="name" autofocus />`,
      );
      expect(resolve(content)).toBe(field(content, "name"));
    });

    test(`${name}: skips a marked field in an inert subtree`, () => {
      const content = createForeignPanel(
        `<button id="close">Cancel</button>
         <div inert><input id="off" data-autofocus /></div>
         <input id="name" data-autofocus />`,
      );
      expect(resolve(content)).toBe(field(content, "name"));
    });

    test(`${name}: skips an unchecked radio whose group has a checked member`, () => {
      const content = createForeignPanel(
        `<button id="close">Cancel</button>
         <input id="plan-a" type="radio" name="plan" data-autofocus />
         <input id="plan-b" type="radio" name="plan" checked />`,
      );
      expect(resolve(content)).toBe(field(content, "close"));
    });

    test(`${name}: selects an unchecked radio when no group member is checked`, () => {
      const content = createForeignPanel(
        `<button id="close">Cancel</button>
         <input id="plan-a" type="radio" name="plan" data-autofocus />
         <input id="plan-b" type="radio" name="plan" />`,
      );
      expect(resolve(content)).toBe(field(content, "plan-a"));
    });

    test(`${name}: skips a marked noneditable contenteditable element`, () => {
      for (const value of ["invalid", "false", "FALSE"]) {
        const content = createForeignPanel(
          `<div contenteditable="${value}" data-autofocus>Note</div>
           <button id="save" data-autofocus>Save</button>`,
        );
        expect(resolve(content)).toBe(field(content, "save"));
      }
    });

    test(`${name}: selects a marked editing host`, () => {
      for (const value of ["", "true", "plaintext-only", "TRUE"]) {
        for (const markup of [
          `<div id="note" contenteditable="${value}" data-autofocus></div>`,
          // Neither a `false` nor an invalid ancestor makes the host nested.
          `<div contenteditable="false"><div id="note" contenteditable="${value}" data-autofocus></div></div>`,
          `<div contenteditable="invalid"><div id="note" contenteditable="${value}" data-autofocus></div></div>`,
        ]) {
          const content = createForeignPanel(
            `${markup}<button data-autofocus>Save</button>`,
          );
          expect(resolve(content)).toBe(field(content, "note"));
        }
      }
    });

    test(`${name}: skips a marked host nested in another editing host`, () => {
      const content = createForeignPanel(
        `<div contenteditable="true"><div contenteditable="invalid"><div contenteditable="true" data-autofocus></div></div></div>
         <button id="save" data-autofocus>Save</button>`,
      );
      expect(resolve(content)).toBe(field(content, "save"));
    });

    test(`${name}: falls back to the first tabbable descendant without a marker`, () => {
      const content = createForeignPanel(
        `<span>Text</span><button id="close">Cancel</button><input id="name" />`,
      );
      expect(resolve(content)).toBe(field(content, "close"));
    });

    test(`${name}: falls back to the panel without a tabbable descendant`, () => {
      const content = createForeignPanel(`<span>Text</span>`);
      expect(resolve(content)).toBe(content);
    });

    test(`${name}: does not throw for a document without a view`, () => {
      const foreign = new Window();
      windows.push(foreign);
      const detached = foreign.document.implementation.createHTMLDocument();
      expect(detached.defaultView).toBeNull();
      const content = detached.createElement("div");
      content.innerHTML = `<input id="name" data-autofocus />`;
      detached.body.append(content);
      expect(resolve(content as unknown as HTMLElement)).toBe(content);
    });
  }

  test("alert dialog: prefers a marked field, then the close buttons", () => {
    const withMarker = createForeignPanel(
      `<button ${alertDialogCloseAttribute}>No</button><input id="name" data-autofocus />`,
    );
    expect(getPanelAutoFocusTarget(withMarker, { alert: true })).toBe(
      field(withMarker, "name"),
    );

    const withoutMarker = createForeignPanel(
      `<input id="name" /><button id="no" ${alertDialogCloseAttribute}>No</button>`,
    );
    expect(getPanelAutoFocusTarget(withoutMarker, { alert: true })).toBe(
      field(withoutMarker, "no"),
    );
  });
});

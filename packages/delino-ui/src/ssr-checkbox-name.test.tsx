// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  within,
} from "@testing-library/react";
import { Window } from "happy-dom";
import { createPortal } from "react-dom";
import { renderToString } from "react-dom/server";
import { Checkbox, CheckboxGroup } from "./checkbox.tsx";

afterEach(cleanup);

async function mountStatic(fixture: React.ReactElement) {
  const container = document.createElement("div");
  container.innerHTML = renderToString(fixture);
  document.body.append(container);
  return {
    container,
    scope: within(container),
    hydrate: async () => {
      render(fixture, { container, hydrate: true });
      await act(async () => {});
    },
  };
}

test("names each custom checkbox from its own visible label before and after hydration", async () => {
  const fixture = (
    <>
      <Checkbox label="Default" description="Default help" />
      <Checkbox label="Div" render={<div />} description="Div help" />
      <Checkbox label="Span" render={<span />} />
      <Checkbox label="Callback" render={(props) => <div {...props} />} />
    </>
  );
  const { container, scope, hydrate } = await mountStatic(fixture);
  const byName = (name: string) => scope.getByRole("checkbox", { name });
  const controls = {
    default: byName("Default"),
    div: byName("Div"),
    span: byName("Span"),
    callback: byName("Callback"),
  };

  expect(controls.default.tagName).toBe("BUTTON");
  expect(controls.div.tagName).toBe("DIV");
  expect(controls.span.tagName).toBe("SPAN");
  expect(controls.callback.tagName).toBe("DIV");
  // The default control keeps its native label and gets no extra reference.
  expect(controls.default.getAttribute("aria-labelledby")).toBeNull();
  const ids = ["Div", "Span", "Callback"].map((text) => {
    const label = scope.getByText(text);
    expect(label.id).toBeTruthy();
    return label.id;
  });
  expect(new Set(ids).size).toBe(3);
  expect(controls.div.getAttribute("aria-labelledby")).toBe(ids[0]);
  expect(controls.span.getAttribute("aria-labelledby")).toBe(ids[1]);
  expect(controls.callback.getAttribute("aria-labelledby")).toBe(ids[2]);
  // The description association is unchanged.
  expect(
    within(container).getByRole("checkbox", {
      name: "Div",
      description: "Div help",
    }),
  ).toBe(controls.div);

  await hydrate();

  expect(byName("Default")).toBe(controls.default);
  expect(byName("Div")).toBe(controls.div);
  expect(byName("Span")).toBe(controls.span);
  expect(byName("Callback")).toBe(controls.callback);
  expect(controls.div.getAttribute("aria-labelledby")).toBe(ids[0]);
  expect(controls.span.getAttribute("aria-labelledby")).toBe(ids[1]);
  expect(controls.callback.getAttribute("aria-labelledby")).toBe(ids[2]);
  expect(
    within(container).getByRole("checkbox", {
      name: "Div",
      description: "Div help",
    }),
  ).toBe(controls.div);
});

test("keeps explicit names on the checkbox props and on elements and callbacks", async () => {
  const fixture = (
    <>
      <span id="terms-name">Terms of service</span>
      <span id="privacy-name">Privacy notice</span>
      <Checkbox label="One" render={<div />} aria-label="Marketing emails" />
      <Checkbox label="Two" render={<div />} aria-labelledby="terms-name" />
      <Checkbox label="Three" render={<div aria-label="Product news" />} />
      <Checkbox label="Four" render={<div aria-labelledby="privacy-name" />} />
      <Checkbox
        label="Five"
        render={(props) => <div {...props} aria-label="Release notes" />}
      />
    </>
  );
  const { scope, hydrate } = await mountStatic(fixture);
  const names = [
    "Marketing emails",
    "Terms of service",
    "Product news",
    "Privacy notice",
    "Release notes",
  ];
  const controls = names.map((name) => scope.getByRole("checkbox", { name }));

  await hydrate();

  expect(names.map((name) => scope.getByRole("checkbox", { name }))).toEqual(
    controls,
  );
});

test("names custom checkboxes inside a group before and after hydration", async () => {
  const fixture = (
    <CheckboxGroup aria-label="Toppings" defaultValue={["olives"]}>
      <Checkbox value="cheese" label="Cheese" render={<div />} />
      <Checkbox value="olives" label="Olives" />
      <Checkbox value="ham" label="Ham" render={<span />} />
    </CheckboxGroup>
  );
  const { scope, hydrate } = await mountStatic(fixture);
  const cheese = scope.getByRole("checkbox", { name: "Cheese" });
  const olives = scope.getByRole("checkbox", { name: "Olives" });
  const ham = scope.getByRole("checkbox", { name: "Ham" });
  expect(olives.getAttribute("aria-checked")).toBe("true");

  await hydrate();

  expect(scope.getByRole("checkbox", { name: "Cheese" })).toBe(cheese);
  expect(scope.getByRole("checkbox", { name: "Olives" })).toBe(olives);
  expect(scope.getByRole("checkbox", { name: "Ham" })).toBe(ham);
  expect(cheese.getAttribute("aria-checked")).toBe("false");
  expect(olives.getAttribute("aria-checked")).toBe("true");
});

// happy-dom still runs the native label activation after a handler cancels
// the click, and a real browser does not. A label click can therefore toggle a
// custom checkbox more than once here, always an odd number of times when the
// label forwards it. These tests check the end state and the cancelled click,
// not the number of toggles. A Chromium run checks the exact behavior.
test("toggles the visual checkbox and the hidden input together from the label", async () => {
  const fixture = (
    <form aria-label="Preferences">
      <Checkbox name="custom" value="c" label="Custom" render={<div />} />
      <Checkbox
        name="preset"
        value="s"
        label="Preset"
        render={<div />}
        defaultChecked
      />
      <Checkbox
        name="callback"
        value="b"
        label="Callback"
        render={(props) => <div {...props} />}
      />
    </form>
  );
  const { scope, hydrate } = await mountStatic(fixture);
  await hydrate();
  const form = scope.getByRole<HTMLFormElement>("form", {
    name: "Preferences",
  });
  const values = () => {
    const data = new FormData(form);
    return ["custom", "preset", "callback"].map((name) => data.get(name));
  };
  const custom = scope.getByRole("checkbox", { name: "Custom" });
  const customInput = form.querySelector<HTMLInputElement>(
    'input[name="custom"]',
  );

  expect(values()).toEqual([null, "s", null]);

  // The label cancels its own click, so the browser does not forward it to
  // the hidden input, and then toggles the visible checkbox.
  expect(fireEvent.click(scope.getByText("Custom"))).toBe(false);
  expect(custom.getAttribute("aria-checked")).toBe("true");
  expect(customInput?.checked).toBe(true);
  expect(values()).toEqual(["c", "s", null]);

  fireEvent.click(scope.getByText("Custom"));
  expect(custom.getAttribute("aria-checked")).toBe("false");
  expect(customInput?.checked).toBe(false);
  expect(values()).toEqual([null, "s", null]);

  fireEvent.click(scope.getByText("Preset"));
  expect(values()).toEqual([null, null, null]);
  fireEvent.click(scope.getByText("Preset"));
  expect(values()).toEqual([null, "s", null]);

  fireEvent.click(scope.getByText("Callback"));
  expect(values()).toEqual([null, "s", "b"]);
});

test("leaves the label of a default checkbox to the browser", () => {
  const { container } = render(<Checkbox name="plain" label="Plain" />);

  expect(fireEvent.click(within(container).getByText("Plain"))).toBe(true);
});

test("ignores the label of a disabled custom checkbox", async () => {
  const fixture = (
    <form aria-label="Preferences">
      <Checkbox
        name="locked"
        value="l"
        label="Locked"
        render={<div />}
        disabled
      />
    </form>
  );
  const { scope, hydrate } = await mountStatic(fixture);
  await hydrate();
  const form = scope.getByRole<HTMLFormElement>("form", {
    name: "Preferences",
  });

  fireEvent.click(scope.getByText("Locked"));

  expect(
    scope
      .getByRole("checkbox", { name: "Locked" })
      .getAttribute("aria-checked"),
  ).toBe("false");
  expect(new FormData(form).get("locked")).toBeNull();
});

test("keeps a controlled custom checkbox on the caller's value", async () => {
  const requests: unknown[] = [];
  const fixture = (
    <form aria-label="Preferences">
      <Checkbox
        name="controlled"
        value="t"
        label="Controlled"
        render={<div />}
        checked={false}
        onCheckedChange={(checked) => requests.push(checked)}
      />
    </form>
  );
  const { scope, hydrate } = await mountStatic(fixture);
  await hydrate();
  const form = scope.getByRole<HTMLFormElement>("form", {
    name: "Preferences",
  });

  fireEvent.click(scope.getByText("Controlled"));

  expect(requests).toContain(true);
  expect(
    scope
      .getByRole("checkbox", { name: "Controlled" })
      .getAttribute("aria-checked"),
  ).toBe("false");
  expect(new FormData(form).get("controlled")).toBeNull();
});

// A checkbox can render through a portal into another same-origin document,
// such as an iframe. Happy DOM gives each `Window` its own constructors, so a
// second window stands in for the iframe realm.
const foreignWindows: Window[] = [];
let restoreDispatch = () => {};

// Workaround: the UI SDK observes the document with the global
// `MutationObserver`, and Happy DOM throws when that observer receives a node
// of another window. A real browser accepts it. Scope: these tests only.
// Remove it when Happy DOM observes nodes of any window.
const observe = MutationObserver.prototype.observe;

beforeEach(() => {
  MutationObserver.prototype.observe = function (target, options) {
    if (target.ownerDocument !== document && target !== document) {
      return;
    }
    return observe.call(this, target, options);
  };
});

afterEach(() => {
  // Unmount before the foreign windows close.
  cleanup();
  MutationObserver.prototype.observe = observe;
  restoreDispatch();
  for (const foreign of foreignWindows.splice(0)) {
    void foreign.happyDOM.close();
  }
});

function renderInForeignDocument(fixture: React.ReactElement) {
  const foreign = new Window();
  foreignWindows.push(foreign);
  // Workaround: the UI SDK dispatches events built with the global `Event`
  // after it changes a hidden input, and Happy DOM rejects an event of another
  // window. A real browser accepts it. Scope: these tests only. Remove it
  // when Happy DOM accepts events of any window.
  let owner: object | null = Object.getPrototypeOf(foreign.document.body);
  while (owner && !Object.hasOwn(owner, "dispatchEvent")) {
    owner = Object.getPrototypeOf(owner);
  }
  const target = owner as EventTarget;
  const dispatchEvent = target.dispatchEvent;
  restoreDispatch = () => {
    target.dispatchEvent = dispatchEvent;
  };
  target.dispatchEvent = function (event) {
    return dispatchEvent.call(
      this,
      event instanceof foreign.Event
        ? event
        : (new foreign.Event(event.type, {
            bubbles: event.bubbles,
            cancelable: event.cancelable,
            composed: event.composed,
          }) as unknown as Event),
    );
  };
  const host = foreign.document.createElement("div");
  foreign.document.body.append(host);
  render(createPortal(fixture, host as unknown as HTMLElement));
  return {
    scope: within(host as unknown as HTMLElement),
    formData: (form: HTMLFormElement) =>
      new foreign.FormData(form as unknown as never) as unknown as FormData,
    // `fireEvent` rejects events built by another window, so dispatch a click
    // from the window that owns the element. Returns false when cancelled.
    click: (element: HTMLElement) => {
      let proceeded = true;
      act(() => {
        proceeded = element.dispatchEvent(
          new foreign.MouseEvent("click", {
            bubbles: true,
            cancelable: true,
          }) as unknown as Event,
        );
      });
      return proceeded;
    },
  };
}

test("toggles a custom checkbox from its label in another document", () => {
  const { scope, click, formData } = renderInForeignDocument(
    <form aria-label="Preferences">
      <Checkbox name="custom" value="c" label="Custom" render={<div />} />
      <Checkbox
        name="locked"
        value="l"
        label="Locked"
        render={<div />}
        disabled
      />
      <Checkbox
        name="linked"
        value="k"
        label={<a href="#docs">Docs</a>}
        render={<div />}
      />
    </form>,
  );
  const form = scope.getByRole<HTMLFormElement>("form", {
    name: "Preferences",
  });
  const custom = scope.getByRole("checkbox", { name: "Custom" });
  expect(custom instanceof Element).toBe(false);

  expect(click(scope.getByText("Custom"))).toBe(false);
  expect(custom.getAttribute("aria-checked")).toBe("true");
  expect(formData(form).get("custom")).toBe("c");

  click(scope.getByText("Custom"));
  expect(custom.getAttribute("aria-checked")).toBe("false");
  expect(formData(form).get("custom")).toBeNull();

  click(scope.getByText("Locked"));
  expect(
    scope
      .getByRole("checkbox", { name: "Locked" })
      .getAttribute("aria-checked"),
  ).toBe("false");
  expect(formData(form).get("locked")).toBeNull();

  // An interactive child keeps its own behavior.
  expect(click(scope.getByText("Docs"))).toBe(true);
  expect(formData(form).get("linked")).toBeNull();
});

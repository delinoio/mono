// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, fireEvent, render } from "@testing-library/react";
import * as React from "react";
import { createPortal } from "react-dom";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
  DialogTrigger,
  type DialogContentProps,
} from "./dialog.tsx";
import { TextField } from "./text-field.tsx";

const frames: HTMLIFrameElement[] = [];

afterEach(() => {
  cleanup();
  for (const frame of frames.splice(0)) {
    frame.remove();
  }
});

/**
 * A same-origin iframe that reports focus as a browser does: while focus is
 * inside it, the outer document's active element is the iframe. Happy DOM does
 * that only for an explicit `focus()` on the iframe, so focus that enters the
 * frame also focuses the iframe.
 */
function createFrame() {
  const frame = document.createElement("iframe");
  document.body.append(frame);
  frames.push(frame);
  const frameDocument = frame.contentDocument as Document;
  frameDocument.addEventListener("focusin", () => {
    if (document.activeElement !== frame) {
      frame.focus();
    }
  });
  return frameDocument;
}

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 50));
  });
}

async function open(trigger: HTMLElement) {
  // Happy DOM does not focus on click, so focus the opener by hand.
  trigger.focus();
  await act(async () => {
    fireEvent.click(trigger);
  });
  await settle();
}

enum TriggerPlacement {
  OuterDocument,
  Frame,
}

async function openFrameDialog(
  fields: React.ReactNode,
  {
    triggerPlacement = TriggerPlacement.OuterDocument,
    initialFocus,
  }: {
    triggerPlacement?: TriggerPlacement;
    initialFocus?: DialogContentProps["initialFocus"];
  } = {},
) {
  const frameDocument = createFrame();
  const dialog = (
    <Dialog>
      <DialogTrigger>Open</DialogTrigger>
      <DialogContent container={frameDocument.body} initialFocus={initialFocus}>
        <DialogTitle>Edit</DialogTitle>
        <DialogClose>Cancel</DialogClose>
        {fields}
      </DialogContent>
    </Dialog>
  );
  const inFrame = triggerPlacement === TriggerPlacement.Frame;
  render(inFrame ? createPortal(dialog, frameDocument.body) : dialog);
  const trigger = (inFrame ? frameDocument : document).querySelector(
    "button",
  ) as HTMLElement;
  await open(trigger);
  return frameDocument;
}

function element(frameDocument: Document, selector: string) {
  const found = frameDocument.querySelector<HTMLElement>(selector);
  if (!found) {
    throw new Error(`Missing ${selector}`);
  }
  return found;
}

const native = <input aria-label="Native" autoFocus />;

describe("DialogContent in a same-origin iframe", () => {
  test("focuses a native autoFocus input after an earlier close button", async () => {
    const frameDocument = await openFrameDialog(native);

    expect(frameDocument.activeElement).toBe(
      element(frameDocument, "[aria-label=Native]"),
    );
  });

  test("focuses a native autoFocus input when the trigger is in the iframe", async () => {
    const frameDocument = await openFrameDialog(native, {
      triggerPlacement: TriggerPlacement.Frame,
    });

    expect(frameDocument.activeElement).toBe(
      element(frameDocument, "[aria-label=Native]"),
    );
  });

  test("focuses a marked Delino field before a native autoFocus input", async () => {
    const frameDocument = await openFrameDialog(
      <>
        {native}
        <TextField label="Critical" autoFocus />
      </>,
    );

    expect(frameDocument.activeElement).toBe(
      element(frameDocument, "[data-autofocus]"),
    );
  });

  test("honors an explicit initialFocus over a native autoFocus input", async () => {
    const frameDocument = await openFrameDialog(
      <>
        {native}
        <input aria-label="Explicit" />
      </>,
      { initialFocus: "[aria-label=Explicit]" },
    );

    expect(frameDocument.activeElement).toBe(
      element(frameDocument, "[aria-label=Explicit]"),
    );
  });
});

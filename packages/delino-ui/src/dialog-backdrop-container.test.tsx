// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  AlertDialog,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "./alert-dialog.tsx";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
  DialogTrigger,
} from "./dialog.tsx";

afterEach(() => {
  cleanup();
});

type Placement = { root?: boolean; content?: boolean };

type Targets = {
  rootTarget: HTMLElement;
  contentTarget: ShadowRoot;
  trigger: HTMLElement;
};

const BACKDROP = ".dui-dialog-backdrop";
const PANEL = "[role='dialog'], [role='alertdialog']";

function createTargets() {
  const rootTarget = document.createElement("div");
  const contentHost = document.createElement("div");
  document.body.append(rootTarget, contentHost);
  return {
    rootTarget,
    contentTarget: contentHost.attachShadow({ mode: "open" }),
  };
}

async function openTrigger(name: string) {
  // happy-dom does not focus on click, so focus the opener by hand to let the
  // SDK record it for focus restoration.
  const trigger = screen.getByRole("button", { name });
  trigger.focus();
  await act(async () => {
    fireEvent.click(trigger);
  });
  return trigger;
}

async function openDialog({ root, content }: Placement): Promise<Targets> {
  const { rootTarget, contentTarget } = createTargets();
  render(
    <Dialog container={root ? rootTarget : undefined}>
      <DialogTrigger>Open dialog</DialogTrigger>
      <DialogContent container={content ? contentTarget : undefined}>
        <DialogTitle>Rename</DialogTitle>
        <DialogClose>Cancel</DialogClose>
      </DialogContent>
    </Dialog>,
  );
  return {
    rootTarget,
    contentTarget,
    trigger: await openTrigger("Open dialog"),
  };
}

async function openAlertDialog({ root, content }: Placement): Promise<Targets> {
  const { rootTarget, contentTarget } = createTargets();
  render(
    <AlertDialog container={root ? rootTarget : undefined}>
      <AlertDialogTrigger>Open alert</AlertDialogTrigger>
      <AlertDialogContent container={content ? contentTarget : undefined}>
        <AlertDialogTitle>Delete?</AlertDialogTitle>
        <AlertDialogDescription>This cannot be undone.</AlertDialogDescription>
        <AlertDialogClose value="cancel">Cancel</AlertDialogClose>
      </AlertDialogContent>
    </AlertDialog>,
  );
  return {
    rootTarget,
    contentTarget,
    trigger: await openTrigger("Open alert"),
  };
}

describe.each([
  { name: "DialogContent", open: openDialog },
  { name: "AlertDialogContent", open: openAlertDialog },
])("$name backdrop container", ({ open }) => {
  test("places the backdrop and panel in the content container", async () => {
    const { rootTarget, contentTarget } = await open({ content: true });
    expect(contentTarget.querySelectorAll(BACKDROP).length).toBe(1);
    expect(contentTarget.querySelector(PANEL)).not.toBeNull();
    expect(rootTarget.querySelector(BACKDROP)).toBeNull();
    expect(document.querySelectorAll(BACKDROP).length).toBe(0);
  });

  test("prefers the content container over the root container", async () => {
    const { rootTarget, contentTarget } = await open({
      root: true,
      content: true,
    });
    expect(contentTarget.querySelectorAll(BACKDROP).length).toBe(1);
    expect(contentTarget.querySelector(PANEL)).not.toBeNull();
    expect(rootTarget.querySelector(BACKDROP)).toBeNull();
    expect(rootTarget.querySelector(PANEL)).toBeNull();
  });

  test("inherits the root container without a content container", async () => {
    const { rootTarget, contentTarget } = await open({ root: true });
    expect(rootTarget.querySelectorAll(BACKDROP).length).toBe(1);
    expect(rootTarget.querySelector(PANEL)).not.toBeNull();
    expect(contentTarget.querySelector(BACKDROP)).toBeNull();
  });

  test("keeps the default placement without any container", async () => {
    const { rootTarget, contentTarget } = await open({});
    expect(document.querySelectorAll(BACKDROP).length).toBe(1);
    expect(rootTarget.querySelector(BACKDROP)).toBeNull();
    expect(contentTarget.querySelector(BACKDROP)).toBeNull();
  });

  test("closes on Escape and returns focus to the trigger", async () => {
    const { contentTarget, trigger } = await open({ content: true });
    const panel = contentTarget.querySelector(PANEL) as HTMLElement;
    await act(async () => {
      fireEvent.keyDown(panel, { key: "Escape" });
    });
    expect(panel.hasAttribute("data-closed")).toBe(true);
    await waitFor(() => expect(document.activeElement).toBe(trigger));
  });
});

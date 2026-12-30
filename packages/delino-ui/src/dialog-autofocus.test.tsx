// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import * as React from "react";
import { createPortal } from "react-dom";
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
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "./alert-dialog.tsx";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogTitle,
  DialogTrigger,
} from "./dialog.tsx";
import {
  Drawer,
  DrawerClose,
  DrawerContent,
  DrawerTitle,
  DrawerTrigger,
} from "./drawer.tsx";
import { NumberInput } from "./number-input.tsx";
import { PasswordInput } from "./password-input.tsx";
import {
  Popover,
  PopoverClose,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from "./popover.tsx";
import { TextField } from "./text-field.tsx";
import { Textarea } from "./textarea.tsx";

afterEach(() => {
  cleanup();
});

describe("autoFocus inside Dialog", () => {
  // React does not render an `autofocus` attribute for the `autoFocus` prop.
  // The wrappers add `data-autofocus` so Dialog can pick the opening target.
  function DialogWith({ children }: { children?: React.ReactNode }) {
    return (
      <Dialog>
        <DialogTrigger>Open</DialogTrigger>
        <DialogContent>
          <DialogClose>Close</DialogClose>
          <DialogTitle>Rename</DialogTitle>
          {children}
        </DialogContent>
      </Dialog>
    );
  }

  async function openDialog() {
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Open" }));
    });
    // Wait for the open effects that move focus into the dialog.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
  }

  test("skips an inert autofocus field and selects the first eligible marker", async () => {
    render(
      <DialogWith>
        <div inert>
          <TextField label="Unavailable" autoFocus />
        </div>
        <TextField label="First available" autoFocus />
        <Textarea label="Second available" autoFocus />
      </DialogWith>,
    );
    await openDialog();

    expect(
      screen.getByLabelText("Unavailable").hasAttribute("data-autofocus"),
    ).toBe(true);
    expect(document.activeElement).toBe(
      screen.getByLabelText("First available"),
    );
  });

  test("uses the first tabbable element when every autofocus marker is ineligible", async () => {
    render(
      <DialogWith>
        <div inert>
          <TextField label="Unavailable" autoFocus />
        </div>
        <input aria-label="Disabled" data-autofocus disabled />
      </DialogWith>,
    );
    await openDialog();

    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Close" }),
    );
  });

  test("focuses the dialog panel when no descendant is tabbable", async () => {
    render(
      <Dialog>
        <DialogTrigger>Open</DialogTrigger>
        <DialogContent>
          <DialogTitle>Rename</DialogTitle>
          <div inert>
            <TextField label="Unavailable" autoFocus />
          </div>
        </DialogContent>
      </Dialog>,
    );
    await openDialog();

    expect(document.activeElement).toBe(
      screen.getByRole("dialog", { name: "Rename" }),
    );
  });

  test("focuses the first tabbable element without an autoFocus input", async () => {
    render(
      <DialogWith>
        <TextField label="Name" />
        <Textarea label="Message" />
      </DialogWith>,
    );
    await openDialog();

    expect(
      screen
        .getByRole("textbox", { name: "Name" })
        .hasAttribute("data-autofocus"),
    ).toBe(false);
    expect(
      screen
        .getByRole("textbox", { name: "Message" })
        .hasAttribute("data-autofocus"),
    ).toBe(false);
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Close" }),
    );
  });

  // The marker belongs on the control. Other SDK panels check only the first
  // match, so a marker on the non-tabbable root can obscure the control.
  test("keeps the NumberInput control as the only data-autofocus target with autoFocus and a caller data-autofocus", async () => {
    render(
      <DialogWith>
        <NumberInput label="Amount" autoFocus data-autofocus="" />
      </DialogWith>,
    );
    await openDialog();

    const input = screen.getByRole("textbox", { name: "Amount" });
    const targets = document.querySelectorAll("[data-autofocus]");
    expect(targets.length).toBe(1);
    expect(targets[0]).toBe(input);
    expect(document.activeElement).toBe(input);
  });

  test("keeps the PasswordInput control as the only data-autofocus target with autoFocus and a caller data-autofocus", async () => {
    render(
      <DialogWith>
        <PasswordInput label="Password" autoFocus data-autofocus="" />
      </DialogWith>,
    );
    await openDialog();

    const input = screen.getByLabelText("Password");
    const targets = document.querySelectorAll("[data-autofocus]");
    expect(targets.length).toBe(1);
    expect(targets[0]).toBe(input);
    expect(document.activeElement).toBe(input);
  });

  test("ignores a caller data-autofocus on NumberInput without autoFocus", async () => {
    render(
      <DialogWith>
        <NumberInput label="Amount" data-autofocus="" />
      </DialogWith>,
    );
    await openDialog();

    expect(document.querySelectorAll("[data-autofocus]").length).toBe(0);
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Close" }),
    );
  });

  test("ignores a caller data-autofocus on PasswordInput without autoFocus", async () => {
    render(
      <DialogWith>
        <PasswordInput label="Password" data-autofocus="" />
      </DialogWith>,
    );
    await openDialog();

    expect(document.querySelectorAll("[data-autofocus]").length).toBe(0);
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Close" }),
    );
  });

  // A controlled Dialog without a DialogTrigger, like the Create organization
  // dialog of the OwnSand console: the opener is any button that sets `open`.
  function ControlledDialog({ children }: { children?: React.ReactNode }) {
    return <ControlledDialogWith>{children}</ControlledDialogWith>;
  }

  function ControlledDialogWith({
    children,
    initialFocus,
    finalFocus,
  }: {
    children?: React.ReactNode;
    initialFocus?: React.ComponentProps<typeof DialogContent>["initialFocus"];
    finalFocus?: React.ComponentProps<typeof DialogContent>["finalFocus"];
  }) {
    const [open, setOpen] = React.useState(false);
    return (
      <>
        <button type="button" onClick={() => setOpen(true)}>
          Open
        </button>
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent initialFocus={initialFocus} finalFocus={finalFocus}>
            <DialogTitle>Create</DialogTitle>
            {children}
            <DialogActions>
              <DialogClose>Cancel</DialogClose>
            </DialogActions>
          </DialogContent>
        </Dialog>
      </>
    );
  }

  async function openControlled() {
    const opener = screen.getByRole("button", { name: "Open" });
    await act(async () => {
      opener.focus();
      fireEvent.click(opener);
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    return opener;
  }

  async function settle() {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
  }

  test("returns focus to the opener after Escape when the input has no autoFocus", async () => {
    render(
      <ControlledDialog>
        <TextField label="Name" />
      </ControlledDialog>,
    );
    const opener = await openControlled();

    await act(async () => {
      fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
    });
    await settle();

    expect(document.activeElement).toBe(opener);
  });

  // A native `autoFocus` input is not a Delino field, so it cannot defer to
  // the SDK. React focuses it at the opening commit, before the SDK captures
  // the opener.
  describe("with a native autoFocus input", () => {
    test("focuses the input after the close button and returns focus to the DialogTrigger on Escape", async () => {
      render(
        <DialogWith>
          <input aria-label="Native" autoFocus />
        </DialogWith>,
      );
      await openDialog();
      const trigger = screen.getByRole("button", { name: "Open" });

      expect(document.activeElement).toBe(
        screen.getByRole("textbox", { name: "Native" }),
      );

      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
      });
      await settle();

      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement).toBe(trigger);
    });

    test("focuses the input after a close button and returns focus to a controlled opener on Escape", async () => {
      render(
        <ControlledDialog>
          <DialogClose>Close</DialogClose>
          <input aria-label="Native" autoFocus />
        </ControlledDialog>,
      );
      const opener = await openControlled();

      expect(document.activeElement).toBe(
        screen.getByRole("textbox", { name: "Native" }),
      );

      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
      });
      await settle();

      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement).toBe(opener);
    });

    test("keeps a marked field ahead of the native input", async () => {
      render(
        <ControlledDialog>
          <input aria-label="Native" autoFocus />
          <TextField label="Marked" autoFocus />
        </ControlledDialog>,
      );
      const opener = await openControlled();

      expect(document.activeElement).toBe(
        screen.getByRole("textbox", { name: "Marked" }),
      );

      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
      });
      await settle();

      expect(document.activeElement).toBe(opener);
    });

    test("focuses the first tabbable element when the native input is disabled", async () => {
      render(
        <ControlledDialog>
          <input aria-label="Native" autoFocus disabled />
        </ControlledDialog>,
      );
      const opener = await openControlled();

      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: "Cancel" }),
      );

      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
      });
      await settle();

      expect(document.activeElement).toBe(opener);
    });

    test("keeps an explicit initialFocus target instead of the native input", async () => {
      function Fixture() {
        const targetRef = React.useRef<HTMLButtonElement>(null);
        return (
          <ControlledDialogWith initialFocus={() => targetRef.current}>
            <input aria-label="Native" autoFocus />
            <button type="button" ref={targetRef}>
              Target
            </button>
          </ControlledDialogWith>
        );
      }
      render(<Fixture />);
      const opener = await openControlled();

      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: "Target" }),
      );

      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
      });
      await settle();

      expect(document.activeElement).toBe(opener);
    });

    test("keeps an explicit finalFocus target after dismissal", async () => {
      function Fixture() {
        const finalRef = React.useRef<HTMLButtonElement>(null);
        return (
          <>
            <button type="button" ref={finalRef}>
              Final
            </button>
            <ControlledDialogWith finalFocus={() => finalRef.current}>
              <input aria-label="Native" autoFocus />
            </ControlledDialogWith>
          </>
        );
      }
      render(<Fixture />);
      await openControlled();

      expect(document.activeElement).toBe(
        screen.getByRole("textbox", { name: "Native" }),
      );

      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
      });
      await settle();

      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: "Final" }),
      );
    });
  });
});

describe("panel autofocus boundaries", () => {
  const fields = [TextField, Textarea, NumberInput, PasswordInput];
  const panels = [
    {
      Root: Dialog,
      Content: DialogContent,
      Title: DialogTitle,
      Close: DialogClose,
      Trigger: DialogTrigger,
      role: "dialog",
    },
    {
      Root: AlertDialog,
      Content: AlertDialogContent,
      Title: AlertDialogTitle,
      Close: AlertDialogClose,
      Trigger: AlertDialogTrigger,
      role: "alertdialog",
    },
    {
      Root: Drawer,
      Content: DrawerContent,
      Title: DrawerTitle,
      Close: DrawerClose,
      Trigger: DrawerTrigger,
      role: "dialog",
    },
  ] as const;

  function PanelFixture({
    panel: { Root, Content, Title, Close, Trigger },
    children,
    useTrigger = false,
    explicitFocus = false,
  }: {
    panel: (typeof panels)[number];
    children: React.ReactNode;
    useTrigger?: boolean;
    explicitFocus?: boolean;
  }) {
    const [open, setOpen] = React.useState(false);
    const cancelRef = React.useRef<HTMLButtonElement>(null);
    const returnRef = React.useRef<HTMLButtonElement>(null);
    return (
      <>
        {useTrigger ? null : (
          <button type="button" onClick={() => setOpen(true)}>
            Open
          </button>
        )}
        <button type="button" ref={returnRef}>
          Return here
        </button>
        <Root {...(useTrigger ? {} : { open, onOpenChange: setOpen })}>
          {useTrigger ? <Trigger>Open</Trigger> : null}
          <Content
            initialFocus={explicitFocus ? () => cancelRef.current : undefined}
            finalFocus={explicitFocus ? () => returnRef.current : undefined}
          >
            <Title>Rename</Title>
            <Close ref={cancelRef}>Cancel</Close>
            {children}
          </Content>
        </Root>
      </>
    );
  }

  async function openPanel() {
    const opener = screen.getByRole("button", { name: "Open" });
    await act(async () => {
      opener.focus();
      fireEvent.click(opener);
    });
    return opener;
  }

  async function closePanel(dismissal: "Escape" | "Cancel") {
    await act(async () => {
      if (dismissal === "Escape") {
        fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
      } else {
        fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      }
    });
  }

  for (const Field of fields) {
    for (const autoFocus of [true, undefined]) {
      test(`mounts ${Field.name} beside a closed Dialog with autoFocus=${autoFocus}`, () => {
        render(
          <Dialog>
            <form>
              <Field label="Outside" autoFocus={autoFocus} />
            </form>
            <DialogTrigger>Open</DialogTrigger>
            <DialogContent>
              <DialogTitle>Rename</DialogTitle>
            </DialogContent>
          </Dialog>,
        );

        const field = screen.getByLabelText("Outside");
        expect(document.activeElement === field).toBe(autoFocus === true);
        expect(screen.queryByRole("dialog")).toBeNull();
      });
    }
  }

  for (const panel of panels) {
    describe(panel.Root.name, () => {
      for (const Field of fields) {
        for (const dismissal of ["Escape", "Cancel"] as const) {
          test(`focuses ${Field.name} and restores the controlled opener after ${dismissal}`, async () => {
            render(
              <PanelFixture panel={panel}>
                <Field label="Inside" autoFocus />
              </PanelFixture>,
            );
            const opener = await openPanel();
            await waitFor(() => {
              expect(document.activeElement).toBe(
                screen.getByLabelText("Inside"),
              );
            });

            await closePanel(dismissal);

            await waitFor(() => {
              expect(screen.queryByRole(panel.role)).toBeNull();
              expect(document.activeElement).toBe(opener);
            });
          });
        }

        for (const autoFocus of [true, undefined]) {
          test(`skips a disabled ${Field.name} marker when the next field has autoFocus=${autoFocus}`, async () => {
            render(
              <PanelFixture panel={panel} useTrigger>
                <Field label="Unavailable" disabled autoFocus />
                <Field label="Critical" autoFocus={autoFocus} />
              </PanelFixture>,
            );
            const opener = await openPanel();
            expect(
              screen
                .getByLabelText("Unavailable")
                .hasAttribute("data-autofocus"),
            ).toBe(false);
            const target = autoFocus
              ? screen.getByLabelText("Critical")
              : screen.getByRole("button", { name: "Cancel" });
            await waitFor(() => expect(document.activeElement).toBe(target));

            await closePanel(autoFocus ? "Escape" : "Cancel");
            await waitFor(() => expect(document.activeElement).toBe(opener));
          });
        }
      }

      test("restores focus to the SDK trigger", async () => {
        render(
          <PanelFixture panel={panel} useTrigger>
            <TextField label="Inside" autoFocus />
          </PanelFixture>,
        );
        const opener = await openPanel();
        await waitFor(() => {
          expect(document.activeElement).toBe(screen.getByLabelText("Inside"));
        });

        await closePanel("Escape");
        await waitFor(() => expect(document.activeElement).toBe(opener));
      });

      test("honors explicit initial and final focus", async () => {
        render(
          <PanelFixture panel={panel} explicitFocus>
            <TextField label="Inside" autoFocus />
          </PanelFixture>,
        );
        const returnTarget = screen.getByRole("button", {
          name: "Return here",
        });
        await openPanel();
        await waitFor(() => {
          expect(document.activeElement).toBe(
            screen.getByRole("button", { name: "Cancel" }),
          );
        });

        await closePanel("Escape");
        await waitFor(() => expect(document.activeElement).toBe(returnTarget));
      });
    });
  }

  test("focuses Cancel when the AlertDialog field is unmarked", async () => {
    render(
      <PanelFixture panel={panels[1]}>
        <TextField label="Inside" />
      </PanelFixture>,
    );
    await openPanel();
    await waitFor(() => {
      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: "Cancel" }),
      );
    });
  });

  describe("AlertDialog and Drawer marked-field focus", () => {
    for (const panel of [panels[1], panels[2]]) {
      describe(panel.Root.name, () => {
        test("focuses the first eligible marked field after an inert marked field", async () => {
          render(
            <PanelFixture panel={panel}>
              <div inert>
                <TextField label="Inert" autoFocus />
              </div>
              <TextField label="Critical" autoFocus />
            </PanelFixture>,
          );
          const opener = await openPanel();
          expect(
            screen
              .getByLabelText("Inert", { selector: "input" })
              .closest("[inert]"),
          ).not.toBeNull();
          await waitFor(() => {
            expect(document.activeElement).toBe(
              screen.getByLabelText("Critical"),
            );
          });

          await closePanel("Escape");
          await waitFor(() => expect(document.activeElement).toBe(opener));
        });

        test("keeps the first tabbable fallback when no marker is eligible", async () => {
          render(
            <PanelFixture panel={panel}>
              <div inert>
                <TextField label="Inert" autoFocus />
              </div>
              <TextField label="Unmarked" />
            </PanelFixture>,
          );
          await openPanel();
          await waitFor(() => {
            expect(document.activeElement).toBe(
              screen.getByRole("button", { name: "Cancel" }),
            );
          });
        });

        test("keeps the caller ref on the content", async () => {
          const ref = React.createRef<HTMLDivElement>();
          render(
            <panel.Root>
              <panel.Trigger>Open</panel.Trigger>
              <panel.Content ref={ref}>
                <panel.Title>Rename</panel.Title>
                <panel.Close>Cancel</panel.Close>
              </panel.Content>
            </panel.Root>,
          );
          await openPanel();
          expect(ref.current).toBe(screen.getByRole(panel.role));
        });
      });
    }

    test("focuses the first answer button, not an earlier button, when no marker is eligible", async () => {
      render(
        <AlertDialog>
          <AlertDialogTrigger>Open</AlertDialogTrigger>
          <AlertDialogContent>
            <AlertDialogTitle>Delete?</AlertDialogTitle>
            <button type="button">Details</button>
            <div inert>
              <TextField label="Inert" autoFocus />
            </div>
            <AlertDialogActions>
              <AlertDialogClose>Cancel</AlertDialogClose>
              <AlertDialogClose value="confirm">Delete</AlertDialogClose>
            </AlertDialogActions>
          </AlertDialogContent>
        </AlertDialog>,
      );
      await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(
          screen.getByRole("button", { name: "Cancel" }),
        );
      });
    });

    test("focuses the first tabbable descendant of a Drawer without a close button first", async () => {
      render(
        <Drawer>
          <DrawerTrigger>Open</DrawerTrigger>
          <DrawerContent>
            <DrawerTitle>Filters</DrawerTitle>
            <button type="button">Details</button>
            <DrawerClose>Cancel</DrawerClose>
          </DrawerContent>
        </Drawer>,
      );
      await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(
          screen.getByRole("button", { name: "Details" }),
        );
      });
    });
  });

  describe("Popover marked-field focus", () => {
    function PopoverFixture({
      children,
      explicitFocus = false,
      initialFocus,
    }: {
      children?: React.ReactNode;
      explicitFocus?: boolean;
      initialFocus?: React.ComponentProps<
        typeof PopoverContent
      >["initialFocus"];
    }) {
      const doneRef = React.useRef<HTMLButtonElement>(null);
      return (
        <Popover>
          <PopoverTrigger>Open</PopoverTrigger>
          <PopoverContent
            initialFocus={
              initialFocus ??
              (explicitFocus ? () => doneRef.current : undefined)
            }
          >
            <PopoverTitle>Rename</PopoverTitle>
            <PopoverClose ref={doneRef}>Cancel</PopoverClose>
            {children}
          </PopoverContent>
        </Popover>
      );
    }

    test("focuses the marked field after a close button and returns focus to the trigger", async () => {
      render(
        <PopoverFixture>
          <TextField label="Critical" autoFocus />
        </PopoverFixture>,
      );
      const opener = await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(screen.getByLabelText("Critical"));
      });

      await closePanel("Escape");
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).toBeNull();
        expect(document.activeElement).toBe(opener);
      });
    });

    test("skips an inert marked field", async () => {
      render(
        <PopoverFixture>
          <div inert>
            <TextField label="Inert" autoFocus />
          </div>
          <TextField label="Critical" autoFocus />
        </PopoverFixture>,
      );
      await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(screen.getByLabelText("Critical"));
      });
    });

    test("keeps the first tabbable fallback for an unmarked field", async () => {
      render(
        <PopoverFixture>
          <TextField label="Unmarked" />
        </PopoverFixture>,
      );
      await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(
          screen.getByRole("button", { name: "Cancel" }),
        );
      });
    });

    test('leaves focus on the trigger with initialFocus="none" and an autoFocus TextField', async () => {
      render(
        <PopoverFixture initialFocus="none">
          <TextField label="Critical" autoFocus />
        </PopoverFixture>,
      );
      const opener = await openPanel();
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 50));
      });
      expect(screen.getByRole("dialog")).not.toBeNull();
      expect(document.activeElement).toBe(opener);
    });

    test('leaves focus on the trigger with initialFocus="none" and a native autoFocus input', async () => {
      render(
        <PopoverFixture initialFocus="none">
          <input aria-label="Native" autoFocus />
        </PopoverFixture>,
      );
      const opener = await openPanel();
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 50));
      });
      expect(screen.getByRole("dialog")).not.toBeNull();
      expect(document.activeElement).toBe(opener);
    });

    test('leaves focus on the trigger with initialFocus="none" and no autoFocus field', async () => {
      render(
        <PopoverFixture initialFocus="none">
          <TextField label="Plain" />
        </PopoverFixture>,
      );
      const opener = await openPanel();
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 50));
      });
      expect(screen.getByRole("dialog")).not.toBeNull();
      expect(document.activeElement).toBe(opener);
    });

    test('leaves focus on the trigger with initialFocus="none" and render-function children', async () => {
      render(
        <Popover>
          <PopoverTrigger>Open</PopoverTrigger>
          <PopoverContent initialFocus="none">
            {() => <TextField label="Critical" autoFocus />}
          </PopoverContent>
        </Popover>,
      );
      const opener = await openPanel();
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 50));
      });
      expect(screen.getByLabelText("Critical")).not.toBeNull();
      expect(document.activeElement).toBe(opener);
    });

    for (const [childKind, renderChildren] of [
      ["element", false],
      ["render-function", true],
    ] as const) {
      test(`leaves focus on the trigger in a same-origin iframe with initialFocus="none" and ${childKind} children`, async () => {
        const frame = document.createElement("iframe");
        document.body.append(frame);
        const frameDocument = frame.contentDocument as Document;
        const field = <input aria-label="Native" autoFocus />;
        function FramePopover() {
          const [open, setOpen] = React.useState(false);
          return createPortal(
            <Popover open={open} onOpenChange={setOpen}>
              <PopoverTrigger>Open</PopoverTrigger>
              <PopoverContent
                initialFocus="none"
                container={frameDocument.body}
              >
                {renderChildren ? () => field : field}
              </PopoverContent>
            </Popover>,
            frameDocument.body,
          );
        }
        const view = render(<FramePopover />);
        try {
          const trigger = frameDocument.querySelector("button") as HTMLElement;
          // A browser reports the iframe as the active element of the outer
          // document when focus is inside it. Happy DOM does that only for an
          // explicit focus() on the iframe.
          frame.focus();
          trigger.focus();
          expect(document.activeElement).toBe(frame);
          expect(frameDocument.activeElement).toBe(trigger);

          await act(async () => {
            fireEvent.click(trigger);
            await new Promise((resolve) => setTimeout(resolve, 50));
          });

          expect(frameDocument.querySelector("[role=dialog]")).not.toBeNull();
          expect(frameDocument.querySelector("input")).not.toBeNull();
          expect(frameDocument.activeElement).toBe(trigger);
        } finally {
          view.unmount();
          frame.remove();
        }
      });
    }

    test('focuses an autoFocus TextField with initialFocus="auto"', async () => {
      render(
        <PopoverFixture initialFocus="auto">
          <TextField label="Critical" autoFocus />
        </PopoverFixture>,
      );
      await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(screen.getByLabelText("Critical"));
      });
    });

    test("focuses the caller target element instead of an autoFocus TextField", async () => {
      render(
        <PopoverFixture explicitFocus>
          <TextField label="Critical" autoFocus />
        </PopoverFixture>,
      );
      await openPanel();
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 50));
      });
      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: "Cancel" }),
      );
    });

    function ControlledPopoverFixture({
      autoFocus,
      explicitFocus = false,
      initialFocus,
      renderChildren = false,
    }: {
      autoFocus?: boolean;
      explicitFocus?: boolean;
      initialFocus?: React.ComponentProps<
        typeof PopoverContent
      >["initialFocus"];
      renderChildren?: boolean;
    }) {
      const [open, setOpen] = React.useState(false);
      const [opener, setOpener] = React.useState<HTMLButtonElement | null>(
        null,
      );
      const returnRef = React.useRef<HTMLButtonElement>(null);
      const field = <TextField label="Critical" autoFocus={autoFocus} />;
      return (
        <>
          <button type="button" ref={setOpener} onClick={() => setOpen(true)}>
            Open
          </button>
          <button type="button" ref={returnRef}>
            Return here
          </button>
          <Popover open={open} onOpenChange={setOpen}>
            <PopoverContent
              anchor={opener}
              initialFocus={initialFocus}
              finalFocus={explicitFocus ? () => returnRef.current : undefined}
            >
              {renderChildren ? (
                () => field
              ) : (
                <>
                  <PopoverTitle>Rename</PopoverTitle>
                  {field}
                </>
              )}
            </PopoverContent>
          </Popover>
        </>
      );
    }

    test("focuses the marked field and restores a controlled ordinary opener after Escape", async () => {
      render(<ControlledPopoverFixture autoFocus />);
      const opener = await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(screen.getByLabelText("Critical"));
      });

      await closePanel("Escape");
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).toBeNull();
        expect(document.activeElement).toBe(opener);
      });
    });

    test("restores a controlled ordinary opener with render-function children", async () => {
      render(<ControlledPopoverFixture autoFocus renderChildren />);
      const opener = await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(screen.getByLabelText("Critical"));
      });

      await closePanel("Escape");
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).toBeNull();
        expect(document.activeElement).toBe(opener);
      });
    });

    test("restores a controlled ordinary opener when the field has no autoFocus", async () => {
      render(<ControlledPopoverFixture />);
      const opener = await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(screen.getByLabelText("Critical"));
      });

      await closePanel("Escape");
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).toBeNull();
        expect(document.activeElement).toBe(opener);
      });
    });

    test("honors explicit final focus for a controlled ordinary opener", async () => {
      render(<ControlledPopoverFixture autoFocus explicitFocus />);
      await openPanel();
      await waitFor(() => {
        expect(document.activeElement).toBe(screen.getByLabelText("Critical"));
      });

      await closePanel("Escape");
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).toBeNull();
        expect(document.activeElement).toBe(
          screen.getByRole("button", { name: "Return here" }),
        );
      });
    });

    test('leaves focus on a controlled ordinary opener with initialFocus="none"', async () => {
      render(<ControlledPopoverFixture autoFocus initialFocus="none" />);
      const opener = await openPanel();
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 50));
      });
      expect(screen.getByRole("dialog")).not.toBeNull();
      expect(document.activeElement).toBe(opener);
    });

    test("keeps the caller ref on the content", async () => {
      const ref = React.createRef<HTMLDivElement>();
      render(
        <Popover>
          <PopoverTrigger>Open</PopoverTrigger>
          <PopoverContent ref={ref}>
            <PopoverTitle>Rename</PopoverTitle>
          </PopoverContent>
        </Popover>,
      );
      await openPanel();
      expect(ref.current).toBe(screen.getByRole("dialog"));
    });
  });

  describe("implicitly focusable editing host", () => {
    const popoverPanel = {
      Root: Popover,
      Content: PopoverContent,
      Title: PopoverTitle,
      Close: PopoverClose,
      Trigger: PopoverTrigger,
      role: "dialog",
    } as const;
    const editorPanels = [...panels, popoverPanel] as const;

    // Chromium reports a DOM tabIndex of -1 for an editing host without a
    // tabindex attribute, although the host accepts focus and Tab reaches it.
    // Happy DOM does not model that, so the ref mirrors it.
    function chromiumTabIndex(element: HTMLElement | null) {
      if (element && !element.hasAttribute("tabindex")) {
        Object.defineProperty(element, "tabIndex", {
          configurable: true,
          get: () => -1,
        });
      }
    }

    function EditorFixture({
      panel: { Root, Content, Title, Close, Trigger },
      children,
    }: {
      panel: (typeof editorPanels)[number];
      children: React.ReactNode;
    }) {
      return (
        <Root>
          <Trigger>Open</Trigger>
          <Content>
            <Title>Edit</Title>
            <Close>Cancel</Close>
            {children}
          </Content>
        </Root>
      );
    }

    for (const panel of editorPanels) {
      describe(panel.Root.name, () => {
        test("focuses a marked top-level editing host without a tabindex attribute after the close button", async () => {
          render(
            <EditorFixture panel={panel}>
              <div
                ref={chromiumTabIndex}
                contentEditable
                suppressContentEditableWarning
                role="textbox"
                aria-label="Editor"
                data-autofocus=""
              >
                Text
              </div>
            </EditorFixture>,
          );
          await openPanel();
          await waitFor(() => {
            expect(document.activeElement).toBe(
              screen.getByRole("textbox", { name: "Editor" }),
            );
          });
        });

        test("keeps the close button for an editing host with an explicit negative tabindex", async () => {
          render(
            <EditorFixture panel={panel}>
              <div
                ref={chromiumTabIndex}
                contentEditable
                suppressContentEditableWarning
                tabIndex={-1}
                role="textbox"
                aria-label="Editor"
                data-autofocus=""
              >
                Text
              </div>
            </EditorFixture>,
          );
          await openPanel();
          await waitFor(() => {
            expect(document.activeElement).toBe(
              screen.getByRole("button", { name: "Cancel" }),
            );
          });
        });
      });
    }
  });

  describe("Dialog autofocus across opens", () => {
    function EditDialog({
      Field,
      autoFocus,
      useTrigger,
      keepMounted,
    }: {
      Field: (typeof fields)[number];
      autoFocus?: boolean;
      useTrigger?: boolean;
      keepMounted?: boolean;
    }) {
      const [open, setOpen] = React.useState(false);
      const [editing, setEditing] = React.useState(false);
      return (
        <>
          {useTrigger ? null : (
            <button type="button" onClick={() => setOpen(true)}>
              Open
            </button>
          )}
          <Dialog
            open={useTrigger ? undefined : open}
            onOpenChange={(nextOpen) => {
              setOpen(nextOpen);
              if (!nextOpen) setEditing(false);
            }}
          >
            {useTrigger ? <DialogTrigger>Open</DialogTrigger> : null}
            <DialogContent keepMounted={keepMounted}>
              <DialogTitle>Rename</DialogTitle>
              <button type="button" onClick={() => setEditing(true)}>
                Edit
              </button>
              {editing && <Field label="Critical" autoFocus={autoFocus} />}
              <DialogClose>Cancel</DialogClose>
            </DialogContent>
          </Dialog>
        </>
      );
    }

    async function revealField() {
      const edit = screen.getByRole("button", { name: "Edit" });
      await waitFor(() => expect(document.activeElement).toBe(edit));
      await act(async () => {
        fireEvent.click(edit);
      });
      return edit;
    }

    for (const Field of fields) {
      for (const dismissal of ["Escape", "Cancel"] as const) {
        test(`focuses a late ${Field.name} and returns focus after ${dismissal}`, async () => {
          render(<EditDialog Field={Field} autoFocus />);
          const opener = await openPanel();
          await revealField();
          expect(document.activeElement).toBe(
            screen.getByLabelText("Critical"),
          );

          await closePanel(dismissal);
          await waitFor(() => expect(document.activeElement).toBe(opener));
        });
      }

      test(`keeps focus on Edit when a late ${Field.name} has no autoFocus`, async () => {
        render(<EditDialog Field={Field} />);
        await openPanel();
        const edit = await revealField();
        expect(screen.getByLabelText("Critical")).toBeTruthy();
        expect(document.activeElement).toBe(edit);
      });

      test(`focuses a late ${Field.name} on successive trigger opens`, async () => {
        render(<EditDialog Field={Field} autoFocus useTrigger keepMounted />);
        for (const dismissal of ["Escape", "Cancel"] as const) {
          const opener = await openPanel();
          await revealField();
          expect(document.activeElement).toBe(
            screen.getByLabelText("Critical"),
          );

          await closePanel(dismissal);
          await waitFor(() => expect(document.activeElement).toBe(opener));
        }
      });
    }
  });

  test("defers autofocus for fields created by a custom content render", async () => {
    function CustomDialog() {
      const [open, setOpen] = React.useState(false);
      return (
        <>
          <button type="button" onClick={() => setOpen(true)}>
            Open
          </button>
          <Dialog open={open} onOpenChange={setOpen}>
            <DialogContent
              render={({ children, ...props }) => (
                <section {...props}>
                  {children}
                  <TextField label="Inside" autoFocus />
                </section>
              )}
            >
              <DialogTitle>Rename</DialogTitle>
              <DialogClose>Cancel</DialogClose>
            </DialogContent>
          </Dialog>
        </>
      );
    }

    render(<CustomDialog />);
    const opener = await openPanel();
    const dialog = await screen.findByRole("dialog", { name: "Rename" });
    expect(dialog.tagName).toBe("SECTION");
    await waitFor(() => {
      expect(document.activeElement).toBe(screen.getByLabelText("Inside"));
    });

    await closePanel("Escape");
    await waitFor(() => expect(document.activeElement).toBe(opener));
  });
});

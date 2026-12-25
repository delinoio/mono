// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import * as React from "react";
import { createPortal } from "react-dom";
import { renderToStaticMarkup, renderToString } from "react-dom/server";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  findUiSdkStylesheetImports,
  importsUiSdkStylesheet,
} from "./__tests__/stylesheet-imports.ts";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "./alert-dialog.tsx";
import { Avatar, AvatarSize } from "./avatar.tsx";
import { Button, ButtonSize, ButtonVariant } from "./button.tsx";
import { Checkbox, CheckboxGroup } from "./checkbox.tsx";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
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
import { Progress } from "./progress.tsx";
import { RadioGroup, RadioGroupItem } from "./radio-group.tsx";
import { Select, SelectOption } from "./select.tsx";
import { Separator } from "./separator.tsx";
import { Switch } from "./switch.tsx";
import { Tabs, TabsList, TabsPanel, TabsTab } from "./tabs.tsx";
import { TextField } from "./text-field.tsx";
import { Textarea } from "./textarea.tsx";
import { createToaster, ToastRegion } from "./toast.tsx";
import { effectiveValue } from "./declaration-source.ts";
import {
  block,
  css,
  findAtRuleBlock,
  findRuleBlock,
} from "./stylesheet-source.ts";
import { Tooltip, TooltipContent, TooltipTrigger } from "./tooltip.tsx";

afterEach(() => {
  cleanup();
});

// Values of the `description` prop that mean "no description", like the
// values of the `error` prop that mean "no error".
const EMPTY_DESCRIPTIONS: [string, React.ReactNode][] = [
  ["undefined", undefined],
  ["null", null],
  ["false", false],
  ["empty string", ""],
];

/**
 * Asserts that an empty description leaves one empty, hidden description
 * element and no `aria-describedby` id without a matching element.
 */
function expectHiddenEmptyDescription(
  container: HTMLElement,
  selector: string,
) {
  const nodes = container.querySelectorAll(selector);
  expect(nodes.length).toBe(1);
  expect(nodes[0]?.hasAttribute("hidden")).toBe(true);
  expect(nodes[0]?.textContent).toBe("");
  for (const element of container.querySelectorAll("[aria-describedby]")) {
    for (const id of element.getAttribute("aria-describedby")?.split(" ") ??
      []) {
      expect(container.querySelector(`[id="${id}"]`)).not.toBeNull();
    }
  }
}

/**
 * Asserts that `control` is described by `description`. Unlike comparing
 * `aria-describedby` with `description.id` directly, this fails when the
 * description is missing, has an empty id, or the control has no
 * `aria-describedby` (where both sides would otherwise normalise to "").
 */
function expectDescribedBy(
  control: Element,
  description: Element | null | undefined,
) {
  expect(description).toBeTruthy();
  expect(description?.id).not.toBe("");
  expect(control.getAttribute("aria-describedby")?.split(" ")).toContain(
    description?.id,
  );
}

describe("Button", () => {
  test("renders a native button with the variant and size", () => {
    render(
      <Button variant={ButtonVariant.Danger} size={ButtonSize.Large}>
        Delete
      </Button>,
    );

    const button = screen.getByRole("button", { name: "Delete" });
    expect(button.tagName).toBe("BUTTON");
    expect(button.getAttribute("type")).toBe("button");
    expect(button.getAttribute("data-variant")).toBe("danger");
    expect(button.getAttribute("data-size")).toBe("large");
    expect(button.className).toBe("dui-button");
  });

  test("defaults to the primary variant and medium size", () => {
    render(<Button>Save</Button>);

    const button = screen.getByRole("button", { name: "Save" });
    expect(button.getAttribute("data-variant")).toBe("primary");
    expect(button.getAttribute("data-size")).toBe("medium");
    expect(button.hasAttribute("data-full-width")).toBe(false);
  });

  test("appends a caller class name to the package class", () => {
    render(
      <Button className="extra" fullWidth>
        Save
      </Button>,
    );

    const button = screen.getByRole("button", { name: "Save" });
    expect(button.className).toBe("dui-button extra");
    expect(button.hasAttribute("data-full-width")).toBe(true);
  });

  test("announces explicit pending text and accepts another press after settlement", async () => {
    let finish: () => void = () => {};
    let presses = 0;
    render(
      <Button
        pendingAnnouncement="Saving preferences"
        onClick={() => {
          presses += 1;
          return new Promise<void>((resolve) => {
            finish = resolve;
          });
        }}
      >
        Save
      </Button>,
    );

    const button = screen.getByRole("button", { name: "Save" });
    fireEvent.click(button);
    fireEvent.click(button);
    expect(presses).toBe(1);
    expect(button.hasAttribute("data-pending")).toBe(true);
    expect(button.getAttribute("aria-busy")).toBe("true");
    expect(screen.queryByText("Saving preferences")).toBeNull();
    await waitFor(
      () => {
        const status = screen.getByRole("status");
        expect(status.getAttribute("aria-live")).toBe("polite");
        expect(status.textContent).toBe("Saving preferences");
      },
      { timeout: 3000 },
    );

    await act(async () => {
      finish();
    });
    expect(button.hasAttribute("data-pending")).toBe(false);
    expect(button.hasAttribute("aria-busy")).toBe(false);

    fireEvent.click(button);
    expect(presses).toBe(2);
    await act(async () => {
      finish();
    });
  });

  test("does not announce a synchronous click", async () => {
    rs.useFakeTimers();
    try {
      const onClick = rs.fn();
      render(
        <Button pendingAnnouncement="Opening preferences" onClick={onClick}>
          Open
        </Button>,
      );

      const button = screen.getByRole("button", { name: "Open" });
      fireEvent.click(button);
      expect(onClick).toHaveBeenCalledTimes(1);
      expect(button.hasAttribute("aria-busy")).toBe(false);
      await act(async () => {
        await rs.advanceTimersByTimeAsync(2000);
      });
      expect(screen.queryByText("Opening preferences")).toBeNull();
    } finally {
      rs.useRealTimers();
    }
  });

  // The check is textual because happy-dom does not compute the cascade or
  // apply `:hover`.
  test("skips the hover background while disabled or pending", () => {
    const hoverBackgrounds = {
      primary: "--dui-color-accent-hover",
      secondary: "--dui-color-neutral-hover",
      danger: "--dui-color-danger-hover",
    };
    for (const [variant, token] of Object.entries(hoverBackgrounds)) {
      expect(
        block(
          `.dui-button[data-variant="${variant}"]:hover:not([data-disabled]):not([data-pending])`,
        ),
      ).toBe(`background: var(${token});`);
    }
    // The dimmed look of disabled and pending buttons is untouched.
    expect(block(".dui-button:is([data-disabled], [data-pending])")).toContain(
      "opacity: 0.5",
    );
  });
});

describe("TextField", () => {
  test("connects the label and description to the input", () => {
    render(<TextField label="Email" description="We never share it." />);

    const input = screen.getByRole("textbox", { name: "Email" });
    expectDescribedBy(input, screen.getByText("We never share it."));
  });

  for (const [name, empty] of EMPTY_DESCRIPTIONS) {
    test(`renders a hidden empty description node for a ${name} description`, async () => {
      const { container } = render(
        <TextField label="Email" description={empty} />,
      );
      await act(async () => {});

      expect(screen.getByRole("textbox", { name: "Email" })).toBeTruthy();
      expectHiddenEmptyDescription(container, ".dui-text-field-description");
    });
  }

  test("renders and references a numeric zero description", async () => {
    const { container } = render(<TextField label="Count" description={0} />);
    await act(async () => {});

    const input = screen.getByRole("textbox", { name: "Count" });
    const nodes = container.querySelectorAll(".dui-text-field-description");
    expect(nodes.length).toBe(1);
    expect(nodes[0]?.textContent).toBe("0");
    expectDescribedBy(input, nodes[0]);
  });

  test("marks the field invalid and shows the error message", () => {
    render(<TextField label="Email" error="Enter a valid email." />);

    const input = screen.getByRole("textbox", { name: "Email" });
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByText("Enter a valid email.")).toBeTruthy();
  });

  test("treats an empty error message as no error", () => {
    render(<TextField label="Email" error="" />);

    const input = screen.getByRole("textbox", { name: "Email" });
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(
      input.closest("[data-slot='field']")?.hasAttribute("data-invalid"),
    ).toBe(false);
  });

  test("reports typed values", () => {
    const values: string[] = [];
    render(
      <TextField label="Name" onValueChange={(value) => values.push(value)} />,
    );

    fireEvent.input(screen.getByRole("textbox", { name: "Name" }), {
      target: { value: "Ada" },
    });
    expect(values.at(-1)).toBe("Ada");
  });
});

describe("Switch", () => {
  test("toggles when pressed and names itself with the label", () => {
    const changes: boolean[] = [];
    render(
      <Switch
        label="Email notifications"
        onCheckedChange={(checked) => changes.push(checked)}
      />,
    );

    const control = screen.getByRole("switch", { name: "Email notifications" });
    expect(control.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(control);
    expect(control.getAttribute("aria-checked")).toBe("true");
    expect(changes).toEqual([true]);
  });

  for (const [name, empty] of EMPTY_DESCRIPTIONS) {
    test(`renders a hidden empty description node for a ${name} description`, async () => {
      const { container } = render(
        <Switch label="Alerts" description={empty} />,
      );
      await act(async () => {});

      expect(screen.getByRole("switch", { name: "Alerts" })).toBeTruthy();
      expectHiddenEmptyDescription(container, ".dui-switch-description");
    });
  }

  test("describes the switch with a present description", async () => {
    const { container } = render(
      <Switch label="Alerts" description="We never share it." />,
    );
    await act(async () => {});

    const control = screen.getByRole("switch", { name: "Alerts" });
    const nodes = container.querySelectorAll(".dui-switch-description");
    expect(nodes.length).toBe(1);
    expect(nodes[0]?.textContent).toBe("We never share it.");
    expectDescribedBy(control, nodes[0]);
  });

  // happy-dom can neither lay out nor match `:dir()` or the UI SDK cascade
  // layer, so this only checks the stylesheet source text. It proves that the
  // checked-thumb rules declare the `translate` travel and reset the SDK's
  // `margin-inline-start: auto`. It does not prove the rendered thumb
  // position; that needs a real-browser layout check.
  // The UI SDK stylesheet makes every Field a column. happy-dom computes no
  // cascade, so this checks that the package rule resets the direction to row.
  test("keeps the label block and switch on one row", () => {
    expect(block(".dui-switch-field")).toContain("flex-direction: row");
  });

  test("moves the checked thumb once, and reverses it in right-to-left text", () => {
    expect(block(".dui-switch-thumb[data-checked]")).toContain(
      "margin-inline-start: 0",
    );
    expect(block(".dui-switch-thumb[data-checked]")).toContain(
      "translate: 18px 0",
    );
    expect(block(".dui-switch-thumb[data-checked]:dir(rtl)")).toContain(
      "translate: -18px 0",
    );
  });
});

describe("Dialog", () => {
  function Example() {
    return (
      <Dialog>
        <DialogTrigger>Delete account</DialogTrigger>
        <DialogContent>
          <DialogTitle>Delete your account?</DialogTitle>
          <DialogDescription>This cannot be undone.</DialogDescription>
          <DialogActions>
            <DialogClose>Cancel</DialogClose>
          </DialogActions>
        </DialogContent>
      </Dialog>
    );
  }

  test("opens from its trigger and is named by its title", async () => {
    render(<Example />);
    expect(screen.queryByRole("dialog")).toBeNull();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete account" }));
    });

    const dialog = screen.getByRole("dialog", { name: "Delete your account?" });
    expect(dialog.className).toBe("dui-dialog-content");
  });

  test("closes with the Escape key", async () => {
    render(<Example />);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete account" }));
    });
    const dialog = screen.getByRole("dialog");

    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    expect(dialog.hasAttribute("data-closed")).toBe(true);
  });

  test("closes with the Escape key even when dismissible is spread in", async () => {
    // `dismissible` is omitted from the types; a JS caller or an untyped spread
    // must still not be able to disable Escape at runtime.
    const untyped = { dismissible: false } as object;
    render(
      <Dialog {...untyped}>
        <DialogTrigger>Delete account</DialogTrigger>
        <DialogContent>
          <DialogTitle>Delete your account?</DialogTitle>
          <DialogClose>Cancel</DialogClose>
        </DialogContent>
      </Dialog>,
    );
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete account" }));
    });
    const dialog = screen.getByRole("dialog");

    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    expect(dialog.hasAttribute("data-closed")).toBe(true);
  });

  test.each([
    { modal: false },
    { modal: "trap-focus" },
    { presentation: "sheet" },
  ])(
    "stays a centered modal dialog when %o is spread in",
    async (untypedProps) => {
      // `modal` and `presentation` are omitted from the types; an untyped
      // spread must still get the modal dialog with its backdrop.
      const untyped = untypedProps as object;
      render(
        <Dialog {...untyped}>
          <DialogTrigger>Delete account</DialogTrigger>
          <DialogContent>
            <DialogTitle>Delete your account?</DialogTitle>
            <DialogClose>Cancel</DialogClose>
          </DialogContent>
        </Dialog>,
      );
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Delete account" }));
      });
      const dialog = screen.getByRole("dialog");

      expect(dialog.getAttribute("aria-modal")).toBe("true");
      expect(dialog.getAttribute("data-presentation")).not.toBe("sheet");
      expect(document.querySelector(".dui-dialog-backdrop")).not.toBeNull();
    },
  );

  test("does not type-check modal or presentation props", () => {
    // Enforced by `tsc` (typecheck), not at runtime: the function is never
    // called, and each directive fails the build if the prop becomes valid.
    function NeverRendered() {
      return (
        <>
          {/* @ts-expect-error modal is omitted from DialogProps */}
          <Dialog modal={false} />
          {/* @ts-expect-error presentation is omitted from DialogProps */}
          <Dialog presentation="sheet" />
        </>
      );
    }
    expect(typeof NeverRendered).toBe("function");
  });

  test("closes from a close button", async () => {
    render(<Example />);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete account" }));
    });
    const dialog = screen.getByRole("dialog");

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    });
    expect(dialog.hasAttribute("data-closed")).toBe(true);
  });

  test("centers the panel by resetting the popover inset and margin", () => {
    // The content renders as a top-layer popover whose browser and UI SDK
    // styles leave `right: 0`, `bottom: 0` and `margin: auto`; without the
    // reset the panel is displaced from the viewport center.
    const panel = block(".dui-dialog-content");
    expect(panel).toContain("right: auto");
    expect(panel).toContain("bottom: auto");
    expect(panel).toContain("margin: 0");
    expect(panel).toContain("top: 50%");
    expect(panel).toContain("left: 50%");
    expect(panel).toContain("translate: -50% -50%");
  });
});

describe("Textarea", () => {
  test("connects the label and shows the error message", () => {
    render(<Textarea label="Message" error="Enter a message." />);

    const textarea = screen.getByRole("textbox", { name: "Message" });
    expect(textarea.tagName).toBe("TEXTAREA");
    expect(textarea.className).toBe("dui-textarea");
    expect(textarea.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByText("Enter a message.")).toBeTruthy();
  });

  for (const [name, empty] of EMPTY_DESCRIPTIONS) {
    test(`renders a hidden empty description node for a ${name} description`, async () => {
      const { container } = render(
        <Textarea label="Message" description={empty} />,
      );
      await act(async () => {});

      expect(screen.getByRole("textbox", { name: "Message" })).toBeTruthy();
      expectHiddenEmptyDescription(container, ".dui-text-field-description");
    });
  }

  test("describes the textarea with a present description", async () => {
    const { container } = render(
      <Textarea label="Message" description="Keep it short." />,
    );
    await act(async () => {});

    const textarea = screen.getByRole("textbox", { name: "Message" });
    const nodes = container.querySelectorAll(".dui-text-field-description");
    expect(nodes.length).toBe(1);
    expect(nodes[0]?.textContent).toBe("Keep it short.");
    expectDescribedBy(textarea, nodes[0]);
  });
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

  test("focuses a TextField with autoFocus even after the close button", async () => {
    render(
      <DialogWith>
        <TextField label="Name" autoFocus />
      </DialogWith>,
    );
    await openDialog();

    const input = screen.getByRole("textbox", { name: "Name" });
    expect(input.getAttribute("data-autofocus")).not.toBeNull();
    expect(document.activeElement).toBe(input);
  });

  test("focuses a Textarea with autoFocus even after the close button", async () => {
    render(
      <DialogWith>
        <Textarea label="Message" autoFocus />
      </DialogWith>,
    );
    await openDialog();

    const textarea = screen.getByRole("textbox", { name: "Message" });
    expect(textarea.getAttribute("data-autofocus")).not.toBeNull();
    expect(document.activeElement).toBe(textarea);
  });

  test("focuses a NumberInput with autoFocus even after the close button", async () => {
    render(
      <DialogWith>
        <NumberInput label="Amount" autoFocus />
      </DialogWith>,
    );
    await openDialog();

    const input = screen.getByRole("textbox", { name: "Amount" });
    expect(input.getAttribute("data-autofocus")).not.toBeNull();
    expect(document.activeElement).toBe(input);
  });

  test("focuses a PasswordInput with autoFocus even after the close button", async () => {
    render(
      <DialogWith>
        <PasswordInput label="Password" autoFocus />
      </DialogWith>,
    );
    await openDialog();

    // A password input has no `textbox` role, so find it by its label.
    const input = screen.getByLabelText("Password");
    expect(input.getAttribute("data-autofocus")).not.toBeNull();
    expect(document.activeElement).toBe(input);
  });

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

  test("renders no data-autofocus on NumberInput and PasswordInput without autoFocus", async () => {
    render(
      <DialogWith>
        <NumberInput label="Amount" />
        <PasswordInput label="Password" />
      </DialogWith>,
    );
    await openDialog();

    expect(
      screen
        .getByRole("textbox", { name: "Amount" })
        .hasAttribute("data-autofocus"),
    ).toBe(false);
    expect(
      screen.getByLabelText("Password").hasAttribute("data-autofocus"),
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

  test("focuses a TextField with autoFocus on mount outside a dialog", () => {
    render(<TextField label="Name" autoFocus />);

    expect(document.activeElement).toBe(
      screen.getByRole("textbox", { name: "Name" }),
    );
  });

  test("focuses a Textarea with autoFocus on mount outside a dialog", () => {
    render(<Textarea label="Message" autoFocus />);

    expect(document.activeElement).toBe(
      screen.getByRole("textbox", { name: "Message" }),
    );
  });

  test("focuses a NumberInput with autoFocus on mount outside a dialog", () => {
    render(<NumberInput label="Amount" autoFocus />);

    expect(document.activeElement).toBe(
      screen.getByRole("textbox", { name: "Amount" }),
    );
  });

  test("focuses a PasswordInput with autoFocus on mount outside a dialog", () => {
    render(<PasswordInput label="Password" autoFocus />);

    expect(document.activeElement).toBe(screen.getByLabelText("Password"));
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

  const FOCUS_RETURN_CASES: [string, React.ReactElement, () => HTMLElement][] =
    [
      [
        "TextField",
        <TextField label="Name" autoFocus />,
        () => screen.getByRole("textbox", { name: "Name" }),
      ],
      [
        "Textarea",
        <Textarea label="Message" autoFocus />,
        () => screen.getByRole("textbox", { name: "Message" }),
      ],
      [
        "NumberInput",
        <NumberInput label="Amount" autoFocus />,
        () => screen.getByRole("textbox", { name: "Amount" }),
      ],
      [
        "PasswordInput",
        <PasswordInput label="Password" autoFocus />,
        () => screen.getByLabelText("Password"),
      ],
    ];

  for (const [name, element, getInput] of FOCUS_RETURN_CASES) {
    test(`focuses a ${name} with autoFocus on open and returns focus to the opener on Escape`, async () => {
      render(<ControlledDialog>{element}</ControlledDialog>);
      const opener = await openControlled();

      expect(document.activeElement).toBe(getInput());

      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
      });
      await settle();

      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement).toBe(opener);
    });

    test(`returns focus to the opener after Cancel with a ${name} with autoFocus`, async () => {
      render(<ControlledDialog>{element}</ControlledDialog>);
      const opener = await openControlled();

      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      });
      await settle();

      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement).toBe(opener);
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

  test("returns focus to the DialogTrigger after Escape with an autoFocus input", async () => {
    render(
      <DialogWith>
        <TextField label="Name" autoFocus />
      </DialogWith>,
    );
    await openDialog();
    const trigger = screen.getByRole("button", { name: "Open" });

    await act(async () => {
      fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
    });
    await settle();

    expect(document.activeElement).toBe(trigger);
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

    test("honors explicit initial focus over a marked field", async () => {
      render(
        <PopoverFixture explicitFocus>
          <TextField label="Critical" autoFocus />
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

    test("restores the SDK trigger after Escape", async () => {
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
      await waitFor(() => expect(document.activeElement).toBe(opener));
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
      explicitFocus = false,
    }: {
      panel: (typeof editorPanels)[number];
      children: React.ReactNode;
      explicitFocus?: boolean;
    }) {
      const cancelRef = React.useRef<HTMLButtonElement>(null);
      return (
        <Root>
          <Trigger>Open</Trigger>
          <Content
            initialFocus={explicitFocus ? () => cancelRef.current : undefined}
          >
            <Title>Edit</Title>
            <Close ref={cancelRef}>Cancel</Close>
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

        test("keeps the close button for an editing host in an inert subtree", async () => {
          render(
            <EditorFixture panel={panel}>
              <div inert>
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

        test("keeps the close button for an editing host nested in another editing host", async () => {
          render(
            <EditorFixture panel={panel}>
              <div
                ref={chromiumTabIndex}
                contentEditable
                suppressContentEditableWarning
                role="textbox"
                aria-label="Outer"
              >
                <div
                  ref={chromiumTabIndex}
                  contentEditable
                  suppressContentEditableWarning
                  role="textbox"
                  aria-label="Inner"
                  data-autofocus=""
                >
                  Text
                </div>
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

        test("honors explicit initial focus over a marked editing host", async () => {
          render(
            <EditorFixture panel={panel} explicitFocus>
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
          await act(async () => {
            await new Promise((resolve) => setTimeout(resolve, 50));
          });
          expect(document.activeElement).toBe(
            screen.getByRole("button", { name: "Cancel" }),
          );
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

describe("Checkbox", () => {
  test("toggles when its label is pressed", () => {
    const changes: unknown[] = [];
    render(
      <Checkbox
        label="Accept the terms"
        description="Read them first."
        onCheckedChange={(checked) => changes.push(checked)}
      />,
    );

    const control = screen.getByRole("checkbox", { name: "Accept the terms" });
    expect(control.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(screen.getByText("Accept the terms"));
    expect(control.getAttribute("aria-checked")).toBe("true");
    expect(changes).toEqual([true]);
  });

  for (const [name, empty] of EMPTY_DESCRIPTIONS) {
    test(`renders no description node for a ${name} description`, async () => {
      const { container } = render(
        <Checkbox label="Accept the terms" description={empty} />,
      );
      await act(async () => {});

      const control = screen.getByRole("checkbox", {
        name: "Accept the terms",
      });
      expect(container.querySelector(".dui-checkbox-description")).toBeNull();
      expect(control.hasAttribute("aria-describedby")).toBe(false);
    });
  }

  test("describes the checkbox with a present description", async () => {
    const { container } = render(
      <Checkbox label="Accept the terms" description="Read them first." />,
    );
    await act(async () => {});

    const control = screen.getByRole("checkbox", { name: "Accept the terms" });
    const nodes = container.querySelectorAll(".dui-checkbox-description");
    expect(nodes.length).toBe(1);
    expect(nodes[0]?.textContent).toBe("Read them first.");
    expectDescribedBy(control, nodes[0]);
  });

  test("keeps the description id after a caller aria-describedby", async () => {
    render(
      <>
        <p id="extra-help">Ask an adult first.</p>
        <Checkbox
          label="Accept the terms"
          description="Read them first."
          aria-describedby="extra-help"
        />
      </>,
    );
    await act(async () => {});

    const control = screen.getByRole("checkbox", { name: "Accept the terms" });
    const description = screen.getByText("Read them first.");
    const ids = (control.getAttribute("aria-describedby") ?? "").split(" ");
    expect(ids).toEqual(["extra-help", description.id]);
    for (const id of ids) {
      expect(document.getElementById(id)).not.toBeNull();
    }
  });

  test("keeps a multi-id caller aria-describedby as written", async () => {
    render(
      <Checkbox
        label="Accept the terms"
        description="Read them first."
        aria-describedby="a b"
      />,
    );
    await act(async () => {});

    const control = screen.getByRole("checkbox", { name: "Accept the terms" });
    const description = screen.getByText("Read them first.");
    expect(control.getAttribute("aria-describedby")).toBe(
      `a b ${description.id}`,
    );
  });

  test("uses only the caller aria-describedby without a description", async () => {
    render(<Checkbox label="Accept the terms" aria-describedby="extra-help" />);
    await act(async () => {});

    expect(
      screen
        .getByRole("checkbox", { name: "Accept the terms" })
        .getAttribute("aria-describedby"),
    ).toBe("extra-help");
  });

  test("adds no empty token for an empty caller aria-describedby", async () => {
    render(
      <Checkbox
        label="Accept the terms"
        description="Read them first."
        aria-describedby=""
      />,
    );
    await act(async () => {});

    expect(
      screen
        .getByRole("checkbox", { name: "Accept the terms" })
        .getAttribute("aria-describedby"),
    ).toBe(screen.getByText("Read them first.").id);
  });

  test("renders no aria-describedby with neither a description nor a caller value", async () => {
    render(<Checkbox label="Accept the terms" aria-describedby="" />);
    await act(async () => {});

    expect(
      screen
        .getByRole("checkbox", { name: "Accept the terms" })
        .hasAttribute("aria-describedby"),
    ).toBe(false);
  });

  test("reports the checked values of a group", () => {
    const values: string[][] = [];
    render(
      <CheckboxGroup
        aria-label="Toppings"
        defaultValue={["cheese"]}
        onValueChange={(value) => values.push(value)}
      >
        <Checkbox label="Cheese" value="cheese" />
        <Checkbox label="Olives" value="olives" />
      </CheckboxGroup>,
    );

    expect(
      screen
        .getByRole("checkbox", { name: "Cheese" })
        .getAttribute("aria-checked"),
    ).toBe("true");

    fireEvent.click(screen.getByRole("checkbox", { name: "Olives" }));
    expect(values.at(-1)).toEqual(["cheese", "olives"]);
  });

  // happy-dom computes no cascade, so the cursor is checked on the stylesheet
  // source. The row is a native label, so its rule keys on the disabled state
  // of the control inside it, which the DOM checks below pin.
  test("shows a not-allowed cursor on a disabled row only", () => {
    expect(block(".dui-checkbox-item")).toContain("cursor: pointer;");
    expect(
      block(".dui-checkbox-item:has(.dui-checkbox[data-disabled])"),
    ).toContain("cursor: not-allowed;");
  });

  test("marks the control inside the row disabled for the row cursor rule", () => {
    const { container } = render(
      <CheckboxGroup aria-label="Toppings" disabled>
        <Checkbox value="cheese" label="Cheese" />
      </CheckboxGroup>,
    );
    expect(
      container.querySelector(
        ".dui-checkbox-item .dui-checkbox[data-disabled]",
      ),
    ).not.toBeNull();
  });
});

describe("RadioGroup", () => {
  test("is named by its label and checks one option", () => {
    const values: (string | null)[] = [];
    render(
      <RadioGroup
        label="Plan"
        defaultValue="monthly"
        onValueChange={(value) => values.push(value)}
      >
        <RadioGroupItem value="monthly">Monthly</RadioGroupItem>
        <RadioGroupItem value="yearly">Yearly</RadioGroupItem>
      </RadioGroup>,
    );

    expect(screen.getByRole("radiogroup", { name: "Plan" })).toBeTruthy();
    const monthly = screen.getByRole("radio", { name: "Monthly" });
    const yearly = screen.getByRole("radio", { name: "Yearly" });
    expect(monthly.getAttribute("aria-checked")).toBe("true");

    fireEvent.click(yearly);
    expect(yearly.getAttribute("aria-checked")).toBe("true");
    expect(monthly.getAttribute("aria-checked")).toBe("false");
    expect(values).toEqual(["yearly"]);
  });

  for (const [name, empty] of EMPTY_DESCRIPTIONS) {
    test(`renders a hidden empty description node for a ${name} description`, async () => {
      const { container } = render(
        <RadioGroup label="Plan" description={empty}>
          <RadioGroupItem value="monthly">Monthly</RadioGroupItem>
        </RadioGroup>,
      );
      await act(async () => {});

      expect(screen.getByRole("radiogroup", { name: "Plan" })).toBeTruthy();
      expectHiddenEmptyDescription(container, ".dui-radio-field-description");
    });
  }

  test("describes the group with a present description", async () => {
    const { container } = render(
      <RadioGroup label="Plan" description="Billed every period.">
        <RadioGroupItem value="monthly">Monthly</RadioGroupItem>
      </RadioGroup>,
    );
    await act(async () => {});

    const group = screen.getByRole("radiogroup", { name: "Plan" });
    const nodes = container.querySelectorAll(".dui-radio-field-description");
    expect(nodes.length).toBe(1);
    expect(nodes[0]?.textContent).toBe("Billed every period.");
    expectDescribedBy(group, nodes[0]);
  });

  // See the Checkbox row cursor tests: the row is a native label.
  test("shows a not-allowed cursor on a disabled row only", () => {
    expect(block(".dui-radio-item")).toContain("cursor: pointer;");
    expect(block(".dui-radio-item:has(.dui-radio[data-disabled])")).toContain(
      "cursor: not-allowed;",
    );
  });

  test("marks the control inside the row disabled for the row cursor rule", () => {
    const { container } = render(
      <RadioGroup label="Plan" disabled>
        <RadioGroupItem value="monthly">Monthly</RadioGroupItem>
      </RadioGroup>,
    );
    expect(
      container.querySelector(".dui-radio-item .dui-radio[data-disabled]"),
    ).not.toBeNull();
  });
});

describe("Select", () => {
  test("shows the placeholder and opens a list of options", async () => {
    render(
      <Select label="Role" placeholder="Choose a role">
        <SelectOption value="viewer">Viewer</SelectOption>
        <SelectOption value="editor">Editor</SelectOption>
      </Select>,
    );

    const trigger = screen.getByRole("combobox", { name: "Role" });
    expect(trigger.className).toBe("dui-select");
    expect(trigger.textContent).toContain("Choose a role");

    await act(async () => {
      fireEvent.click(trigger);
    });
    expect(screen.getByRole("option", { name: "Editor" })).toBeTruthy();
  });

  test("reports the chosen option", async () => {
    const values: (string | null)[] = [];
    render(
      <Select label="Role" onValueChange={(value) => values.push(value)}>
        <SelectOption value="viewer">Viewer</SelectOption>
        <SelectOption value="editor">Editor</SelectOption>
      </Select>,
    );

    const trigger = screen.getByRole("combobox", { name: "Role" });
    await act(async () => {
      fireEvent.click(trigger);
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("option", { name: "Editor" }));
    });
    expect(values).toEqual(["editor"]);
    expect(trigger.textContent).toContain("Editor");
  });

  test.each([
    { name: "without multiple", untyped: {} as object },
    {
      name: "even when multiple is spread in",
      // `multiple` is omitted from the types; a JS caller or an untyped spread
      // must still not turn the select into a multi-value listbox at runtime.
      untyped: { multiple: true } as object,
    },
  ])("stays a single-value picker $name", async ({ untyped }) => {
    const values: unknown[] = [];
    render(
      <Select
        label="Role"
        value="viewer"
        onValueChange={(value) => values.push(value)}
        {...untyped}
      >
        <SelectOption value="viewer">Viewer</SelectOption>
        <SelectOption value="editor">Editor</SelectOption>
      </Select>,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("combobox", { name: "Role" }));
    });
    const listbox = screen.getByRole("listbox");
    expect(listbox.getAttribute("aria-multiselectable")).toBeNull();

    await act(async () => {
      fireEvent.click(screen.getByRole("option", { name: "Editor" }));
    });
    expect(values).toEqual(["editor"]);
    expect(
      screen.queryByRole("listbox")?.hasAttribute("data-closed") ?? true,
    ).toBe(true);
  });

  for (const [name, empty] of EMPTY_DESCRIPTIONS) {
    test(`renders a hidden empty description node for a ${name} description`, async () => {
      const { container } = render(
        <Select label="Role" description={empty}>
          <SelectOption value="viewer">Viewer</SelectOption>
        </Select>,
      );
      await act(async () => {});

      expect(screen.getByRole("combobox", { name: "Role" })).toBeTruthy();
      expectHiddenEmptyDescription(container, ".dui-text-field-description");
    });
  }

  test("describes the trigger with a present description", async () => {
    const { container } = render(
      <Select label="Role" description="Who can edit.">
        <SelectOption value="viewer">Viewer</SelectOption>
      </Select>,
    );
    await act(async () => {});

    const trigger = screen.getByRole("combobox", { name: "Role" });
    const nodes = container.querySelectorAll(".dui-text-field-description");
    expect(nodes.length).toBe(1);
    expect(nodes[0]?.textContent).toBe("Who can edit.");
    expectDescribedBy(trigger, nodes[0]);
  });

  test("shows the selected option in the trigger", () => {
    render(
      <Select label="Role" defaultValue="editor">
        <SelectOption value="viewer">Viewer</SelectOption>
        <SelectOption value="editor">Editor</SelectOption>
      </Select>,
    );

    const trigger = screen.getByRole("combobox", { name: "Role" });
    expect(trigger.textContent).toContain("Editor");
  });

  test.each([
    { mode: "controlled", selection: { value: "org-1" } },
    { mode: "uncontrolled", selection: { defaultValue: "org-1" } },
  ])(
    "refreshes the closed $mode trigger when the selected option text changes",
    async ({ selection }) => {
      const onValueChange = rs.fn();
      function picker(name: string) {
        return (
          <Select
            label="Organization"
            {...selection}
            onValueChange={onValueChange}
          >
            <>
              <SelectOption value="org-1">{name}</SelectOption>
              <SelectOption value="org-2">Second organization</SelectOption>
            </>
          </Select>
        );
      }

      const { rerender } = render(picker("Old name"));
      const trigger = screen.getByRole("combobox", { name: "Organization" });
      expect(trigger.textContent).toBe("Old name");
      expect(trigger.getAttribute("aria-expanded")).toBe("false");

      rerender(picker("New name"));

      expect(trigger.textContent).toBe("New name");
      expect(trigger.getAttribute("aria-expanded")).toBe("false");
      expect(onValueChange).not.toHaveBeenCalled();

      await act(async () => {
        fireEvent.click(trigger);
      });
      const updatedOption = screen.getByRole("option", { name: "New name" });
      expect(updatedOption.getAttribute("aria-selected")).toBe("true");
      await act(async () => {
        fireEvent.click(
          screen.getByRole("option", { name: "Second organization" }),
        );
      });
      expect(onValueChange).toHaveBeenCalledTimes(1);
      expect(onValueChange.mock.calls[0]?.[0]).toBe("org-2");
    },
  );

  test("refreshes a changed explicit label while the list stays closed", () => {
    const onValueChange = rs.fn();
    function picker(label: string) {
      return (
        <Select
          label="Organization"
          defaultValue="org-1"
          onValueChange={onValueChange}
        >
          <SelectOption value="org-1" label={label}>
            Different child text
          </SelectOption>
        </Select>
      );
    }

    const { rerender } = render(picker("Old label"));
    const trigger = screen.getByRole("combobox", { name: "Organization" });
    expect(trigger.textContent).toBe("Old label");

    rerender(picker("New label"));

    expect(trigger.textContent).toBe("New label");
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(onValueChange).not.toHaveBeenCalled();
  });

  test("keeps the SDK label resolver, custom option label and unmatched value", async () => {
    function CustomOption() {
      return <SelectOption value="custom">Custom option</SelectOption>;
    }

    render(
      <>
        <Select
          label="Resolver"
          defaultValue="org-1"
          itemToLabel={(value) => `Resolved ${value}`}
        >
          <SelectOption value="org-1">Declarative label</SelectOption>
        </Select>
        <Select label="Custom" defaultValue="custom">
          <CustomOption />
        </Select>
        <Select label="Unmatched" defaultValue="unknown">
          <SelectOption value="org-1">Declarative label</SelectOption>
        </Select>
      </>,
    );

    expect(screen.getByRole("combobox", { name: "Resolver" }).textContent).toBe(
      "Resolved org-1",
    );
    await waitFor(() => {
      expect(screen.getByRole("combobox", { name: "Custom" }).textContent).toBe(
        "Custom option",
      );
    });
    expect(
      screen.getByRole("combobox", { name: "Unmatched" }).textContent,
    ).toBe("unknown");
  });

  describe("trigger label sources", () => {
    test("uses the custom comparator to match the trigger label and the list option", async () => {
      const caseInsensitive = (itemValue: string, value: string) =>
        itemValue.toLowerCase() === value.toLowerCase();
      render(
        <>
          <Select
            label="Custom"
            value="PILOT"
            isItemEqualToValue={caseInsensitive}
          >
            <SelectOption value="pilot">Pilot version</SelectOption>
          </Select>
          <Select
            label="Unmatched custom"
            value="OTHER"
            isItemEqualToValue={caseInsensitive}
          >
            <SelectOption value="pilot">Pilot version</SelectOption>
          </Select>
          <Select label="Default" value="PILOT">
            <SelectOption value="pilot">Pilot version</SelectOption>
          </Select>
        </>,
      );

      const trigger = screen.getByRole("combobox", { name: "Custom" });
      expect(trigger.textContent).toBe("Pilot version");
      expect(
        screen.getByRole("combobox", { name: "Unmatched custom" }).textContent,
      ).toBe("OTHER");
      expect(
        screen.getByRole("combobox", { name: "Default" }).textContent,
      ).toBe("PILOT");

      await act(async () => {
        fireEvent.click(trigger);
      });
      expect(
        screen
          .getByRole("option", { name: "Pilot version" })
          .getAttribute("aria-selected"),
      ).toBe("true");
    });

    test("uses the item identity from itemToValue to match the trigger label and the list option", async () => {
      const lowercase = (value: string) => value.toLowerCase();
      render(
        <>
          <Select label="Mapped" value="OPTION" itemToValue={lowercase}>
            <SelectOption value="option">Selected label</SelectOption>
          </Select>
          <Select
            label="Unmatched mapped"
            value="OTHER"
            itemToValue={lowercase}
          >
            <SelectOption value="option">Selected label</SelectOption>
          </Select>
          <Select
            label="Comparator wins"
            value="OPTION"
            itemToValue={lowercase}
            isItemEqualToValue={() => false}
          >
            <SelectOption value="option">Selected label</SelectOption>
          </Select>
          <Select label="Strict" value="OPTION">
            <SelectOption value="option">Selected label</SelectOption>
          </Select>
        </>,
      );

      const trigger = screen.getByRole("combobox", { name: "Mapped" });
      expect(trigger.textContent).toBe("Selected label");
      expect(
        screen.getByRole("combobox", { name: "Unmatched mapped" }).textContent,
      ).toBe("OTHER");
      expect(
        screen.getByRole("combobox", { name: "Comparator wins" }).textContent,
      ).toBe("OPTION");
      expect(screen.getByRole("combobox", { name: "Strict" }).textContent).toBe(
        "OPTION",
      );

      await act(async () => {
        fireEvent.click(trigger);
      });
      expect(
        screen
          .getByRole("option", { name: "Selected label" })
          .getAttribute("aria-selected"),
      ).toBe("true");
    });

    test("drops the remembered label when the declared option disappears", () => {
      function picker(options: React.ReactNode) {
        return (
          <Select label="Version" value="pilot">
            {options}
          </Select>
        );
      }
      const stable = <SelectOption value="stable">Stable</SelectOption>;
      const { rerender } = render(
        picker([
          stable,
          <SelectOption key="pilot" value="pilot">
            Pilot version
          </SelectOption>,
        ]),
      );
      const trigger = screen.getByRole("combobox", { name: "Version" });
      expect(trigger.textContent).toBe("Pilot version");

      rerender(picker([stable]));
      expect(trigger.textContent).toBe("pilot");

      rerender(
        picker([
          stable,
          <SelectOption key="pilot" value="pilot">
            Renamed pilot
          </SelectOption>,
        ]),
      );
      expect(trigger.textContent).toBe("Renamed pilot");
    });

    test("keeps the remembered label for an uncontrolled selection whose option remains", () => {
      render(
        <Select label="Version" defaultValue="stable">
          <SelectOption value="stable">Stable</SelectOption>
          <SelectOption value="pilot">Pilot version</SelectOption>
        </Select>,
      );
      expect(
        screen.getByRole("combobox", { name: "Version" }).textContent,
      ).toBe("Stable");
    });

    test("omits hidden and aria-hidden option content from the trigger", () => {
      render(
        <>
          <Select label="Hidden" defaultValue="a">
            <SelectOption value="a">
              Plan <span hidden>secret subtitle</span>
            </SelectOption>
          </Select>
          <Select label="Decorative" defaultValue="a">
            <SelectOption value="a">
              Plan <span aria-hidden="true">decoration</span>
              <span aria-hidden>boolean decoration</span>
            </SelectOption>
          </Select>
          <Select label="Visible" defaultValue="a">
            <SelectOption value="a">
              Plan <span>visible subtitle</span>
              <span aria-hidden="false"> shown</span>
            </SelectOption>
          </Select>
          <Select label="Explicit" defaultValue="a">
            <SelectOption value="a" label="Explicit label">
              Plan <span hidden>secret subtitle</span>
            </SelectOption>
          </Select>
        </>,
      );

      expect(screen.getByRole("combobox", { name: "Hidden" }).textContent).toBe(
        "Plan ",
      );
      expect(
        screen.getByRole("combobox", { name: "Decorative" }).textContent,
      ).toBe("Plan ");
      expect(
        screen.getByRole("combobox", { name: "Visible" }).textContent,
      ).toBe("Plan visible subtitle shown");
      expect(
        screen.getByRole("combobox", { name: "Explicit" }).textContent,
      ).toBe("Explicit label");
    });

    test("reads the selected option from iterable children like an array", async () => {
      const first = (
        <SelectOption key="org-1" value="org-1">
          Organization one
        </SelectOption>
      );
      const second = (
        <SelectOption key="org-2" value="org-2">
          Organization two
        </SelectOption>
      );
      render(
        <>
          <Select label="Set" value="org-2">
            {new Set([first, second])}
          </Select>
          <Select label="Array" value="org-2">
            {[first, second]}
          </Select>
          <Select label="Missing" value="org-9">
            {new Set([first, second])}
          </Select>
          <Select label="Nested" value="org-2">
            <>{new Set([first, <div key="g">{new Set([second])}</div>])}</>
          </Select>
        </>,
      );

      const setTrigger = screen.getByRole("combobox", { name: "Set" });
      expect(setTrigger.textContent).toBe("Organization two");
      expect(setTrigger.textContent).toBe(
        screen.getByRole("combobox", { name: "Array" }).textContent,
      );
      expect(
        screen.getByRole("combobox", { name: "Missing" }).textContent,
      ).toBe("org-9");
      expect(screen.getByRole("combobox", { name: "Nested" }).textContent).toBe(
        "Organization two",
      );
    });

    test("derives bigint text for options that sit inside an iterable", () => {
      render(
        <Select label="Big" value="big">
          {
            new Set([
              <SelectOption key="big" value="big">
                {12345678901234567890n}
              </SelectOption>,
            ])
          }
        </Select>,
      );
      expect(screen.getByRole("combobox", { name: "Big" }).textContent).toBe(
        "12345678901234567890",
      );
    });

    describe("one-shot iterable option children", () => {
      // A fresh generator per call: it yields its items once, so a second read
      // of the same object returns nothing.
      function* yielded(...items: React.ReactNode[]) {
        yield* items;
      }

      function picker(
        children: () => React.ReactNode,
        props: { label?: string } = {},
      ) {
        return (
          <Select label="Quantity" value="value-id">
            <SelectOption value="value-id" label={props.label}>
              {children()}
            </SelectOption>
          </Select>
        );
      }

      async function expectTriggerAndRow(
        element: React.ReactElement,
        text: string,
      ) {
        const markup = document.createElement("div");
        markup.innerHTML = renderToStaticMarkup(element);
        expect(markup.querySelector(".dui-select-value")?.textContent).toBe(
          text,
        );
        render(element);
        const trigger = screen.getByRole("combobox", { name: "Quantity" });
        expect(trigger.textContent).toBe(text);
        await act(async () => {
          fireEvent.click(trigger);
        });
        expect(screen.getByRole("option", { name: text }).textContent).toBe(
          text,
        );
      }

      test("shows string items like array and Set children", async () => {
        const items = ["Displayed ", "name"];
        await expectTriggerAndRow(
          picker(() => items),
          "Displayed name",
        );
        cleanup();
        await expectTriggerAndRow(
          picker(() => new Set(items)),
          "Displayed name",
        );
        cleanup();
        await expectTriggerAndRow(
          picker(() => yielded(...items)),
          "Displayed name",
        );
      });

      test("keeps every digit of a bigint item and the text around it", async () => {
        await expectTriggerAndRow(
          picker(() => yielded(4n, " GiB")),
          "4 GiB",
        );
        cleanup();
        await expectTriggerAndRow(
          picker(() => yielded(12345678901234567890n)),
          "12345678901234567890",
        );
      });

      test("reads nested one-shot iterables and skips hidden elements", async () => {
        await expectTriggerAndRow(
          picker(() =>
            yielded(
              "Plan ",
              <span key="visible">{yielded("one", 2n)}</span>,
              <span key="hidden" hidden>
                secret
              </span>,
              <span key="aria" aria-hidden="true">
                {yielded(9n)}
              </span>,
              yielded(" end"),
            ),
          ),
          "Plan one2 end",
        );
      });

      test("keeps the text when the select renders again with the same generator", async () => {
        const children = yielded("Displayed ", "name");
        const element = picker(() => children);
        const { rerender } = render(element);
        rerender(<>{element}</>);
        const trigger = screen.getByRole("combobox", { name: "Quantity" });
        expect(trigger.textContent).toBe("Displayed name");
        await act(async () => {
          fireEvent.click(trigger);
        });
        expect(
          screen.getByRole("option", { name: "Displayed name" }).textContent,
        ).toBe("Displayed name");
      });

      test("keeps the explicit label and the value fallbacks", async () => {
        await expectTriggerAndRow(
          picker(() => yielded("Displayed ", "name"), { label: "Explicit" }),
          "Explicit",
        );
        cleanup();
        await expectTriggerAndRow(
          picker(() => yielded("  ", false, null)),
          "value-id",
        );
        cleanup();
        await expectTriggerAndRow(
          picker(() =>
            yielded(
              <span key="h" aria-hidden="true">
                {4n}
              </span>,
            ),
          ),
          "value-id",
        );
      });

      test("reports the string value on selection", async () => {
        const values: (string | null)[] = [];
        render(
          <Select
            label="Quantity"
            onValueChange={(value) => values.push(value)}
          >
            <SelectOption value="value-id">{yielded(4n, " GiB")}</SelectOption>
          </Select>,
        );
        const trigger = screen.getByRole("combobox", { name: "Quantity" });
        await act(async () => {
          fireEvent.click(trigger);
        });
        await act(async () => {
          fireEvent.click(screen.getByRole("option", { name: "4 GiB" }));
        });
        expect(trigger.textContent).toBe("4 GiB");
        expect(values).toEqual(["value-id"]);
      });
    });

    test("drops the old label when a closed empty-value option loses its text", () => {
      const onValueChange = rs.fn();
      function picker(children: React.ReactNode, label?: string) {
        return (
          <Select
            label="Filter"
            name="filter"
            value=""
            onValueChange={onValueChange}
          >
            <SelectOption value="" label={label}>
              {children}
            </SelectOption>
            <SelectOption value="mine">Mine</SelectOption>
          </Select>
        );
      }

      const { container, rerender } = render(picker("Everything"));
      const trigger = screen.getByRole("combobox", { name: "Filter" });
      expect(trigger.textContent).toBe("Everything");

      rerender(picker(null));

      expect(trigger.textContent).toBe("");
      expect(trigger.getAttribute("aria-expanded")).toBe("false");
      expect(
        container.querySelector<HTMLInputElement>("input[name='filter']")
          ?.value,
      ).toBe("");
      expect(onValueChange).not.toHaveBeenCalled();

      // An explicit label keeps its own text, and an unselected select keeps
      // its placeholder.
      rerender(picker(null, "Explicit label"));
      expect(trigger.textContent).toBe("Explicit label");
    });

    test("keeps the placeholder for a null selection after an option loses its text", () => {
      function picker(children: React.ReactNode) {
        return (
          <Select label="Filter" value={null} placeholder="Pick one">
            <SelectOption value="">{children}</SelectOption>
          </Select>
        );
      }
      const { rerender } = render(picker("Everything"));
      const trigger = screen.getByRole("combobox", { name: "Filter" });
      expect(trigger.textContent).toBe("Pick one");
      rerender(picker(null));
      expect(trigger.textContent).toBe("Pick one");
    });

    describe("options inside a custom component", () => {
      function Section({
        active,
        children,
      }: {
        active: boolean;
        children?: React.ReactNode;
      }) {
        return active ? <>{children}</> : null;
      }
      // Ignores the options it receives and renders its own.
      function Replacement({
        label,
      }: {
        label: string;
        children?: React.ReactNode;
      }) {
        return <SelectOption value="a">{label}</SelectOption>;
      }

      // Ignores the options it receives and renders one for another value.
      function OtherRow(_: { children?: React.ReactNode }) {
        return <SelectOption value="b">Other row</SelectOption>;
      }

      async function closeList(trigger: HTMLElement) {
        await act(async () => {
          fireEvent.keyDown(document.activeElement as Element, {
            key: "Escape",
          });
        });
        expect(trigger.getAttribute("aria-expanded")).toBe("false");
      }

      async function expectLabelThroughOpenAndClose(
        trigger: HTMLElement,
        label: string,
      ) {
        expect(trigger.textContent).toBe(label);
        await act(async () => {
          fireEvent.click(trigger);
        });
        expect(trigger.getAttribute("aria-expanded")).toBe("true");
        const rows = screen.getAllByRole("option");
        expect(rows.map((row) => row.textContent)).toEqual([label]);
        expect(rows[0]?.getAttribute("aria-selected")).toBe("true");
        expect(trigger.textContent).toBe(label);
        await closeList(trigger);
        expect(trigger.textContent).toBe(label);
      }

      test("shows the option that a sibling renders when an inactive wrapper drops its input", async () => {
        const onValueChange = rs.fn();
        render(
          <Select label="Choice" value="a" onValueChange={onValueChange}>
            <Section active={false}>
              <SelectOption value="a">Discarded label</SelectOption>
            </Section>
            <SelectOption value="a">Rendered label</SelectOption>
          </Select>,
        );

        await expectLabelThroughOpenAndClose(
          screen.getByRole("combobox", { name: "Choice" }),
          "Rendered label",
        );
        expect(onValueChange).not.toHaveBeenCalled();
      });

      test("shows the option that the wrapper renders instead of its input", async () => {
        const onValueChange = rs.fn();
        render(
          <Select label="Choice" value="a" onValueChange={onValueChange}>
            <Replacement label="Rendered label">
              <SelectOption value="a">Discarded label</SelectOption>
            </Replacement>
          </Select>,
        );

        await expectLabelThroughOpenAndClose(
          screen.getByRole("combobox", { name: "Choice" }),
          "Rendered label",
        );
        expect(onValueChange).not.toHaveBeenCalled();
      });

      test("shows the label of the selected row when each wrapper instance renders its own", async () => {
        const onValueChange = rs.fn();
        // Every mount of this wrapper gets its own `useId()`, so the hidden
        // copy and the list render different labels.
        function InstanceLabel(_props: { children?: React.ReactNode }) {
          const id = React.useId();
          return <SelectOption value="a">Rendered {id}</SelectOption>;
        }
        render(
          <Select label="Choice" value="a" onValueChange={onValueChange}>
            <InstanceLabel>
              <SelectOption value="a">Discarded label</SelectOption>
            </InstanceLabel>
          </Select>,
        );
        const trigger = screen.getByRole("combobox", { name: "Choice" });
        const closedLabel = trigger.textContent;

        for (let round = 0; round < 2; round += 1) {
          await act(async () => {
            fireEvent.click(trigger);
          });
          const row = screen.getByRole("option", { selected: true });
          expect(row.textContent).not.toBe(closedLabel);
          expect(trigger.textContent).toBe(row.textContent);

          await closeList(trigger);
          expect(trigger.textContent).toBe(closedLabel);
        }
        expect(onValueChange).not.toHaveBeenCalled();
      });

      test("keeps the caller's itemToLabel while the list is open", async () => {
        const onValueChange = rs.fn();
        render(
          <Select
            label="Choice"
            value="a"
            itemToLabel={(value) => `Resolved ${value}`}
            onValueChange={onValueChange}
          >
            <Replacement label="Rendered label">
              <SelectOption value="a">Discarded label</SelectOption>
            </Replacement>
          </Select>,
        );
        const trigger = screen.getByRole("combobox", { name: "Choice" });
        await act(async () => {
          fireEvent.click(trigger);
        });
        expect(trigger.textContent).toBe("Resolved a");
        expect(onValueChange).not.toHaveBeenCalled();
      });

      test("shows the replacement when the wrapper stops rendering its input", async () => {
        function picker(active: boolean) {
          return (
            <Select label="Choice" value="a">
              <Section active={active}>
                <SelectOption value="a">Input label</SelectOption>
              </Section>
              <Section active={!active}>
                <SelectOption value="a">Fallback label</SelectOption>
              </Section>
            </Select>
          );
        }
        const { rerender } = render(picker(true));
        const trigger = screen.getByRole("combobox", { name: "Choice" });
        expect(trigger.textContent).toBe("Input label");

        rerender(picker(false));
        expect(trigger.textContent).toBe("Fallback label");

        rerender(picker(true));
        expect(trigger.textContent).toBe("Input label");
      });

      function hiddenValue(container: HTMLElement) {
        return container.querySelector<HTMLInputElement>("input[name='choice']")
          ?.value;
      }

      test.each([
        {
          wrapper: "renders nothing",
          children: (
            <Section active={false}>
              <SelectOption value="a">Discarded label</SelectOption>
            </Section>
          ),
          rows: [],
        },
        {
          wrapper: "renders only an unmatched row",
          children: (
            <OtherRow>
              <SelectOption value="a">Discarded label</SelectOption>
            </OtherRow>
          ),
          rows: ["Other row"],
        },
      ])(
        "shows the value after mount when the wrapper $wrapper",
        async ({ children, rows }) => {
          const onValueChange = rs.fn();
          const { container } = render(
            <Select
              label="Choice"
              name="choice"
              value="a"
              onValueChange={onValueChange}
            >
              {children}
            </Select>,
          );
          const trigger = screen.getByRole("combobox", { name: "Choice" });
          expect(trigger.textContent).toBe("a");

          await act(async () => {
            fireEvent.click(trigger);
          });
          expect(trigger.getAttribute("aria-expanded")).toBe("true");
          const options = screen.queryAllByRole("option");
          expect(options.map((option) => option.textContent)).toEqual(rows);
          expect(
            options.filter(
              (option) => option.getAttribute("aria-selected") === "true",
            ),
          ).toEqual([]);
          expect(trigger.textContent).toBe("a");

          await closeList(trigger);
          expect(trigger.textContent).toBe("a");
          expect(hiddenValue(container)).toBe("a");
          expect(onValueChange).not.toHaveBeenCalled();
        },
      );

      test("follows a rendered replacement that appears and disappears while closed", () => {
        const onValueChange = rs.fn();
        function picker(replaced: boolean) {
          return (
            <Select
              label="Choice"
              name="choice"
              value="a"
              onValueChange={onValueChange}
            >
              <Section active={false}>
                <SelectOption value="a">Discarded label</SelectOption>
              </Section>
              <Section active={replaced}>
                <SelectOption value="a">Replacement label</SelectOption>
              </Section>
            </Select>
          );
        }
        const { container, rerender } = render(picker(false));
        const trigger = screen.getByRole("combobox", { name: "Choice" });
        expect(trigger.textContent).toBe("a");

        rerender(picker(true));
        expect(trigger.textContent).toBe("Replacement label");

        rerender(picker(false));
        expect(trigger.textContent).toBe("a");
        expect(trigger.getAttribute("aria-expanded")).toBe("false");
        expect(hiddenValue(container)).toBe("a");
        expect(onValueChange).not.toHaveBeenCalled();
      });

      test("keeps the label of the items list for a dropped input option", () => {
        render(
          <>
            <Select
              label="Listed"
              value="a"
              items={[
                {
                  type: "group",
                  items: [{ value: "a", label: "Items label" }],
                },
              ]}
            >
              <Section active={false}>
                <SelectOption value="a">Discarded label</SelectOption>
              </Section>
            </Select>
            <Select
              label="Unlisted"
              value="a"
              items={[{ value: "b", label: "Other" }]}
            >
              <Section active={false}>
                <SelectOption value="a">Discarded label</SelectOption>
              </Section>
            </Select>
          </>,
        );
        expect(
          screen.getByRole("combobox", { name: "Listed" }).textContent,
        ).toBe("Items label");
        expect(
          screen.getByRole("combobox", { name: "Unlisted" }).textContent,
        ).toBe("a");
      });

      test("keeps the input label in server markup until the hydrated copy mounts", async () => {
        const element = (
          <>
            <Select label="Choice" value="a">
              <Section active={false}>
                <SelectOption value="a">Input label</SelectOption>
              </Section>
            </Select>
            <Select
              label="Resolved"
              value="a"
              itemToLabel={(value) => `Resolved ${value}`}
            >
              <Section active={false}>
                <SelectOption value="a">Input label</SelectOption>
              </Section>
            </Select>
          </>
        );
        const container = document.createElement("div");
        container.innerHTML = renderToString(element);
        document.body.append(container);
        const serverLabels = [
          ...container.querySelectorAll(".dui-select-value"),
        ].map((node) => node.textContent);
        expect(serverLabels).toEqual(["Input label", "Resolved a"]);

        const errors = rs.spyOn(console, "error");
        try {
          render(element, { container, hydrate: true });
          await act(async () => {});
          expect(errors).not.toHaveBeenCalled();
        } finally {
          errors.mockRestore();
        }
        expect(
          screen.getByRole("combobox", { name: "Choice" }).textContent,
        ).toBe("a");
        expect(
          screen.getByRole("combobox", { name: "Resolved" }).textContent,
        ).toBe("Resolved a");
      });

      test("follows a label change of a wrapped option while the list is closed", () => {
        function picker(label: string, replaced: string) {
          return (
            <Select label="Choice" value="a">
              <Replacement label={replaced}>
                <SelectOption value="a">{label}</SelectOption>
              </Replacement>
            </Select>
          );
        }
        const { rerender } = render(picker("Input one", "Rendered one"));
        const trigger = screen.getByRole("combobox", { name: "Choice" });
        expect(trigger.textContent).toBe("Rendered one");

        rerender(picker("Input two", "Rendered two"));
        expect(trigger.textContent).toBe("Rendered two");

        function passthrough(label: string) {
          return (
            <Select label="Pass through" value="a">
              <Section active>
                <SelectOption value="a">{label}</SelectOption>
              </Section>
            </Select>
          );
        }
        const view = render(passthrough("Before"));
        const passTrigger = screen.getByRole("combobox", {
          name: "Pass through",
        });
        expect(passTrigger.textContent).toBe("Before");
        view.rerender(passthrough("After"));
        expect(passTrigger.textContent).toBe("After");
      });

      test("keeps the caller's itemToLabel for a wrapped option", () => {
        render(
          <Select
            label="Choice"
            value="a"
            itemToLabel={(value) => `Resolved ${value}`}
          >
            <Replacement label="Rendered label">
              <SelectOption value="a">Discarded label</SelectOption>
            </Replacement>
          </Select>,
        );
        expect(
          screen.getByRole("combobox", { name: "Choice" }).textContent,
        ).toBe("Resolved a");
      });

      test("reads a wrapped option the same way as a fragment and a host element", () => {
        render(
          <>
            <Select label="Fragment" value="a">
              <>
                <SelectOption value="a">Fragment label</SelectOption>
              </>
            </Select>
            <Select label="Host" value="a">
              <div>
                <SelectOption value="a">Host label</SelectOption>
              </div>
            </Select>
            <Select label="Wrapped" value="a">
              <Section active>
                <SelectOption value="a">Wrapped label</SelectOption>
              </Section>
            </Select>
          </>,
        );
        expect(
          screen.getByRole("combobox", { name: "Fragment" }).textContent,
        ).toBe("Fragment label");
        expect(screen.getByRole("combobox", { name: "Host" }).textContent).toBe(
          "Host label",
        );
        expect(
          screen.getByRole("combobox", { name: "Wrapped" }).textContent,
        ).toBe("Wrapped label");
      });

      test("does not add the hidden option copy to the page", async () => {
        const { container } = render(
          <Select label="Choice" value="a">
            <Replacement label="Rendered label">
              <SelectOption value="a">Discarded label</SelectOption>
            </Replacement>
          </Select>,
        );
        await act(async () => {});
        expect(container.textContent).not.toContain("Discarded label");
        expect(screen.queryAllByRole("option")).toEqual([]);
      });

      test("renders the input label on the server", () => {
        const markup = document.createElement("div");
        markup.innerHTML = renderToStaticMarkup(
          <Select label="Choice" value="a">
            <Section active>
              <SelectOption value="a">Server label</SelectOption>
            </Section>
          </Select>,
        );
        expect(markup.querySelector(".dui-select-value")?.textContent).toBe(
          "Server label",
        );
      });
    });
  });

  describe("option text", () => {
    function renderInterpolated() {
      const os = "Linux";
      const name = "node-24-toolchain";
      return render(
        <Select label="Source" defaultValue="base:1">
          <SelectOption value="base:1">{os} base image</SelectOption>
          <SelectOption value="template:t1">Template: {name}</SelectOption>
        </Select>,
      );
    }

    test("shows interpolated children in the trigger before and after hover and focus", async () => {
      renderInterpolated();
      const trigger = screen.getByRole("combobox", { name: "Source" });
      expect(trigger.textContent).toContain("Linux base image");

      await act(async () => {
        fireEvent.pointerEnter(trigger);
        fireEvent.mouseEnter(trigger);
      });
      expect(trigger.textContent).toContain("Linux base image");
      expect(trigger.textContent).not.toContain("base:1");

      await act(async () => {
        fireEvent.focus(trigger);
      });
      expect(trigger.textContent).toContain("Linux base image");
      expect(trigger.textContent).not.toContain("base:1");
    });

    test("shows interpolated children in the option list", async () => {
      renderInterpolated();
      const trigger = screen.getByRole("combobox", { name: "Source" });
      await act(async () => {
        fireEvent.click(trigger);
      });
      expect(
        screen.getAllByRole("option").map((option) => option.textContent),
      ).toEqual(["Linux base image", "Template: node-24-toolchain"]);
      expect(trigger.textContent).toContain("Linux base image");

      await act(async () => {
        fireEvent.click(
          screen.getByRole("option", { name: "Template: node-24-toolchain" }),
        );
      });
      expect(trigger.textContent).toContain("Template: node-24-toolchain");
    });

    test.each([
      { name: "standalone bigint", children: 12n, text: "12" },
      { name: "mixed bigint", children: [12n, " GiB"], text: "12 GiB" },
      {
        name: "nested bigint beyond the safe integer range",
        children: <span>{9007199254740993n}</span>,
        text: "9007199254740993",
      },
      { name: "number", children: 12, text: "12" },
    ])("shows the selected text for $name", ({ children, text }) => {
      const select = (
        <Select label="Quantity" defaultValue="option-id">
          <>
            <SelectOption value="option-id">{children}</SelectOption>
            <SelectOption value="other-option">Other option</SelectOption>
          </>
        </Select>
      );
      const markup = document.createElement("div");
      markup.innerHTML = renderToStaticMarkup(select);
      expect(markup.querySelector(".dui-select-value")?.textContent).toBe(text);

      render(select);
      expect(
        screen.getByRole("combobox", { name: "Quantity" }).textContent,
      ).toBe(text);
    });

    test("shows a mixed bigint option and reports its string value on selection", async () => {
      const values: (string | null)[] = [];
      render(
        <Select label="Quantity" onValueChange={(value) => values.push(value)}>
          <SelectOption value="option-id">{12n} GiB</SelectOption>
        </Select>,
      );

      const trigger = screen.getByRole("combobox", { name: "Quantity" });
      await act(async () => {
        fireEvent.click(trigger);
      });
      const option = screen.getByRole("option", { name: "12 GiB" });
      await act(async () => {
        fireEvent.click(option);
      });
      expect(trigger.textContent).toBe("12 GiB");
      expect(values).toEqual(["option-id"]);
    });

    test("prefers an explicit label over bigint children", () => {
      render(
        <Select label="Quantity" defaultValue="option-id">
          <SelectOption value="option-id" label="Twelve">
            {12n}
          </SelectOption>
        </Select>,
      );
      const trigger = screen.getByRole("combobox", { name: "Quantity" });
      expect(trigger.textContent).toBe("Twelve");
    });

    test("uses a nonempty explicit label in the trigger and list", async () => {
      const option = (
        <SelectOption value="option-id" label="Twelve">
          Dozen
        </SelectOption>
      );
      const markup = document.createElement("div");
      markup.innerHTML = renderToStaticMarkup(
        <Select label="Quantity" defaultValue="option-id">
          {option}
        </Select>,
      );
      expect(markup.querySelector(".dui-select-value")?.textContent).toBe(
        "Twelve",
      );
      const values: (string | null)[] = [];
      render(
        <Select label="Quantity" onValueChange={(value) => values.push(value)}>
          {option}
        </Select>,
      );
      const trigger = screen.getByRole("combobox", { name: "Quantity" });
      await act(async () => {
        fireEvent.click(trigger);
      });
      const row = screen.getByRole("option", { name: "Twelve" });
      expect(row.textContent).toBe("Twelve");
      await act(async () => {
        fireEvent.click(row);
      });
      expect(trigger.textContent).toBe("Twelve");
      expect(values).toEqual(["option-id"]);
    });

    test("keeps the row's child text for an empty explicit label", async () => {
      render(
        <Select label="Quantity">
          <SelectOption value="option-id" label="">
            Dozen
          </SelectOption>
        </Select>,
      );
      await act(async () => {
        fireEvent.click(screen.getByRole("combobox", { name: "Quantity" }));
      });
      expect(screen.getByRole("option", { name: "Dozen" }).textContent).toBe(
        "Dozen",
      );
    });

    test.each([
      { name: "a string", children: "Monthly" },
      { name: "an array", children: ["Month", "ly"] },
      { name: "a nested element", children: <span>Monthly</span> },
      { name: "a bigint", children: 12n, text: "12" },
    ])(
      "names an option with an empty explicit label from $name child",
      async ({ children, text = "Monthly" }) => {
        const field = (
          <Select label="Plan" value="billing-monthly">
            <SelectOption value="billing-monthly" label="">
              {children}
            </SelectOption>
          </Select>
        );
        const container = document.createElement("div");
        container.innerHTML = renderToString(field);
        document.body.append(container);
        const value = () =>
          container.querySelector(".dui-select-value")?.textContent;
        expect(value()).toBe(text);

        render(field, { container, hydrate: true });
        await act(async () => {});
        expect(value()).toBe(text);

        const trigger = screen.getByRole("combobox", { name: "Plan" });
        await act(async () => {
          fireEvent.click(trigger);
        });
        const row = screen.getByRole("option", { name: text });
        expect(row.textContent).toBe(text);
        expect(row.getAttribute("aria-selected")).toBe("true");
        expect(value()).toBe(text);

        await act(async () => {
          fireEvent.keyDown(document.activeElement as Element, {
            key: "Escape",
          });
        });
        expect(trigger.getAttribute("aria-expanded")).toBe("false");
        expect(value()).toBe(text);
      },
    );

    test("keeps itemToLabel over child text for an empty explicit label", () => {
      render(
        <Select
          label="Plan"
          defaultValue="monthly"
          itemToLabel={(value) => `Resolved ${value}`}
        >
          <SelectOption value="monthly" label="">
            {["Month", "ly"]}
          </SelectOption>
        </Select>,
      );
      expect(screen.getByRole("combobox", { name: "Plan" }).textContent).toBe(
        "Resolved monthly",
      );
    });

    test("does not replace textless children of an empty explicit label with the value", async () => {
      render(
        <Select label="Plan" defaultValue="monthly">
          <SelectOption value="monthly" label="">
            <span aria-hidden="true">*</span>
          </SelectOption>
        </Select>,
      );
      await act(async () => {
        fireEvent.click(screen.getByRole("combobox", { name: "Plan" }));
      });
      expect(screen.getByRole("option").textContent).not.toContain("monthly");
    });

    test("reads the text of nested elements and numbers", () => {
      const slot = 2;
      render(
        <>
          <Select label="Nested" defaultValue="a">
            <SelectOption value="a">
              <span>
                Nested <strong>text</strong>
              </span>
            </SelectOption>
          </Select>
          <Select label="Slot" defaultValue="s">
            <SelectOption value="s">Slot {slot}</SelectOption>
          </Select>
        </>,
      );
      expect(
        screen.getByRole("combobox", { name: "Nested" }).textContent,
      ).toContain("Nested text");
      expect(
        screen.getByRole("combobox", { name: "Slot" }).textContent,
      ).toContain("Slot 2");
    });

    test.each([
      { name: "an empty string", children: "" },
      { name: "whitespace", children: "  " },
      { name: "nested whitespace", children: <span>{"  "}</span> },
      { name: "textless children", children: [null, false] },
    ])("shows the option value for $name", async ({ children }) => {
      const option = <SelectOption value="raw-value">{children}</SelectOption>;
      const preselected = (
        <Select label="Preselected" defaultValue="raw-value">
          {option}
        </Select>
      );
      const markup = document.createElement("div");
      markup.innerHTML = renderToStaticMarkup(preselected);
      expect(markup.querySelector(".dui-select-value")?.textContent).toBe(
        "raw-value",
      );

      const values: (string | null)[] = [];
      render(
        <>
          {preselected}
          <Select label="Empty" onValueChange={(value) => values.push(value)}>
            {option}
          </Select>
        </>,
      );
      const preselectedTrigger = screen.getByRole("combobox", {
        name: "Preselected",
      });
      expect(preselectedTrigger.textContent).toBe("raw-value");
      await act(async () => {
        fireEvent.click(preselectedTrigger);
      });
      const preselectedRow = screen.getByRole("option", { name: "raw-value" });
      expect(preselectedRow.textContent).toBe("raw-value");
      expect(preselectedRow.getAttribute("aria-selected")).toBe("true");
      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
      });
      expect(preselectedTrigger.getAttribute("aria-expanded")).toBe("false");
      expect(preselectedTrigger.textContent).toBe("raw-value");

      const trigger = screen.getByRole("combobox", { name: "Empty" });
      await act(async () => {
        fireEvent.click(trigger);
      });
      const row = screen.getByRole("option", { name: "raw-value" });
      expect(row.textContent).toBe("raw-value");
      await act(async () => {
        fireEvent.click(row);
      });
      expect(trigger.textContent).toBe("raw-value");
      expect(values).toEqual(["raw-value"]);
    });

    test.each([
      { name: "hidden bigint", children: <span hidden>{12n}</span> },
      {
        name: "aria-hidden bigint",
        children: <span aria-hidden="true">{12n}</span>,
      },
      {
        name: "boolean aria-hidden bigint",
        children: <span aria-hidden>{12n}</span>,
      },
      {
        name: "nested hidden bigint",
        children: (
          <span>
            <span hidden>{12n}</span>
          </span>
        ),
      },
      {
        name: "hidden bigint beside whitespace",
        children: [
          " ",
          <span hidden key="hidden">
            {12n}
          </span>,
          " ",
        ],
      },
      {
        name: "aria-hidden bigint beside whitespace",
        children: [
          <span aria-hidden="true" key="decoration">
            {12n}
          </span>,
          "  ",
        ],
      },
    ])(
      "shows the option value when the only bigint text is ignored: $name",
      async ({ children }) => {
        const option = (
          <SelectOption value="option-id">{children}</SelectOption>
        );
        const markup = document.createElement("div");
        markup.innerHTML = renderToStaticMarkup(
          <Select label="Quantity" defaultValue="option-id">
            {option}
          </Select>,
        );
        expect(markup.querySelector(".dui-select-value")?.textContent).toBe(
          "option-id",
        );

        render(
          <Select label="Quantity" defaultValue="option-id">
            {option}
          </Select>,
        );
        const trigger = screen.getByRole("combobox", { name: "Quantity" });
        expect(trigger.textContent).toBe("option-id");
        await act(async () => {
          fireEvent.click(trigger);
        });
        const row = screen.getByRole("option", { name: "option-id" });
        expect(row.textContent).toBe("option-id");
        expect(row.getAttribute("aria-selected")).toBe("true");
      },
    );

    test("keeps visible bigint text next to an ignored bigint", () => {
      const markup = document.createElement("div");
      markup.innerHTML = renderToStaticMarkup(
        <Select label="Quantity" defaultValue="option-id">
          <SelectOption value="option-id">
            {12n} <span hidden>{34n}</span>
          </SelectOption>
        </Select>,
      );
      expect(markup.querySelector(".dui-select-value")?.textContent).toBe(
        "12 ",
      );
    });
  });

  test("insets the trigger with logical padding so right-to-left keeps 14px on the value side", () => {
    const rule = block(".dui-select");
    expect(rule).toContain("padding-inline: 14px 12px");
    expect(rule).toContain("padding-block: 0");
    expect(rule).not.toMatch(/(^|[\s;])padding:/);
  });

  test("keeps a long value on one line and truncates it with an ellipsis", () => {
    const trigger = block(".dui-select");
    expect(trigger).toContain("min-width: 0");

    const value = block(".dui-select-value");
    expect(value).toContain("min-width: 0");
    expect(value).toContain("overflow: hidden");
    expect(value).toContain("text-overflow: ellipsis");
    expect(value).toContain("white-space: nowrap");
  });

  test("renders a long value as the first child of the trigger with its full text", () => {
    const longValue = "first.last+notifications@example.com";
    render(
      <Select label="Email" defaultValue={longValue}>
        <SelectOption value={longValue}>{longValue}</SelectOption>
        <SelectOption value="short">Short</SelectOption>
      </Select>,
    );

    const trigger = screen.getByRole("combobox", { name: "Email" });
    const value = trigger.firstElementChild;
    expect(value?.tagName).toBe("SPAN");
    expect(value?.classList.contains("dui-select-value")).toBe(true);
    expect(value?.textContent).toBe(longValue);
  });
});

describe("Tabs", () => {
  test("shows the panel of the selected tab", async () => {
    render(
      <Tabs defaultValue="account">
        <TabsList aria-label="Settings">
          <TabsTab value="account">Account</TabsTab>
          <TabsTab value="password">Password</TabsTab>
        </TabsList>
        <TabsPanel value="account">Manage your profile.</TabsPanel>
        <TabsPanel value="password">Choose a new password.</TabsPanel>
      </Tabs>,
    );

    const account = screen.getByRole("tab", { name: "Account" });
    expect(account.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("tabpanel").textContent).toBe(
      "Manage your profile.",
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("tab", { name: "Password" }));
    });
    expect(
      screen
        .getByRole("tab", { name: "Password" })
        .getAttribute("aria-selected"),
    ).toBe("true");
    expect(screen.getByRole("tabpanel").textContent).toBe(
      "Choose a new password.",
    );
  });

  // The vertical stylesheet rules select on the SDK `data-orientation`
  // attribute, so lock the attributes they depend on.
  test("marks every part of vertical tabs with the orientation", () => {
    render(
      <Tabs defaultValue="account" orientation="vertical">
        <TabsList aria-label="Settings">
          <TabsTab value="account">Account</TabsTab>
          <TabsTab value="password">Password</TabsTab>
        </TabsList>
        <TabsPanel value="account">Manage your profile.</TabsPanel>
        <TabsPanel value="password">Choose a new password.</TabsPanel>
      </Tabs>,
    );

    const list = screen.getByRole("tablist", { name: "Settings" });
    expect(list.getAttribute("aria-orientation")).toBe("vertical");
    expect(list.getAttribute("data-orientation")).toBe("vertical");
    expect(
      screen
        .getByRole("tab", { name: "Account" })
        .getAttribute("data-orientation"),
    ).toBe("vertical");
    expect(screen.getByRole("tabpanel").getAttribute("data-orientation")).toBe(
      "vertical",
    );
  });

  // The check is textual because happy-dom does not compute the cascade or
  // apply `:hover`.
  test("skips the hover color on disabled tabs", () => {
    expect(block(".dui-tabs-tab:hover:not([data-disabled])")).toBe(
      "color: var(--dui-color-text);",
    );
    expect(block(".dui-tabs-tab[data-disabled]")).toContain("opacity: 0.5");
    expect(block(".dui-tabs-tab[data-selected]")).toContain(
      "color: var(--dui-color-text)",
    );
  });

  // The selection marker is the 2px border, so the focus ring must start
  // 1px past it (-5px = -(2px border + 1px gap + 2px ring)) instead of
  // covering it. The ring does not touch the border, so the sizes stay.
  test("keeps the selected tab marker visible beside the focus ring", () => {
    const focus = block(".dui-tabs-tab:focus-visible");
    expect(focus).toContain("outline: 2px solid var(--dui-color-focus-ring)");
    expect(focus).toContain("outline-offset: -5px");
    expect(block(".dui-tabs-tab")).toContain("border-bottom: 2px solid");
    expect(block('.dui-tabs-tab[data-orientation="vertical"]')).toContain(
      "border-inline-end: 2px solid transparent",
    );
    // The vertical rule only rounds the corners, so it keeps the offset.
    expect(
      block('.dui-tabs-tab[data-orientation="vertical"]:focus-visible'),
    ).not.toContain("outline-offset");
  });

  test("lays vertical tabs out as a column beside the panel", () => {
    expect(block('.dui-tabs[data-orientation="vertical"]')).toContain(
      "display: flex",
    );
    const list = block('.dui-tabs-list[data-orientation="vertical"]');
    expect(list).toContain("flex-direction: column");
    expect(list).toContain(
      "border-inline-end: 1px solid var(--dui-color-neutral-hover)",
    );
    expect(list).toContain("border-bottom: 0");

    const tab = block('.dui-tabs-tab[data-orientation="vertical"]');
    expect(tab).toContain("border-inline-end: 2px solid transparent");
    expect(tab).toContain("margin-inline-end: -1px");
    expect(tab).toContain("margin-bottom: 0");
    expect(tab).toContain("border-bottom: 0");

    expect(
      block('.dui-tabs-tab[data-orientation="vertical"][data-selected]'),
    ).toContain("border-inline-end-color: var(--dui-color-text)");
    expect(block('.dui-tabs-panel[data-orientation="vertical"]')).toContain(
      "padding-top: 0",
    );
  });

  // happy-dom computes no layout, so this checks the stylesheet source. A
  // real-browser check covers the geometry and find-in-page reveal.
  test("gives inactive findable panels no padding or flex share", () => {
    const findable = block('.dui-tabs-panel[hidden="until-found"]');
    expect(findable).toContain("flex: none");
    expect(findable).toContain("padding: 0");
    // The rule must not remove the box: find-in-page needs it.
    expect(findable).not.toMatch(/display:\s*none/);
    // It must come after the orientation rules to win at equal specificity.
    expect(
      css.indexOf('.dui-tabs-panel[hidden="until-found"] {'),
    ).toBeGreaterThan(
      css.indexOf('.dui-tabs-panel[data-orientation="vertical"] {'),
    );
    // Ordinary panels keep their rules.
    expect(block(".dui-tabs-panel")).toContain("padding-top: 16px");
    expect(block('.dui-tabs-panel[data-orientation="vertical"]')).toContain(
      "flex: 1",
    );
  });

  test("keeps inactive findable panels out of the vertical tab gap", () => {
    // A zero-size flex item still adds the parent's gap.
    const findable = block(
      '.dui-tabs[data-orientation="vertical"]\n' +
        '    > .dui-tabs-panel[hidden="until-found"]',
    );
    expect(findable).toContain("position: absolute");
    expect(findable).not.toMatch(/display:\s*none/);
    expect(block('.dui-tabs[data-orientation="vertical"]')).toContain(
      "gap: 24px",
    );
  });

  test("mirrors vertical tabs with logical properties only", () => {
    const tabsRules = css.slice(
      css.indexOf("/* Tabs */"),
      css.indexOf("/* Tooltip */"),
    );
    expect(tabsRules).not.toMatch(/\[dir=/);
    expect(tabsRules).not.toMatch(/:dir\(/);
  });
});

describe("Tooltip", () => {
  // happy-dom does not compute layout. Check the authored wrapping rule.
  test("allows long unbroken text to wrap inside the tooltip width", () => {
    const tooltip = block(".dui-tooltip");
    expect(tooltip).toContain("max-width: 280px");
    expect(tooltip).toContain("overflow-wrap: anywhere");
  });

  test("describes its trigger with hidden content", () => {
    render(
      <Tooltip>
        <TooltipTrigger>Share</TooltipTrigger>
        <TooltipContent>Anyone with the link can view</TooltipContent>
      </Tooltip>,
    );

    const trigger = screen.getByRole("button", { name: "Share" });
    const content = document.getElementById(
      trigger.getAttribute("aria-describedby") ?? "",
    );
    expect(content?.getAttribute("role")).toBe("tooltip");
    expect(content?.className).toBe("dui-tooltip");
    expect(content?.textContent).toBe("Anyone with the link can view");
    expect(content?.hasAttribute("hidden")).toBe(true);
  });
});

// Helpers that read the authored hex tokens from the stylesheet source. The
// focus ring, error border, field placeholder and pressed Toggle tests share them.
const compact = css
  .replace(/\s+/g, " ")
  .replace(/\( /g, "(")
  .replace(/ \)/g, ")");

// Bodies of every `@media (prefers-color-scheme: dark)` block, by brace
// matching. `block()` returns only the first match of a selector.
function darkMediaBodies(): string[] {
  const opener = "@media (prefers-color-scheme: dark) {";
  const bodies: string[] = [];
  let from = compact.indexOf(opener);
  while (from !== -1) {
    const start = from + opener.length;
    let depth = 1;
    let end = start;
    while (depth > 0 && end < compact.length) {
      const char = compact[end];
      if (char === "{") depth += 1;
      if (char === "}") depth -= 1;
      end += 1;
    }
    bodies.push(compact.slice(start, end - 1));
    from = compact.indexOf(opener, end);
  }
  return bodies;
}

// Splits a selector list on its top-level commas. Commas inside parentheses,
// attribute brackets or quoted strings (`:is(a, b)`, `[data-x="a,b"]`) stay
// within their item.
function splitSelectorList(prelude: string): string[] {
  const items: string[] = [];
  let depth = 0;
  let quote: string | undefined;
  let start = 0;
  for (let index = 0; index < prelude.length; index += 1) {
    const char = prelude[index]!;
    if (quote !== undefined) {
      if (char === "\\") index += 1;
      else if (char === quote) quote = undefined;
    } else if (char === '"' || char === "'") {
      quote = char;
    } else if (char === "(" || char === "[") {
      depth += 1;
    } else if (char === ")" || char === "]") {
      depth -= 1;
    } else if (char === "," && depth === 0) {
      items.push(prelude.slice(start, index));
      start = index + 1;
    }
  }
  items.push(prelude.slice(start));
  return items.map((item) => item.trim());
}

// Returns the body of every rule in the given compacted CSS bodies whose
// selector list contains `selector` as a complete item. Each rule is parsed as
// `prelude { body }`, so a descendant selector such as `.fixture .dui-toast`,
// a scoped selector such as `.dui-toast-region .dui-toast` and a suffixed
// selector such as `.dui-toast:hover` do not match `.dui-toast`.
function exactRuleBodies(bodies: string[], selector: string): string[] {
  const wanted = selector.trim();
  return bodies.flatMap((body) =>
    [...body.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
      .filter((match) => splitSelectorList(match[1]!).includes(wanted))
      .map((match) => match[2] ?? ""),
  );
}

function darkRule(selector: string): string[] {
  return exactRuleBodies(darkMediaBodies(), selector);
}

// Reports whether the winning top-level `opacity` declaration of a rule body is
// exactly `1`. `effectiveValue` picks the winner by importance and then by
// source order, so a full-opacity declaration that a later or `!important`
// declaration overrides does not count. It ignores custom properties such as
// `--x-opacity` and declaration-like text in quoted strings, and the exact
// value comparison rejects `10%` and `1e-1`. The body comes from
// `findRuleBlock`, which has already removed CSS comments.
function declaresFullOpacity(rule: string): boolean {
  return effectiveValue(rule, "opacity") === "1";
}

// Reads one opaque `#rrggbb` custom property from the given rule bodies. Within
// a body the last declaration wins, and a later body wins over an earlier one,
// as in the cascade. It returns undefined only when no body declares the
// property. A winning declaration whose whole value is not an opaque 6-digit
// hex (for example an 8-digit or zero-alpha value) throws, so that a scoped
// override the helper cannot read never falls through to the root token via
// `??`. Any `!important` declaration of the property also throws, because the
// helper does not model importance and the last declaration may not win.
function property(declarations: string[], name: string): string | undefined {
  const pattern = new RegExp(`(?:^|[ ;{])${name}: ([^;}]*)`, "g");
  let winner: string | undefined;
  for (const text of declarations) {
    for (const match of text.matchAll(pattern)) {
      const value = match[1]!.trim();
      if (/!\s*important\s*$/i.test(value)) {
        throw new Error(
          `${name} must not be declared !important, received "${value}"`,
        );
      }
      winner = value;
    }
  }
  if (winner === undefined) return undefined;
  if (!/^#[0-9a-fA-F]{6}$/.test(winner)) {
    throw new Error(
      `${name} must be an opaque 6-digit hex value, received "${winner}"`,
    );
  }
  return winner;
}

describe("stylesheet hex token helper", () => {
  test("matches a dark rule only by its complete selector", () => {
    const bodies = [
      ":root { --a: #111111; } .dui-toast { --a: #222222; } .fixture .dui-toast { --a: #333333; } .dui-toast-region .dui-toast { --a: #444444; } .dui-toast:hover { --a: #555555; } .a, .dui-toast { --a: #666666; }",
    ];
    expect(exactRuleBodies(bodies, ".dui-toast")).toEqual([
      " --a: #222222; ",
      " --a: #666666; ",
    ]);
    expect(exactRuleBodies(bodies, ":root")).toEqual([" --a: #111111; "]);
  });

  test("does not match a descendant-only dark override", () => {
    const bodies = [
      '.fixture .dui-toast { --dui-color-focus-ring: #3182f6; } .dui-toast-region[data-side="top"] .dui-toast { --dui-color-focus-ring: #3182f6; }',
    ];
    expect(exactRuleBodies(bodies, ".dui-toast")).toEqual([]);
  });

  test("splits selector lists on top-level commas only", () => {
    const bodies = [
      '.x:is(.dui-toast, .y) { --a: #111111; } [data-x="a,.dui-toast"] { --a: #222222; } .y, .dui-toast, .z { --a: #333333; }',
    ];
    expect(exactRuleBodies(bodies, ".dui-toast")).toEqual([" --a: #333333; "]);
  });

  test("reads the dark toast override from the stylesheet", () => {
    expect(property(darkRule(".dui-toast"), "--dui-color-focus-ring")).toBe(
      "#3182f6",
    );
  });

  test("reads an opaque placeholder token and meets 4.5:1", () => {
    const dark = [
      ":root { --dui-color-text-muted: #b0b8c1; --dui-color-surface: #1e1e24; }",
    ];
    const muted = property(dark, "--dui-color-text-muted");
    expect(muted).toBe("#b0b8c1");
    expect(
      contrast(muted!, property(dark, "--dui-color-surface")!),
    ).toBeGreaterThanOrEqual(4.5);
  });

  test("reads the last declaration of a property in one rule body", () => {
    const dark = [
      ":root { --dui-color-text-muted: #b0b8c1; --dui-color-text-muted: #1e1e24; --dui-color-surface: #1e1e24; }",
    ];
    const muted = property(dark, "--dui-color-text-muted");
    expect(muted).toBe("#1e1e24");
    expect(contrast(muted!, property(dark, "--dui-color-surface")!)).toBe(1);
  });

  test("rejects a non-hex later declaration that shadows an opaque one", () => {
    const dark = [
      ":root { --dui-color-text-muted: #b0b8c1; --dui-color-text-muted: #1e1e2400; }",
    ];
    expect(() => property(dark, "--dui-color-text-muted")).toThrow(
      /opaque 6-digit hex/,
    );
  });

  test("rejects an important declaration instead of guessing the winner", () => {
    expect(() =>
      property(
        [":root { --dui-color-text-muted: #b0b8c1 !important; }"],
        "--dui-color-text-muted",
      ),
    ).toThrow(/!important/);
    expect(() =>
      property(
        [
          ":root { --dui-color-text-muted: #b0b8c1 !important; --dui-color-text-muted: #1e1e24; }",
        ],
        "--dui-color-text-muted",
      ),
    ).toThrow(/!important/);
  });

  test("rejects a zero-alpha placeholder token instead of dropping its alpha", () => {
    const dark = [":root { --dui-color-text-muted: #b0b8c100; }"];
    expect(() => property(dark, "--dui-color-text-muted")).toThrow(
      /opaque 6-digit hex/,
    );
  });

  test("rejects a transparent scoped override instead of using the root token", () => {
    const root = ["--dui-color-focus-ring: #4593fc;"];
    const toast = ["--dui-color-focus-ring: #3182f600;"];
    expect(
      () =>
        property(toast, "--dui-color-focus-ring") ??
        property(root, "--dui-color-focus-ring"),
    ).toThrow(/opaque 6-digit hex/);
  });

  test("uses an opaque scoped override over the root token", () => {
    const root = ["--dui-color-focus-ring: #4593fc;"];
    const toast = ["--dui-color-focus-ring: #3182f6;"];
    expect(
      property(toast, "--dui-color-focus-ring") ??
        property(root, "--dui-color-focus-ring"),
    ).toBe("#3182f6");
  });

  test("falls back to the root token when the scoped rule has no override", () => {
    const root = ["--dui-color-focus-ring: #4593fc;"];
    const toast = ["color: red;"];
    expect(
      property(toast, "--dui-color-focus-ring") ??
        property(root, "--dui-color-focus-ring"),
    ).toBe("#4593fc");
  });
});

function luminance(hex: string): number {
  const channels = [1, 3, 5].map((index) => {
    const value = Number.parseInt(hex.slice(index, index + 2), 16) / 255;
    return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * channels[0]! + 0.7152 * channels[1]! + 0.0722 * channels[2]!;
}

function contrast(first: string, second: string): number {
  const [high, low] = [luminance(first), luminance(second)].sort(
    (a, b) => b - a,
  );
  return (high! + 0.05) / (low! + 0.05);
}

describe("SegmentedControl selection contrast", () => {
  test("contrasts the inset stroke with the indicator and track in both schemes", () => {
    const indicator = block(".dui-segmented-control-indicator");
    expect(indicator).toContain(
      "inset 0 0 0 2px var(--dui-color-accent-graphic)",
    );
    expect(indicator).toContain("background: var(--dui-color-surface);");
    expect(block(".dui-segmented-control")).toContain(
      "background: var(--dui-color-neutral);",
    );

    const light = [block(":root")];
    const dark = [...light, ...darkRule(":root")];
    for (const scheme of [light, dark]) {
      const stroke = property(scheme, "--dui-color-accent-graphic")!;
      const fill = property(scheme, "--dui-color-surface")!;
      const track = property(scheme, "--dui-color-neutral")!;
      expect(contrast(stroke, fill)).toBeGreaterThanOrEqual(3);
      expect(contrast(stroke, track)).toBeGreaterThanOrEqual(3);
    }
  });
});

test("keeps the pressed Toggle stroke at 3:1 on both surfaces in both schemes", () => {
  const pressed = block(".dui-toggle[data-pressed]");
  expect(pressed).toContain("background: var(--dui-color-neutral-hover);");
  expect(pressed).toContain(
    "box-shadow: inset 0 0 0 2px var(--dui-color-accent-graphic);",
  );

  for (const scheme of [[block(":root")], darkRule(":root")]) {
    const stroke = property(scheme, "--dui-color-accent-graphic");
    const fill = property(scheme, "--dui-color-neutral-hover");
    const surface = property(scheme, "--dui-color-surface");
    expect(contrast(stroke!, fill!)).toBeGreaterThanOrEqual(3);
    expect(contrast(stroke!, surface!)).toBeGreaterThanOrEqual(3);
  }
});

test("keeps a 3:1 track boundary on the Progress, Meter and Slider tracks in both schemes", () => {
  for (const selector of [".dui-progress-track", ".dui-slider-track"]) {
    const track = block(selector);
    expect(track).toContain("box-sizing: border-box;");
    expect(track).toContain("border: 1px solid var(--dui-color-border);");
    expect(track).toContain("background: var(--dui-color-neutral-hover);");
  }

  for (const scheme of [
    [block(":root")],
    [block(":root"), ...darkRule(":root")],
  ]) {
    const border = property(scheme, "--dui-color-border");
    const surface = property(scheme, "--dui-color-surface");
    const fill = property(scheme, "--dui-color-accent-graphic");
    const track = property(scheme, "--dui-color-neutral-hover");
    expect(contrast(border!, surface!)).toBeGreaterThanOrEqual(3);
    expect(contrast(fill!, track!)).toBeGreaterThanOrEqual(3);
  }
});

describe("ToastRegion", () => {
  test("shows a toast with its title, description and action", async () => {
    const toaster = createToaster();
    render(<ToastRegion toaster={toaster} aria-label="Notifications" />);

    await act(async () => {
      toaster("Event created", {
        description: "Friday at 10:00 AM",
        action: { label: "Undo" },
      });
    });

    expect(screen.getByText("Event created").className).toBe("dui-toast-title");
    expect(screen.getByText("Friday at 10:00 AM")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Undo" })).toBeTruthy();
  });

  // happy-dom computes no cascade, so this checks the stylesheet source: the
  // SDK sizes `toast-close` as a 28px icon button with a `::before` icon, and
  // the package must reset both for the text cancel label.
  test("sizes the cancel button to its label and hides the SDK icon", () => {
    expect(block(".dui-toast-button")).toContain("width: auto");
    expect(block(".dui-toast-button::before")).toContain("display: none");
  });

  // happy-dom computes no layout. Check the styles that let the message and
  // controls flow onto multiple lines while keeping each control in bounds.
  test("wraps the toast row and constrains long control labels", () => {
    expect(block(".dui-toast")).toContain("flex-wrap: wrap");
    expect(block(".dui-toast-text")).toContain("flex: 1 1 min(10ch, 100%)");
    const button = block(".dui-toast-button");
    expect(button).toContain("max-inline-size: 100%");
    expect(button).toContain("white-space: normal");
    expect(button).toContain("overflow-wrap: anywhere");
  });

  // happy-dom computes no layout, so this checks the stylesheet source. The
  // region and each toast stay within the viewport minus the 16px edge offsets,
  // the safe areas and the keyboard inset. A toast scrolls inside itself, and an
  // expanded stack scrolls in the region, so tall text and controls stay
  // reachable in a short viewport.
  describe("short viewports", () => {
    const bound = "var(--dui-toast-max-block)";

    test("bounds the block size by the edge offsets, safe areas and keyboard", () => {
      // The base rule carries the `100vh` fallback only; a second custom
      // property declaration with `100dvh` would win the cascade even in a
      // browser without `dvh`, and `max-height` would become `none` there.
      const region = block(".dui-toast-region");
      const base = region.match(/--dui-toast-max-block:[^;]+;/g) ?? [];
      expect(base).toHaveLength(1);
      expect(base[0]).toContain("100vh");
      expect(base[0]).not.toContain("dvh");
      // The `100dvh` value applies only where the browser supports `dvh`.
      const supports = findAtRuleBlock(css, "@supports (height: 100dvh)");
      expect(supports).not.toBeNull();
      const dynamic = findRuleBlock(supports ?? "", ".dui-toast-region");
      expect(dynamic).not.toBeNull();
      const dynamicDeclarations =
        dynamic?.match(/--dui-toast-max-block:[^;]+;/g) ?? [];
      expect(dynamicDeclarations).toHaveLength(1);
      expect(dynamicDeclarations[0]).toContain("100dvh");
      expect(dynamicDeclarations[0]).not.toContain("100vh");
      // The `@supports` rule holds the only `dvh` toast bound in the stylesheet.
      expect(css.match(/--dui-toast-max-block:[^;]*dvh/g)).toHaveLength(1);
      // The `@supports` rule comes after the base rule so it wins the cascade.
      expect(css.indexOf("@supports (height: 100dvh)")).toBeGreaterThan(
        css.indexOf(".dui-toast-region {"),
      );
      for (const declaration of [base[0], dynamicDeclarations[0]]) {
        expect(declaration).toContain("32px");
        expect(declaration).toContain("env(safe-area-inset-top, 0px)");
        expect(declaration).toContain("env(safe-area-inset-bottom, 0px)");
        expect(declaration).toContain("var(--keyboard-inset, 0px)");
      }
      expect(region).toContain(`max-height: ${bound}`);
    });

    test("scrolls a toast taller than the bound inside itself", () => {
      const toastRule = block(".dui-toast");
      expect(toastRule).toContain(`max-height: ${bound}`);
      expect(toastRule).toContain("overflow-y: auto");
      expect(toastRule).toContain("overflow-x: hidden");
      expect(block(".dui-toast:not([data-front], [data-expanded])")).toContain(
        "overflow: hidden",
      );
    });

    test("scrolls an expanded stack in the region and keeps its shadow room", () => {
      const region = block(".dui-toast-region[data-expanded]");
      expect(region).toContain("overflow-y: auto");
      expect(region).toContain("height: var(--dui-toast-stack-block)");
      expect(region).toContain("box-sizing: content-box");
      expect(region).toContain("padding: var(--dui-toast-bleed)");
      expect(region).toContain("scroll-padding: var(--dui-toast-bleed)");
      // The list keeps the full stack height inside the flex column region.
      const list = block(
        '.dui-toast-region[data-expanded] [data-slot="toast-list"]',
      );
      expect(list).toContain("flex: none");
      expect(list).toContain("height: var(--dui-toast-stack-block)");
      // The margins cancel the padding for each placement and alignment.
      expect(region).toContain(
        "margin-bottom: calc(-1 * var(--dui-toast-bleed))",
      );
      expect(
        block('.dui-toast-region[data-expanded][data-side="top"]'),
      ).toContain("margin-top: calc(-1 * var(--dui-toast-bleed))");
      expect(
        block('.dui-toast-region[data-expanded][data-align="start"]'),
      ).toContain("margin-inline-start: calc(-1 * var(--dui-toast-bleed))");
      expect(
        block('.dui-toast-region[data-expanded][data-align="end"]'),
      ).toContain("margin-inline-end: calc(-1 * var(--dui-toast-bleed))");
    });

    test("lets pointer hits pass through an expanded region with an empty list", () => {
      const empty = block(
        '.dui-toast-region[data-expanded]:not(:has([data-slot="toast-list"] > *))',
      );
      expect(empty).toContain("pointer-events: none");
      // The expanded rule itself keeps pointer events for a populated stack.
      expect(block(".dui-toast-region[data-expanded]")).not.toContain(
        "pointer-events",
      );
    });

    // The UI SDK sets inline `touch-action: none` on a dismissible toast, which
    // blocks the native pan that scrolls a toast taller than the bound. The
    // stylesheet beats it with `!important` only for an overflowing toast that
    // scrolls, so a short toast keeps its swipe to dismiss.
    test("pans an overflowing toast vertically with the browser", () => {
      const rule = block(
        ".dui-toast[data-overflowing]:is([data-front], [data-expanded])",
      );
      expect(rule).toContain("touch-action: pan-y !important");
      expect(css).not.toMatch(/\.dui-toast\s*\{[^}]*touch-action/);
    });
  });

  // happy-dom computes no layout, so the test stubs the box sizes and the
  // `ResizeObserver` of the toast to check that `data-overflowing` follows them.
  test("marks a toast whose content overflows its box", async () => {
    const observers: Array<(entries: unknown[]) => void> = [];
    class StubResizeObserver {
      constructor(callback: (entries: unknown[]) => void) {
        observers.push(callback);
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    const sizes = { scrollHeight: 400, clientHeight: 188 };
    const original = {
      resize: globalThis.ResizeObserver,
      scroll: Object.getOwnPropertyDescriptor(
        HTMLElement.prototype,
        "scrollHeight",
      ),
      client: Object.getOwnPropertyDescriptor(
        HTMLElement.prototype,
        "clientHeight",
      ),
    };
    globalThis.ResizeObserver =
      StubResizeObserver as unknown as typeof ResizeObserver;
    Object.defineProperty(HTMLElement.prototype, "scrollHeight", {
      configurable: true,
      get: () => sizes.scrollHeight,
    });
    Object.defineProperty(HTMLElement.prototype, "clientHeight", {
      configurable: true,
      get: () => sizes.clientHeight,
    });
    try {
      const toaster = createToaster();
      render(<ToastRegion toaster={toaster} aria-label="Notifications" />);
      await act(async () => {
        toaster("Tall", { description: "Long text", duration: Infinity });
      });
      const toast = () => document.querySelector(".dui-toast")!;
      expect(toast().hasAttribute("data-overflowing")).toBe(true);

      sizes.scrollHeight = 188;
      await act(async () => observers.forEach((notify) => notify([])));
      expect(toast().hasAttribute("data-overflowing")).toBe(false);

      sizes.scrollHeight = 189;
      await act(async () => observers.forEach((notify) => notify([])));
      expect(toast().hasAttribute("data-overflowing")).toBe(true);
    } finally {
      globalThis.ResizeObserver = original.resize;
      for (const [name, descriptor] of [
        ["scrollHeight", original.scroll],
        ["clientHeight", original.client],
      ] as const) {
        if (descriptor) {
          Object.defineProperty(HTMLElement.prototype, name, descriptor);
        } else {
          delete (HTMLElement.prototype as unknown as Record<string, unknown>)[
            name
          ];
        }
      }
    }
  });

  // happy-dom computes no layout, so this checks the stylesheet source: the
  // toast hides overflow, so an unbroken token in the title or description
  // (for example an email address) must break inside the text column, and the
  // column must be allowed to shrink below its content width.
  test("wraps long unbroken title and description text inside the toast", () => {
    expect(block(".dui-toast-title")).toContain("overflow-wrap: anywhere");
    expect(block(".dui-toast-description")).toContain(
      "overflow-wrap: anywhere",
    );
    expect(block(".dui-toast-text")).toContain("min-width: 0");
  });

  // happy-dom computes no cascade, so this checks the stylesheet source. The
  // UI SDK draws its toast border only in its optional stylesheet, which no
  // app loads, so the package resets the border for every type except `error`
  // and draws the error border itself.
  describe("error border", () => {
    test("draws a 1px package-owned border on the error toast", () => {
      expect(block('.dui-toast[data-type="error"]')).toContain(
        "border: 1px solid var(--dui-color-danger-inverse)",
      );
    });

    test("resets the border on every other toast type", () => {
      expect(block('.dui-toast:not([data-type="error"])')).toContain(
        "border: 0",
      );
      expect(block(".dui-toast")).not.toMatch(/(^|[\s;])border(-width)?:/);
    });

    test("keeps the error border at 3:1 on the toast surface in both schemes", () => {
      // The toast surface is the `text` token, so it inverts in dark mode and
      // the border token uses the opposite pair to the danger text token.
      const light = [block(":root")];
      const dark = darkRule(":root");
      expect(property(light, "--dui-color-danger-inverse")).toBe("#ff6b78");
      expect(property(dark, "--dui-color-danger-inverse")).toBe("#d22030");
      expect(property(light, "--dui-color-text")).toBe("#191f28");
      expect(property(dark, "--dui-color-text")).toBe("#f9fafb");
      for (const scheme of [light, dark]) {
        const border = property(scheme, "--dui-color-danger-inverse");
        const surface = property(scheme, "--dui-color-text");
        expect(contrast(border!, surface!)).toBeGreaterThanOrEqual(3);
      }
    });

    test("does not import or re-export the UI SDK stylesheet", () => {
      const packageRoot = new URL("../", import.meta.url);
      const manifest = readFileSync(
        new URL("package.json", packageRoot),
        "utf8",
      );
      const exportsField = JSON.stringify(
        (JSON.parse(manifest) as { exports?: unknown }).exports ?? {},
      );
      expect(exportsField, "package.json").not.toContain("@ui-sdk");
      expect(
        importsUiSdkStylesheet("src/styles.css", css),
        "src/styles.css",
      ).toBe(false);
      expect(findUiSdkStylesheetImports(fileURLToPath(packageRoot))).toEqual(
        [],
      );
    });
  });

  // happy-dom computes no cascade, so the focus ring contrast is checked from
  // the authored hex tokens. Dark mode inverts the toast (its surface is the
  // `text` token), so the ring that reaches the toast buttons must be measured
  // against that surface and not against the normal dark surface.
  describe("focus ring contrast", () => {
    test("keeps the toast surface and the button ring wired to the tokens", () => {
      expect(block(".dui-toast")).toContain(
        "background: var(--dui-color-text)",
      );
      expect(block(".dui-button:focus-visible")).toContain(
        "outline: 2px solid var(--dui-color-focus-ring)",
      );
    });

    test("keeps the light ring at 3:1 on the toast surface", () => {
      const light = [block(":root")];
      const ring = property(light, "--dui-color-focus-ring");
      const surface = property(light, "--dui-color-text");
      expect(ring).toBeDefined();
      expect(surface).toBeDefined();
      expect(contrast(ring!, surface!)).toBeGreaterThanOrEqual(3);
    });

    test("gives the dark toast buttons a ring at 3:1 on the toast surface", () => {
      const darkRoot = darkRule(":root");
      const surface = property(darkRoot, "--dui-color-text");
      // A `.dui-toast` override wins over the dark `:root` ring for the buttons.
      const ring =
        property(darkRule(".dui-toast"), "--dui-color-focus-ring") ??
        property(darkRoot, "--dui-color-focus-ring");
      expect(surface).toBeDefined();
      expect(ring).toBeDefined();
      expect(contrast(ring!, surface!)).toBeGreaterThanOrEqual(3);
    });

    test("keeps the dark ring token outside the toast", () => {
      expect(property(darkRule(":root"), "--dui-color-focus-ring")).toBe(
        "#4593fc",
      );
    });
  });

  // The open panel clips overflow, so an outward focus outline on a Toggle
  // that fills the panel is cut off. happy-dom computes no cascade or layout,
  // so these tests check the stylesheet source.
  describe("toggle focus inside an open collapsible panel", () => {
    const forcedColors = findAtRuleBlock(css, "@media (forced-colors: active)");
    const forcedRule = (selector: string): string => {
      expect(forcedColors).not.toBeNull();
      const declarations = findRuleBlock(forcedColors ?? "", selector);
      expect(declarations, selector).not.toBeNull();
      return declarations ?? "";
    };

    test("keeps the panel clipping overflow and its height transition", () => {
      const panel = block(".dui-collapsible-panel");
      expect(panel).toContain("overflow: hidden");
      expect(panel).toContain("transition: height 0.2s");
      expect(
        block(
          ".dui-collapsible-panel:is([data-starting-style], [data-ending-style])",
        ),
      ).toContain("height: 0");
    });

    test("moves the unpressed Toggle outline inside the Toggle", () => {
      expect(
        block(".dui-collapsible-panel[data-open] .dui-toggle:focus-visible"),
      ).toContain("outline-offset: -2px");
    });

    test("moves the pressed Toggle outline inside its inset stroke", () => {
      // The pressed Toggle draws a 2px inset stroke. A 4px inset keeps the
      // ring next to the stroke and not on top of it.
      expect(block(".dui-toggle[data-pressed]")).toContain(
        "box-shadow: inset 0 0 0 2px var(--dui-color-accent-graphic)",
      );
      expect(
        block(
          ".dui-collapsible-panel[data-open] .dui-toggle[data-pressed]:focus-visible",
        ),
      ).toContain("outline-offset: -4px");
    });

    test("keeps the ring at 3:1 on the pressed Toggle fill in both modes", () => {
      const light = [block(":root")];
      const dark = darkRule(":root");
      for (const scheme of [light, dark]) {
        const fill =
          property(scheme, "--dui-color-neutral-hover") ??
          property(light, "--dui-color-neutral-hover");
        const ring =
          property(scheme, "--dui-color-focus-ring") ??
          property(light, "--dui-color-focus-ring");
        expect(fill).toBeDefined();
        expect(ring).toBeDefined();
        expect(contrast(ring!, fill!)).toBeGreaterThanOrEqual(3);
      }
    });

    test("keeps the Button inset focus treatment unchanged", () => {
      expect(
        block(".dui-collapsible-panel[data-open] .dui-button:focus-visible"),
      ).toBe("outline-offset: -2px;");
      expect(
        block(
          '.dui-collapsible-panel[data-open] .dui-button:where([data-variant="primary"], [data-variant="danger"]):focus-visible',
        ),
      ).toBe("outline-color: var(--dui-color-on-accent);");
      expect(
        forcedRule(
          ".dui-collapsible-panel[data-open] .dui-button:focus-visible",
        ),
      ).toBe("outline-color: ButtonText;");
    });

    test("keeps an inset Toggle outline visible in forced colors", () => {
      expect(
        forcedRule(
          ".dui-collapsible-panel[data-open] .dui-toggle:focus-visible",
        ),
      ).toBe("outline-color: ButtonText;");
      // The pressed fill is Highlight, so the outline uses HighlightText. It
      // keeps the 4px inset from the normal rule (no offset override here), so
      // the Highlight fill surrounds it and it does not blend into Canvas.
      expect(
        forcedRule(
          ".dui-collapsible-panel[data-open] .dui-toggle[data-pressed]:focus-visible",
        ),
      ).toBe("outline-color: HighlightText;");
    });
  });

  // happy-dom cannot evaluate `env()` or logical insets, so this checks the
  // stylesheet source: the package rules sit in a higher cascade layer than the
  // UI SDK defaults and must keep the safe-area terms and logical margins.
  describe("region offsets", () => {
    test("keeps the bottom and top offsets clear of the safe area", () => {
      expect(block(".dui-toast-region")).toContain(
        "bottom: calc(16px + var(--keyboard-inset, 0px) + env(safe-area-inset-bottom, 0px))",
      );
      expect(block('.dui-toast-region[data-side="top"]')).toContain(
        "top: calc(16px + env(safe-area-inset-top, 0px))",
      );
    });

    test("uses the safe-area inset for each physical edge", () => {
      const aligned = block(
        '.dui-toast-region:is([data-align="start"], [data-align="end"])',
      );
      expect(aligned).toContain(
        "left: calc(16px + env(safe-area-inset-left, 0px))",
      );
      expect(aligned).toContain(
        "right: calc(16px + env(safe-area-inset-right, 0px))",
      );
      expect(aligned).toContain("translate: none");
    });

    test("follows the computed direction for start and end alignment", () => {
      expect(block('.dui-toast-region[data-align="start"]')).toContain(
        "margin-inline-end: auto",
      );
      expect(block('.dui-toast-region[data-align="end"]')).toContain(
        "margin-inline-start: auto",
      );
    });

    test("keeps the centered default", () => {
      const base = block(".dui-toast-region");
      // The centered region sits in the middle of the safe area, not the
      // viewport, so both its center and its width account for the insets.
      expect(base).toContain(
        "left: calc(50% + (env(safe-area-inset-left, 0px) - env(safe-area-inset-right, 0px)) / 2)",
      );
      expect(base).toContain(
        "width: min(400px, calc(100vw - 32px - env(safe-area-inset-left, 0px) - env(safe-area-inset-right, 0px)))",
      );
      expect(base).toContain("translate: -50% 0");
      // Start and end alignments inherit the narrower width and set only
      // their own edge.
      expect(block('.dui-toast-region[data-align="start"]')).not.toContain(
        "width",
      );
      expect(block('.dui-toast-region[data-align="end"]')).not.toContain(
        "width",
      );
    });
  });
});

describe("AlertDialog", () => {
  function Example({ onAnswer }: { onAnswer: (value: unknown) => void }) {
    return (
      <AlertDialog
        onOpenChange={(open, details) => {
          if (!open) onAnswer(details.returnValue);
        }}
      >
        <AlertDialogTrigger variant={ButtonVariant.Danger}>
          Delete project
        </AlertDialogTrigger>
        <AlertDialogContent>
          <AlertDialogTitle>Delete this project?</AlertDialogTitle>
          <AlertDialogDescription>It cannot be undone.</AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose>Cancel</AlertDialogClose>
            <AlertDialogClose value="confirm" variant={ButtonVariant.Danger}>
              Delete
            </AlertDialogClose>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    );
  }

  test("opens as a named alert dialog and reports the answer", async () => {
    const answers: unknown[] = [];
    render(<Example onAnswer={(value) => answers.push(value)} />);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete project" }));
    });
    expect(
      screen.getByRole("alertdialog", { name: "Delete this project?" }),
    ).toBeTruthy();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    });
    expect(answers).toEqual(["confirm"]);
  });

  test("closes with the Escape key", async () => {
    render(<Example onAnswer={() => {}} />);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete project" }));
    });
    const dialog = screen.getByRole("alertdialog");

    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    expect(dialog.hasAttribute("data-closed")).toBe(true);
  });

  test("closes with the Escape key even when dismissible is spread in", async () => {
    // See the Dialog test: the runtime must ignore `dismissible`.
    const untyped = { dismissible: false } as object;
    render(
      <AlertDialog {...untyped}>
        <AlertDialogTrigger>Delete project</AlertDialogTrigger>
        <AlertDialogContent>
          <AlertDialogTitle>Delete this project?</AlertDialogTitle>
          <AlertDialogActions>
            <AlertDialogClose>Cancel</AlertDialogClose>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>,
    );
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Delete project" }));
    });
    const dialog = screen.getByRole("alertdialog");

    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    expect(dialog.hasAttribute("data-closed")).toBe(true);
  });
});

describe("Avatar", () => {
  test("shows a named fallback without an image", () => {
    render(<Avatar alt="Ada Lovelace" fallback="AL" size={AvatarSize.Large} />);

    const fallback = screen.getByRole("img", { name: "Ada Lovelace" });
    expect(fallback.textContent).toBe("AL");
    expect(
      fallback.closest("[data-slot='avatar']")?.getAttribute("data-size"),
    ).toBe("large");
  });

  test("shows decorative initials without exposing them when there is no source", () => {
    render(<Avatar alt="" fallback="AL" />);

    const fallback = screen.getByText("AL");
    expect(fallback.getAttribute("aria-hidden")).toBe("true");
    expect(fallback.hasAttribute("role")).toBe(false);
    expect(fallback.hasAttribute("aria-label")).toBe(false);
    expect(screen.queryByRole("img")).toBeNull();
  });

  test("keeps the decorative fallback hidden while loading and after an error", async () => {
    using complete = rs.spyOn(HTMLImageElement.prototype, "complete", "get");
    complete.mockReturnValue(false);
    const { container } = render(
      <Avatar alt="" fallback="AL" src="/ada.png" />,
    );

    const image = container.querySelector("img")!;
    const fallback = screen.getByText("AL");
    expect(fallback.getAttribute("data-loading-status")).toBe("loading");
    expect(fallback.getAttribute("aria-hidden")).toBe("true");
    expect(screen.queryByRole("img")).toBeNull();

    await act(async () => {
      fireEvent.error(image);
    });

    expect(screen.getByText("AL")).toBe(fallback);
    expect(fallback.getAttribute("data-loading-status")).toBe("error");
    expect(fallback.getAttribute("aria-hidden")).toBe("true");
    expect(screen.queryByRole("img")).toBeNull();
  });

  test.each(["", "Ada Lovelace"])(
    "uses only the native image after loading with alt %j",
    async (alt) => {
      const { container } = render(
        <Avatar alt={alt} fallback="AL" src="/ada.png" />,
      );

      const fallback = screen.getByText("AL");
      const image = container.querySelector("img")!;
      expect(screen.queryAllByRole("img")).toEqual(alt ? [fallback] : []);
      if (alt) {
        expect(screen.getByRole("img", { name: alt })).toBe(fallback);
      }

      await act(async () => {
        fireEvent.load(image);
      });

      expect(screen.queryByText("AL")).toBeNull();
      expect(container.querySelector("img")).toBe(image);
      expect(image.getAttribute("alt")).toBe(alt);
      expect(image.hasAttribute("aria-hidden")).toBe(false);
      expect(screen.queryAllByRole("img")).toEqual(alt ? [image] : []);
      if (alt) {
        expect(screen.getByRole("img", { name: alt })).toBe(image);
      }
    },
  );

  test.each([
    ["load", "loaded", "image-load"],
    ["error", "error", "image-error"],
  ] as const)(
    "shows the named fallback during replacement before %s",
    async (event, finalStatus, finalReason) => {
      using complete = rs.spyOn(HTMLImageElement.prototype, "complete", "get");
      complete.mockReturnValue(false);
      const ref = React.createRef<HTMLSpanElement>();
      const onStatusChange =
        rs.fn<
          NonNullable<
            React.ComponentProps<typeof Avatar>["onLoadingStatusChange"]
          >
        >();
      const avatar = (src: string) => (
        <Avatar
          alt="Ada Lovelace"
          fallback="AL"
          src={src}
          ref={ref}
          render={<span tabIndex={0} />}
          onLoadingStatusChange={onStatusChange}
        />
      );
      const original = "https://example.test/original.png";
      const replacement = "https://example.test/replacement.png";
      const { container, rerender } = render(avatar(original));
      const host = ref.current!;
      const image = container.querySelector("img")!;
      await act(async () => {
        fireEvent.load(image);
        host.focus();
      });
      expect(screen.getByRole("img", { name: "Ada Lovelace" })).toBe(image);
      onStatusChange.mockClear();

      await act(async () => {
        rerender(avatar(replacement));
      });

      const fallback = screen.getByRole("img", { name: "Ada Lovelace" });
      expect(fallback.textContent).toBe("AL");
      expect(image.getAttribute("aria-hidden")).toBe("true");
      expect(screen.queryAllByRole("img")).toEqual([fallback]);
      expect(container.firstElementChild).toBe(host);
      expect(ref.current).toBe(host);
      expect(document.activeElement).toBe(host);

      await act(async () => {
        rerender(avatar(replacement));
      });

      expect(
        onStatusChange.mock.calls.map(([status, details]) => [
          status,
          details.reason,
        ]),
      ).toEqual([["loading", "src-change"]]);

      await act(async () => {
        fireEvent[event](image);
      });

      expect(
        onStatusChange.mock.calls.map(([status, details]) => [
          status,
          details.reason,
        ]),
      ).toEqual([
        ["loading", "src-change"],
        [finalStatus, finalReason],
      ]);
      expect(screen.getByRole("img", { name: "Ada Lovelace" })).toBe(
        event === "load" ? image : fallback,
      );
      expect(image.hasAttribute("aria-hidden")).toBe(event === "error");
    },
  );

  test.each(["cached", "canceled"] as const)(
    "retains the loaded state when a replacement is %s",
    async (scenario) => {
      using complete = rs.spyOn(HTMLImageElement.prototype, "complete", "get");
      using naturalWidth = rs.spyOn(
        HTMLImageElement.prototype,
        "naturalWidth",
        "get",
      );
      complete.mockReturnValue(false);
      naturalWidth.mockReturnValue(32);
      let cancelLoading = false;
      const onStatusChange = rs.fn<
        NonNullable<
          React.ComponentProps<typeof Avatar>["onLoadingStatusChange"]
        >
      >((status, details) => {
        if (cancelLoading && status === "loading") {
          details.cancel();
        }
      });
      const avatar = (src: string) => (
        <Avatar
          alt="Ada Lovelace"
          fallback="AL"
          src={src}
          onLoadingStatusChange={onStatusChange}
        />
      );
      const { container, rerender } = render(
        avatar("https://example.test/original.png"),
      );
      const image = container.querySelector("img")!;
      await act(async () => {
        fireEvent.load(image);
      });
      onStatusChange.mockClear();
      complete.mockReturnValue(scenario === "cached");
      cancelLoading = scenario === "canceled";

      await act(async () => {
        rerender(avatar("https://example.test/replacement.png"));
      });

      expect(screen.getByRole("img", { name: "Ada Lovelace" })).toBe(image);
      expect(screen.queryByText("AL")).toBeNull();
      expect(image.getAttribute("data-loading-status")).toBe("loaded");
      expect(
        onStatusChange.mock.calls.map(([status, details]) => [
          status,
          details.reason,
        ]),
      ).toEqual(scenario === "canceled" ? [["loading", "src-change"]] : []);
    },
  );

  test.each(["", "   "])("treats the blank src %j as no image", (src) => {
    const { container } = render(
      <Avatar alt="Ada Lovelace" fallback="AL" src={src} />,
    );

    expect(container.querySelector("img")).toBeNull();
    expect(screen.getByRole("img", { name: "Ada Lovelace" }).textContent).toBe(
      "AL",
    );
  });

  test.each([{ src: null }, { src: 42 }])(
    "renders no image and does not throw for the untyped src %j",
    (untyped) => {
      // The type allows only a string, but untyped spread objects can carry
      // anything.
      const { container } = render(
        <Avatar alt="Ada Lovelace" fallback="AL" {...(untyped as object)} />,
      );

      expect(container.querySelector("img")).toBeNull();
      expect(
        screen.getByRole("img", { name: "Ada Lovelace" }).textContent,
      ).toBe("AL");
    },
  );

  test.each(["https://example.test/ada.png", " https://example.test/ada.png "])(
    "passes the src %j to the image unchanged",
    (src) => {
      const { container } = render(
        <Avatar alt="Ada Lovelace" fallback="AL" src={src} />,
      );

      expect(container.querySelector("img")?.getAttribute("src")).toBe(src);
    },
  );
});

describe("Progress", () => {
  test("is a named progress bar with its value", () => {
    render(<Progress label="Uploading" value={40} showValue />);

    const bar = screen.getByRole("progressbar", { name: "Uploading" });
    expect(bar.getAttribute("aria-valuenow")).toBe("40");
    expect(screen.getByText("40%")).toBeTruthy();
  });

  test("references its label element for its name", () => {
    const { container } = render(<Progress label="Uploading" value={40} />);

    const bar = screen.getByRole("progressbar", { name: "Uploading" });
    const labelId = bar.getAttribute("aria-labelledby");
    expect(labelId).toBeTruthy();
    expect(container.querySelector(`[id="${labelId}"]`)?.textContent).toBe(
      "Uploading",
    );
  });

  test("is indeterminate without a value", () => {
    render(<Progress label="Loading" value={null} />);

    const bar = screen.getByRole("progressbar", { name: "Loading" });
    expect(bar.hasAttribute("aria-valuenow")).toBe(false);
    expect(bar.hasAttribute("data-indeterminate")).toBe(true);
  });

  // happy-dom computes no layout, so this checks the stylesheet source. It does
  // not prove the rendered widths; that needs a real-browser check.
  test("keeps the root to one grid track so the header spans the track", () => {
    expect(block(".dui-progress")).toContain(
      "grid-template-columns: minmax(0, 1fr)",
    );
    expect(block(".dui-progress")).toContain("gap: 8px");
  });

  // happy-dom computes no animation, so this checks the stylesheet source. It
  // does not prove the rendered sweep; that needs a real-browser check.
  test("mirrors the indeterminate sweep in right-to-left text", () => {
    expect(block(".dui-progress-indicator[data-indeterminate]")).toContain(
      "animation: dui-progress-indeterminate 1.2s",
    );
    expect(
      block(".dui-progress-indicator[data-indeterminate]:dir(rtl)"),
    ).toContain("animation-name: dui-progress-indeterminate-rtl");
    // block() matches only plain rules, so read the keyframes from the
    // whitespace-collapsed stylesheet.
    const compact = css.replace(/\s+/g, " ");
    expect(compact).toMatch(
      /@keyframes dui-progress-indeterminate-rtl \{ from \{ translate: 100% 0; \} to \{ translate: -250% 0; \} \}/,
    );
  });

  test("draws state indicators with the accent graphic token", () => {
    // Progress and Meter share the Progress classes. The dark value keeps the
    // fill and the Select check at least 3:1 against their neutral surfaces,
    // which the filled-control accent (#1b64da) does not.
    for (const selector of [
      ".dui-progress-indicator",
      ".dui-slider-indicator",
    ]) {
      expect(block(selector)).toContain(
        "background: var(--dui-color-accent-graphic)",
      );
    }
    expect(block(".dui-select-option-indicator")).toContain(
      "color: var(--dui-color-accent-graphic)",
    );
    expect(css).toMatch(/:root \{[^}]*--dui-color-accent-graphic: #1b64da;/);
    expect(css).toMatch(
      /prefers-color-scheme: dark\) \{\s*:root \{[^}]*--dui-color-accent-graphic: #4593fc;/,
    );
    // Filled controls keep the original accent with its on-accent text.
    expect(css).toMatch(/--dui-color-accent: #1b64da;/);
    expect(css).not.toMatch(/--dui-color-accent: #4593fc/);
  });
});

describe("Separator", () => {
  test("renders a separator with its orientation", () => {
    render(<Separator orientation="vertical" />);

    const separator = screen.getByRole("separator");
    expect(separator.className).toBe("dui-separator");
    expect(separator.getAttribute("data-orientation")).toBe("vertical");
  });
});

// happy-dom computes no cascade, so these tests check the stylesheet source.
// Browsers draw `::placeholder` with a built-in color (#757575 in Chromium)
// that is only 3.60:1 on the dark field surface, so the package sets it.
describe("Field placeholder", () => {
  const fieldPlaceholderSelector = [
    ".dui-text-field-input::placeholder",
    ".dui-textarea::placeholder",
    ".dui-number-input-control::placeholder",
    ".dui-password-input-control::placeholder",
  ].join(", ");

  test("draws the placeholder of every text entry control with the muted token at full opacity", () => {
    const rule = findRuleBlock(css, fieldPlaceholderSelector);
    expect(rule).not.toBeNull();
    expect(rule).toContain("color: var(--dui-color-text-muted)");
    // Firefox lowers the placeholder opacity by default.
    expect(declaresFullOpacity(rule ?? "")).toBe(true);
  });

  test("accepts only a complete full-opacity declaration", () => {
    // A complete declaration, with or without the trailing semicolon.
    expect(declaresFullOpacity("opacity: 1;")).toBe(true);
    expect(declaresFullOpacity("opacity: 1")).toBe(true);
    expect(
      declaresFullOpacity("color: var(--dui-color-text-muted); opacity: 1;"),
    ).toBe(true);
    expect(
      declaresFullOpacity("color: var(--dui-color-text-muted); opacity: 1"),
    ).toBe(true);
    // Reduced or longer values that merely start with `opacity: 1` fail.
    expect(declaresFullOpacity("opacity: 10%;")).toBe(false);
    expect(declaresFullOpacity("opacity: 10%")).toBe(false);
    expect(declaresFullOpacity("opacity: 1e-1;")).toBe(false);
    expect(declaresFullOpacity("opacity: 1e-1")).toBe(false);
    // A custom property whose name ends in `opacity` is not the property.
    expect(declaresFullOpacity("--x-opacity: 1;")).toBe(false);
    expect(declaresFullOpacity("color: red; --x-opacity: 1")).toBe(false);
    // A missing declaration fails.
    expect(declaresFullOpacity("color: red;")).toBe(false);
  });

  // Each case runs the rule lookup and the assertion together, as the
  // stylesheet test does.
  const winningOpacity = (declarations: string): boolean =>
    declaresFullOpacity(
      findRuleBlock(`.x::placeholder { ${declarations} }`, ".x::placeholder") ??
        "",
    );

  test("checks the declaration that wins in the cascade", () => {
    // A lower value that wins by source order or by importance fails.
    expect(winningOpacity("opacity: 1; opacity: 0.25;")).toBe(false);
    expect(winningOpacity("opacity: 0.25 !important; opacity: 1;")).toBe(false);
    // A full-opacity value that wins by source order or importance passes.
    expect(winningOpacity("opacity: 0.25; opacity: 1;")).toBe(true);
    expect(winningOpacity("opacity: 1 ! IMPORTANT; opacity: 0.25;")).toBe(true);
    expect(winningOpacity("opacity: 1 !important; opacity: 0.25;")).toBe(true);
  });

  test("does not count comments or quoted values as opacity declarations", () => {
    expect(winningOpacity("/* opacity: 1; */ color: red;")).toBe(false);
    expect(winningOpacity('--x: "opacity: 1;"; color: red;')).toBe(false);
    expect(winningOpacity("--x: 'a; opacity: 1;'; opacity: 0.5;")).toBe(false);
    expect(winningOpacity("/* opacity: 0.25; */ opacity: 1;")).toBe(true);
  });

  test("leaves the Select placeholder on its own rule", () => {
    expect(findRuleBlock(css, ".dui-select-value[data-placeholder]")).toBe(
      "color: var(--dui-color-text-muted);",
    );
  });

  test("keeps the muted token at 4.5:1 on the field surface in both schemes", () => {
    const light = [block(":root")];
    const dark = darkRule(":root");
    expect(property(light, "--dui-color-text-muted")).toBe("#4e5968");
    expect(property(light, "--dui-color-surface")).toBe("#ffffff");
    expect(property(dark, "--dui-color-text-muted")).toBe("#b0b8c1");
    expect(property(dark, "--dui-color-surface")).toBe("#1e1e24");
    for (const scheme of [light, dark]) {
      const muted = property(scheme, "--dui-color-text-muted");
      const surface = property(scheme, "--dui-color-surface");
      expect(contrast(muted!, surface!)).toBeGreaterThanOrEqual(4.5);
    }
  });
});
